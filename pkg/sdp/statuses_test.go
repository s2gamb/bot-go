package sdp_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/s2gamb/bot-go/pkg/sdp"
)

func TestStatusesService_ListAndGet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/statuses":
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"list_info":{"has_more_rows":true,"start_index":1,"row_count":2},
				"statuses":[
					{"id":"2","name":"Открыта","internal_name":"Open","color":"#ff6633","in_progress":true,"deleted":false,"stop_timer":false,"prominent":true},
					{"id":"601","name":"Приостановлена","internal_name":"Приостановлена","color":null,"description":null,"in_progress":true,"deleted":false,"stop_timer":true}
				]
			}`))
		case "/api/v3/statuses/4":
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"status":{
					"id":"4",
					"name":"Выполнена",
					"internal_name":"Resolved",
					"description":"Request Resolved, waiting for approval by Contact",
					"color":"#00ff66",
					"in_progress":false,
					"deleted":false,
					"stop_timer":true,
					"prominent":true
				}
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client, err := sdp.NewClient(srv.URL, sdp.WithAuthToken("test-token"))
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	ctx := context.Background()
	listResp, err := client.Statuses.List(ctx, &sdp.ListOptions{StartIndex: 1, RowCount: 2})
	if err != nil {
		t.Fatalf("Statuses.List failed: %v", err)
	}
	if !listResp.ListInfo.HasMoreRows || len(listResp.Statuses) != 2 {
		t.Fatalf("unexpected statuses list response: %+v", listResp)
	}
	if listResp.Statuses[0].ID != "2" || listResp.Statuses[0].InternalName != "Open" || !listResp.Statuses[0].Prominent {
		t.Fatalf("unexpected statuses[0]: %+v", listResp.Statuses[0])
	}
	if listResp.Statuses[1].ID != "601" || !listResp.Statuses[1].StopTimer || listResp.Statuses[1].Color != "" {
		t.Fatalf("unexpected statuses[1]: %+v", listResp.Statuses[1])
	}

	st, err := client.Statuses.Get(ctx, "4")
	if err != nil {
		t.Fatalf("Statuses.Get failed: %v", err)
	}
	if st.ID != "4" || st.InternalName != "Resolved" || st.InProgress || !st.StopTimer {
		t.Fatalf("unexpected status detail: %+v", st)
	}
}
