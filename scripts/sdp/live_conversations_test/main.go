package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/s2gamb/bot-go/pkg/sdp"
)

func main() {
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("SDP_BASE_URL")), "/")
	token := strings.TrimSpace(os.Getenv("SDP_TOKEN"))
	ticketID := strings.TrimSpace(os.Getenv("SDP_TICKET_ID"))
	replyTo := strings.TrimSpace(os.Getenv("SDP_TEST_REPLY_TO"))
	insecureTLS := strings.EqualFold(strings.TrimSpace(os.Getenv("SDP_INSECURE_TLS")), "true")

	if baseURL == "" || token == "" {
		log.Fatal("SDP_BASE_URL and SDP_TOKEN environment variables must be set")
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	if insecureTLS {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec
	}
	httpClient := &http.Client{
		Timeout:   30 * time.Second,
		Transport: transport,
	}

	client, err := sdp.NewClient(baseURL, sdp.WithAuthToken(token), sdp.WithHTTPClient(httpClient))
	if err != nil {
		log.Fatalf("NewClient failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// Pick a ticket automatically if SDP_TICKET_ID is not provided.
	if ticketID == "" {
		fmt.Println("=== 0. Discovering a ticket (preferring one with has_notes=true) ===")
		listResp, err := client.Requests.List(ctx, &sdp.ListOptions{Page: 1, RowCount: 20})
		if err != nil {
			log.Fatalf("Requests.List failed: %v", err)
		}
		for _, r := range listResp.Requests {
			if r.HasNotes {
				ticketID = r.ID
				fmt.Printf("Selected ticket #%s (%q, has_notes=true)\n", r.ID, r.Subject)
				break
			}
		}
		if ticketID == "" && len(listResp.Requests) > 0 {
			ticketID = listResp.Requests[0].ID
			fmt.Printf("Selected first ticket #%s (%q, has_notes=%v)\n", ticketID, listResp.Requests[0].Subject, listResp.Requests[0].HasNotes)
		}
		if ticketID == "" {
			log.Fatal("No tickets found; set SDP_TICKET_ID explicitly")
		}
	}

	// 1. Fetch ticket detail (for subject / requester email)
	fmt.Printf("\n=== 1. GET /api/v3/requests/%s ===\n", ticketID)
	reqDetail, err := client.Requests.Get(ctx, ticketID)
	if err != nil {
		log.Fatalf("Requests.Get(%s) failed: %v", ticketID, err)
	}
	var reqEmail string
	if reqDetail.Requester != nil && reqDetail.Requester.EmailID != nil {
		reqEmail = *reqDetail.Requester.EmailID
	}
	fmt.Printf("Ticket #%s: subject=%q, has_notes=%v, has_attachments=%v, requester_email=%q\n",
		reqDetail.ID, reqDetail.Subject, reqDetail.HasNotes, reqDetail.HasAttachments, reqEmail)

	// 2. List conversations (uses StartIndex, NOT Page — SDP rejects "page" on /conversations)
	fmt.Printf("\n=== 2. GET /api/v3/requests/%s/conversations ===\n", ticketID)
	convResp, err := client.Requests.ListConversations(ctx, ticketID, &sdp.ListOptions{
		StartIndex: 1,
		RowCount:   50,
	})
	if err != nil {
		printAPIError("ListConversations", err)
	} else {
		fmt.Printf("Conversations count=%d, has_more=%v\n", len(convResp.Conversations), convResp.ListInfo.HasMoreRows)
		for i, c := range convResp.Conversations {
			fmt.Printf("  [%d] id=%q type=%q show_to_requester=%v has_attachments=%v content_url=%q\n",
				i, c.ID, c.Type, c.ShowToRequester, c.HasAttachments, c.ContentURL)
			if i < 3 && c.ContentURL != "" {
				content, err := client.Requests.GetConversationContent(ctx, c.ContentURL)
				if err != nil {
					printAPIError(fmt.Sprintf("  GetConversationContent(%s)", c.ContentURL), err)
				} else {
					prettyPrint("    content_url payload", content)
				}
			}
		}
	}

	// 3. Raw GET /api/v3/requests/{id}/notes (+ single note GET)
	fmt.Printf("\n=== 3. GET /api/v3/requests/%s/notes (raw probe) ===\n", ticketID)
	notesURL := fmt.Sprintf("%s/api/v3/requests/%s/notes?input_data=%s",
		baseURL, url.PathEscape(ticketID), url.QueryEscape(`{"list_info":{"row_count":20,"start_index":1}}`))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, notesURL, nil)
	if err != nil {
		log.Fatalf("build notes request: %v", err)
	}
	httpReq.Header.Set("authtoken", token)
	httpReq.Header.Set("Accept", "application/vnd.manageengine.sdp.v3+json, application/json")
	var firstNoteID string
	resp, err := httpClient.Do(httpReq)
	if err != nil {
		fmt.Printf("GET /notes failed: %v\n", err)
	} else {
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		fmt.Printf("HTTP %d\n", resp.StatusCode)
		var pretty map[string]any
		if json.Unmarshal(body, &pretty) == nil {
			prettyPrint("notes response", pretty)
			if notesArr, ok := pretty["notes"].([]any); ok && len(notesArr) > 0 {
				if first, ok := notesArr[0].(map[string]any); ok {
					if id, ok := first["id"].(string); ok {
						firstNoteID = id
					}
				}
			}
		} else {
			fmt.Println(string(body))
		}
	}

	if firstNoteID != "" {
		fmt.Printf("\n=== 3b. GET /api/v3/requests/%s/notes/%s (single note probe) ===\n", ticketID, firstNoteID)
		noteURL := fmt.Sprintf("%s/api/v3/requests/%s/notes/%s", baseURL, url.PathEscape(ticketID), url.PathEscape(firstNoteID))
		nReq, err := http.NewRequestWithContext(ctx, http.MethodGet, noteURL, nil)
		if err != nil {
			log.Fatalf("build single note request: %v", err)
		}
		nReq.Header.Set("authtoken", token)
		nReq.Header.Set("Accept", "application/vnd.manageengine.sdp.v3+json, application/json")
		nResp, err := httpClient.Do(nReq)
		if err != nil {
			fmt.Printf("GET /notes/%s failed: %v\n", firstNoteID, err)
		} else {
			defer nResp.Body.Close()
			body, _ := io.ReadAll(nResp.Body)
			fmt.Printf("HTTP %d\n", nResp.StatusCode)
			var pretty map[string]any
			if json.Unmarshal(body, &pretty) == nil {
				prettyPrint("single note response", pretty)
			} else {
				fmt.Println(string(body))
			}
		}
	}

	// 4. Optional live reply probe (ONLY runs if SDP_TEST_REPLY_TO is set!)
	if replyTo != "" {
		fmt.Printf("\n=== 4. POST /api/v3/requests/%s/notifications (type=\"reply\", to=%q) ===\n", ticketID, replyTo)
		subject := fmt.Sprintf("Re: [Request ID :##%s##] : %s", ticketID, reqDetail.Subject)
		sent, err := client.Requests.SendNotification(ctx, ticketID, map[string]any{
			"subject":     subject,
			"description": "<p>Automated reply probe from sdp-go live_conversations_test</p>",
			"to":          []map[string]string{{"email_id": replyTo}},
			"type":        "reply",
		})
		if err != nil {
			printAPIError("SendNotification(type=reply)", err)
		} else {
			prettyPrint("SendNotification response", sent)
		}
	} else {
		fmt.Println("\n=== 4. Reply probe skipped (set SDP_TEST_REPLY_TO=<your-email> to test POST /notifications) ===")
	}

	fmt.Println("\nDone!")
}

func printAPIError(label string, err error) {
	var apiErr *sdp.APIError
	if errors.As(err, &apiErr) {
		fmt.Printf("%s failed (HTTP %d): %v\nRawBody: %s\n", label, apiErr.HTTPStatusCode, err, apiErr.RawBody)
		return
	}
	fmt.Printf("%s failed: %v\n", label, err)
}

func prettyPrint(label string, v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Printf("%s: %+v\n", label, v)
		return
	}
	fmt.Printf("%s:\n%s\n", label, string(b))
}
