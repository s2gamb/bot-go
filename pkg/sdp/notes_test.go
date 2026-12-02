package sdp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/s2gamb/bot-go/pkg/sdp"
)

func TestRequestsService_Notes(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("authtoken") != "test-token" {
			t.Errorf("missing or invalid authtoken: %q", r.Header.Get("authtoken"))
		}
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/requests/619/notes":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"response_status": [{"status_code": 2000, "status": "success"}],
				"list_info": {"has_more_rows": false, "start_index": 1, "row_count": 1},
				"notes": [{
					"id": "9601",
					"show_to_requester": false,
					"added_by": {"id": "1", "name": "administrator"},
					"added_time": {"display_value": "30/11/2026 05:18 PM", "value": "1796048280000"}
				}]
			}`))

		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/requests/619/notes/9601":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"response_status": {"status_code": 2000, "status": "success"},
				"note": {
					"id": "9601",
					"description": "<p>Checked firewall logs</p>",
					"show_to_requester": false,
					"has_attachments": true,
					"added_by": {"id": "1", "name": "administrator"},
					"added_time": {"display_value": "30/11/2026 05:18 PM", "value": "1796048280000"},
					"attachments": [{
						"id": "88",
						"name": "fw.log",
						"content_url": "/api/v3/requests/619/attachments/88/download"
					}]
				}
			}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/requests/619/notes":
			if err := r.ParseForm(); err != nil {
				t.Fatalf("failed to parse form: %v", err)
			}
			var body map[string]any
			if err := json.Unmarshal([]byte(r.FormValue("input_data")), &body); err != nil {
				t.Fatalf("invalid input_data JSON: %v", err)
			}
			noteObj, ok := body["note"].(map[string]any)
			if !ok {
				t.Fatalf("expected 'note' wrapper in input_data, got: %v", body)
			}
			if noteObj["description"] != "<p>Internal check</p>" {
				t.Errorf("unexpected note description: %v", noteObj["description"])
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{
				"response_status": {"status_code": 2000, "status": "success"},
				"note": {
					"id": "9602",
					"description": "<p>Internal check</p>",
					"show_to_requester": true,
					"added_by": {"id": "1", "name": "administrator"}
				}
			}`))

		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	client, err := sdp.NewClient(ts.URL, sdp.WithAuthToken("test-token"))
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	ctx := context.Background()

	// 1. ListNotes (array response_status + added_by/added_time)
	listResp, err := client.Requests.ListNotes(ctx, "619", &sdp.ListOptions{StartIndex: 1, RowCount: 100})
	if err != nil {
		t.Fatalf("ListNotes failed: %v", err)
	}
	if len(listResp.Notes) != 1 || listResp.Notes[0].ID != "9601" {
		t.Fatalf("unexpected notes list: %+v", listResp.Notes)
	}
	if listResp.Notes[0].AddedBy == nil || listResp.Notes[0].AddedBy.Name != "administrator" {
		t.Fatalf("expected added_by=administrator, got %+v", listResp.Notes[0].AddedBy)
	}
	if listResp.Notes[0].AddedTime == nil || listResp.Notes[0].AddedTime.Value != "1796048280000" {
		t.Fatalf("expected added_time millis, got %+v", listResp.Notes[0].AddedTime)
	}

	// 2. GetNote (object response_status + description + attachments)
	note, err := client.Requests.GetNote(ctx, "619", "9601")
	if err != nil {
		t.Fatalf("GetNote failed: %v", err)
	}
	if note.Description == nil || *note.Description != "<p>Checked firewall logs</p>" {
		t.Fatalf("unexpected note description: %v", note.Description)
	}
	if !note.HasAttachments || len(note.Attachments) != 1 || note.Attachments[0].Name != "fw.log" {
		t.Fatalf("unexpected note attachments: %+v", note.Attachments)
	}

	// 3. AddNote
	created, err := client.Requests.AddNote(ctx, "619", map[string]any{
		"description":       "<p>Internal check</p>",
		"show_to_requester": true,
	})
	if err != nil {
		t.Fatalf("AddNote failed: %v", err)
	}
	if created.ID != "9602" || !created.ShowToRequester {
		t.Fatalf("unexpected created note: %+v", created)
	}
}
