package sdp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestListTimeline_MergeSortDedupeAndStartIndex(t *testing.T) {
	ctx := context.Background()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("authtoken") != "tech-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		// Live SDP rejects "page" in /conversations list_info; assert start_index is used instead.
		if raw := r.URL.Query().Get("input_data"); strings.Contains(raw, `"page"`) {
			t.Errorf("unexpected 'page' in %s query: %s", r.URL.Path, raw)
		}
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/api/v3/requests/619/notes":
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"list_info":{"has_more_rows":false,"start_index":1,"row_count":2},
				"notes":[
					{"id":"9601","show_to_requester":false,"added_by":{"name":"admin"},"added_time":{"display_value":"30/11/2026 17:18","value":"2000"}},
					{"id":"9602","show_to_requester":true,"created_by":{"name":"alice"},"created_time":{"display_value":"30/11/2026 17:25","value":"4000"}}
				]
			}`))
		case "/api/v3/requests/619/conversations":
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"list_info":{"has_more_rows":false,"start_index":1,"row_count":3},
				"conversations":[
					{"id":"1015","type":"conversation","sender":{"name":"Customer"},"sent_time":{"display_value":"30/11/2026 17:10","value":"1000"},"content_url":"/api/v3/requests/619/notifications/1015"},
					{"id":"1028","type":"reply","sender":{"name":"Tech"},"sent_time":{"display_value":"30/11/2026 17:20","value":"3000"},"has_attachments":true,"content_url":"/api/v3/requests/619/notifications/1028"},
					{"id":"9601","type":"note","sent_time":{"value":"2000"}}
				]
			}`))
		case "/api/v3/requests/619/notifications/1028":
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"notification":{
					"id":"1028",
					"type":"reply",
					"subject":"Re: [Request ID :^@619^@] : VPN issue",
					"description":"<p>Please retry now</p>",
					"sender":{"name":"Tech","email_id":"tech@example.com"},
					"to":[{"name":"Customer","email_id":"cust@example.com"}],
					"cc":[{"name":"Boss","email_id":"boss@example.com"}],
					"attachments":[{"id":"88","name":"guide.pdf","content_url":"/api/v3/requests/619/attachments/88/download"}]
				}
			}`))
		case "/api/v3/requests/619/notes/9601":
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"note":{
					"id":"9601",
					"description":"<p>Private investigation</p>",
					"show_to_requester":false,
					"added_by":{"name":"admin"},
					"added_time":{"display_value":"30/11/2026 17:18","value":"2000"}
				}
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	svc, err := NewService(srv.URL, "svc-token", "udf_tg", false)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	res, err := svc.ListTimeline(ctx, "tech-token", "619")
	if err != nil {
		t.Fatalf("ListTimeline: %v", err)
	}
	if res.Capped {
		t.Fatal("expected Capped=false")
	}
	// 2 notes + 2 conversations (1 duplicate type="note" conversation dropped) = 4
	if len(res.Entries) != 4 {
		t.Fatalf("expected 4 merged entries, got %d: %+v", len(res.Entries), res.Entries)
	}
	wantOrder := []string{"9602", "1028", "9601", "1015"}
	for i, wantID := range wantOrder {
		if res.Entries[i].ID != wantID {
			t.Fatalf("entry[%d]: got ID %q, want %q (all=%+v)", i, res.Entries[i].ID, wantID, res.Entries)
		}
	}
	if res.Entries[2].Author != "admin" || res.Entries[2].Public {
		t.Fatalf("unexpected note 9601 entry: %+v", res.Entries[2])
	}

	// Detail via content_url
	convDet, err := svc.GetTimelineDetail(ctx, "tech-token", "619", TimelineKindConversation, "1028", "/api/v3/requests/619/notifications/1028")
	if err != nil {
		t.Fatalf("GetTimelineDetail(conv): %v", err)
	}
	if convDet.BodyHTML != "<p>Please retry now</p>" || len(convDet.To) != 1 || len(convDet.CC) != 1 || len(convDet.Attachments) != 1 {
		t.Fatalf("unexpected conversation detail: %+v", convDet)
	}

	// Detail with empty knownContentURL (simulating expired TimelineCache) still resolves /notifications/{id}
	convDetCold, err := svc.GetTimelineDetail(ctx, "tech-token", "619", TimelineKindConversation, "1028", "")
	if err != nil {
		t.Fatalf("GetTimelineDetail(conv, cold cache): %v", err)
	}
	if convDetCold.BodyHTML != "<p>Please retry now</p>" || len(convDetCold.Attachments) != 1 {
		t.Fatalf("unexpected cold-cache conversation detail: %+v", convDetCold)
	}

	// Detail for note
	noteDet, err := svc.GetTimelineDetail(ctx, "tech-token", "619", TimelineKindNote, "9601", "")
	if err != nil {
		t.Fatalf("GetTimelineDetail(note): %v", err)
	}
	if noteDet.BodyHTML != "<p>Private investigation</p>" || noteDet.Entry.Author != "admin" {
		t.Fatalf("unexpected note detail: %+v", noteDet)
	}
}

func TestAddNote_ReplyToRequester_PlainTextToHTML_And_ReplySubject(t *testing.T) {
	ctx := context.Background()
	var capturedNote, capturedNotif map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		var body map[string]any
		_ = json.Unmarshal([]byte(r.FormValue("input_data")), &body)
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/api/v3/requests/619/notes":
			capturedNote = body["note"].(map[string]any)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"response_status":{"status_code":2000,"status":"success"},"note":{"id":"9700"}}`))
		case "/api/v3/requests/619/notifications":
			capturedNotif = body["notification"].(map[string]any)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"response_status":{"status_code":2000,"status":"success"},"notification":{"id":"1029"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	svc, _ := NewService(srv.URL, "svc-token", "udf_tg", false)

	if _, err := svc.AddNote(ctx, "tech-token", "619", "Check <script> & see https://example.com/a.\nLine 2", true); err != nil {
		t.Fatalf("AddNote: %v", err)
	}
	wantHTML := `Check &lt;script&gt; &amp; see <a href="https://example.com/a">https://example.com/a</a>.<br>Line 2`
	if capturedNote["description"] != wantHTML || capturedNote["show_to_requester"] != true {
		t.Fatalf("unexpected AddNote payload: %+v", capturedNote)
	}

	subj := FormatReplySubject("619", "VPN broken", "^@")
	if subj != "Re: [Request ID :^@619^@] : VPN broken" {
		t.Fatalf("unexpected FormatReplySubject: %q", subj)
	}
	if already := FormatReplySubject("619", "Re: [Request ID :^@619^@] : VPN broken", "^@"); already != "Re: [Request ID :^@619^@] : VPN broken" {
		t.Fatalf("expected existing Request ID tag not to duplicate, got %q", already)
	}

	if _, err := svc.ReplyToRequester(ctx, "tech-token", "619", subj, "Hello\nWorld", []string{"cust@example.com"}, []string{"cc@example.com", "CC@example.com"}); err != nil {
		t.Fatalf("ReplyToRequester: %v", err)
	}
	if capturedNotif["type"] != "reply" || capturedNotif["subject"] != subj || capturedNotif["description"] != "Hello<br>World" {
		t.Fatalf("unexpected ReplyToRequester payload: %+v", capturedNotif)
	}
	if ccList, ok := capturedNotif["cc"].([]any); !ok || len(ccList) != 1 {
		t.Fatalf("expected deduplicated CC list of 1, got: %+v", capturedNotif["cc"])
	}
}
