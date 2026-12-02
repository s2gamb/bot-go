package sdp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/s2gamb/bot-go/pkg/sdp"
)

func TestStatusRegistryAndBuildListOptions(t *testing.T) {
	reg := NewStatusRegistry(
		[]TicketStatus{
			{Name: "New", Emoji: "🟢"},
			{Name: "Working", Emoji: "🔧"},
			{Name: "Archived", Emoji: "⚫", Terminal: true},
			{Name: "Rejected", Emoji: "❌", Terminal: true},
		},
		TaskStatusConfig{
			Initial:   "Queued",
			Completed: "Finished",
			Options: []TaskStatusOption{
				{Code: "q", Name: "Queued", Emoji: "🟢"},
				{Code: "w", Name: "Working"},
				{Code: "f", Name: "Finished", Emoji: "✅", Terminal: true},
			},
		},
	)

	excluded := reg.ExcludedOpenTicketStatuses()
	if len(excluded) != 2 || excluded[0] != "Archived" || excluded[1] != "Rejected" {
		t.Fatalf("unexpected excluded statuses: %+v", excluded)
	}
	if got := reg.TicketEmoji("working"); got != "🔧" {
		t.Fatalf("expected case-insensitive ticket emoji 🔧, got %q", got)
	}
	if got := reg.TicketEmoji("unconfigured"); got != DefaultStatusEmoji {
		t.Fatalf("expected fallback emoji %q, got %q", DefaultStatusEmoji, got)
	}
	if got := reg.TaskEmoji("Working"); got != "🔧" {
		t.Fatalf("expected inherited task emoji 🔧, got %q", got)
	}
	if !reg.IsTaskTerminal("finished") || reg.IsTaskTerminal("Queued") {
		t.Fatal("unexpected IsTaskTerminal behavior")
	}

	optsMy := BuildListOptions(FilterMyOpen, "99", nil, excluded, 2, 10)
	if optsMy.Page != 2 || optsMy.RowCount != 10 {
		t.Fatalf("unexpected pagination: %+v", optsMy)
	}
	if len(optsMy.SearchCriteria) != 3 || optsMy.SearchCriteria[0].Field != "technician.id" || optsMy.SearchCriteria[0].Value != "99" {
		t.Fatalf("unexpected MyOpen criteria: %+v", optsMy.SearchCriteria)
	}
	for i, wantStatus := range excluded {
		c := optsMy.SearchCriteria[i+1]
		if c.Field != "status.name" || c.Value != wantStatus || c.LogicalOperator != "and" {
			t.Fatalf("expected MyOpen status filter %q with LogicalOperator 'and', got %+v", wantStatus, c)
		}
	}

	optsUn := BuildListOptions(FilterUnassigned, "99", nil, excluded, 1, 8)
	if len(optsUn.SearchCriteria) != 3 || optsUn.SearchCriteria[0].Field != "technician" || optsUn.SearchCriteria[0].Value != nil {
		t.Fatalf("unexpected Unassigned criteria: %+v", optsUn.SearchCriteria)
	}

	optsGrp := BuildListOptions(FilterMyGroups, "99", []string{"301", "601"}, excluded, 0, 0)
	if optsGrp.Page != 1 || optsGrp.RowCount != 8 {
		t.Fatalf("expected clamped defaults page=1 rowCount=8, got page=%d rowCount=%d", optsGrp.Page, optsGrp.RowCount)
	}
	if len(optsGrp.SearchCriteria) != 4 {
		t.Fatalf("expected 4 MyGroups criteria (2 groups + 2 excluded statuses), got %+v", optsGrp.SearchCriteria)
	}
	if optsGrp.SearchCriteria[0].Field != "group.id" || optsGrp.SearchCriteria[0].Value != "301" || optsGrp.SearchCriteria[0].LogicalOperator != "" {
		t.Fatalf("unexpected MyGroups criteria[0]: %+v", optsGrp.SearchCriteria[0])
	}
	if optsGrp.SearchCriteria[1].Field != "group.id" || optsGrp.SearchCriteria[1].Value != "601" || optsGrp.SearchCriteria[1].LogicalOperator != "or" {
		t.Fatalf("unexpected MyGroups criteria[1]: %+v", optsGrp.SearchCriteria[1])
	}
	if optsGrp.SearchCriteria[2].Field != "status.name" || optsGrp.SearchCriteria[2].LogicalOperator != "and" {
		t.Fatalf("unexpected MyGroups criteria[2]: %+v", optsGrp.SearchCriteria[2])
	}

	// Empty excluded statuses produces only the primary filter criterion
	optsNoExcl := BuildListOptions(FilterMyOpen, "99", nil, nil, 1, 8)
	if len(optsNoExcl.SearchCriteria) != 1 {
		t.Fatalf("expected 1 criterion when excludedStatuses is empty, got %+v", optsNoExcl.SearchCriteria)
	}

	if got := ParseFilterKind("unknown"); got != FilterMyOpen {
		t.Fatalf("expected fallback FilterMyOpen, got %q", got)
	}
	if len(AllFilters()) != 3 {
		t.Fatalf("expected 3 filters, got %d", len(AllFilters()))
	}

	// Verify TicketOptions, ResolveTicketCode, and deduplication
	falseVal := false
	dedupReg := NewStatusRegistry(
		[]TicketStatus{
			{ID: "2", Name: "Open", InternalName: "Open", Emoji: "🟢"},
			{ID: "2", Name: "open", Emoji: "🔴"},
			{ID: "301", Name: "Internal Only", Emoji: "🔒", Selectable: &falseVal},
			{ID: "1", Name: "Closed", InternalName: "Closed", Emoji: "⚫", Terminal: true},
			{ID: "1", Name: "CLOSED", Emoji: "⚫", Terminal: true},
		},
		TaskStatusConfig{
			Initial:   "Open",
			Completed: "Closed",
			Options: []TaskStatusOption{
				{Name: "Open"},
				{Name: "OPEN"},
				{ID: "1", Name: "Closed", Terminal: true},
			},
		},
	)
	if len(dedupReg.ExcludedOpenTicketStatuses()) != 1 {
		t.Fatalf("expected deduplicated excludedOpen of length 1, got %+v", dedupReg.ExcludedOpenTicketStatuses())
	}
	tOpts := dedupReg.TicketOptions()
	if len(tOpts) != 2 {
		t.Fatalf("expected 2 selectable ticket options (excluding Selectable=false), got %+v", tOpts)
	}
	if opt2, ok := dedupReg.ResolveTicketCode("2"); !ok || opt2.Name != "Open" {
		t.Fatalf("expected ticket code '2' to resolve to Open, got %+v (ok=%v)", opt2, ok)
	}
	if len(dedupReg.TaskOptions()) != 2 {
		t.Fatalf("expected deduplicated task options of length 2, got %+v", dedupReg.TaskOptions())
	}
}

func TestFetchStatusesAndInferStatusEmoji(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/statuses" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("authtoken") != "svc-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		calls++
		if calls == 1 {
			_, _ = w.Write([]byte(`{
				"response_status": [{"status_code": 2000, "status": "success"}],
				"statuses": [
					{"id": "2", "name": "Открыта", "internal_name": "Open", "color": "#ff6633", "in_progress": true, "deleted": false, "stop_timer": false, "prominent": true},
					{"id": "4", "name": "Выполнена", "internal_name": "Resolved", "color": "#00ff66", "in_progress": false, "deleted": false, "stop_timer": true, "prominent": true},
					{"id": "888", "name": "Obsolete", "internal_name": "Obsolete", "in_progress": false, "deleted": true}
				],
				"list_info": {"has_more_rows": true, "start_index": 1, "row_count": 3}
			}`))
			return
		}
		_, _ = w.Write([]byte(`{
			"response_status": [{"status_code": 2000, "status": "success"}],
			"statuses": [
				{"id": "601", "name": "Приостановлена", "internal_name": "Приостановлена", "color": null, "description": null, "in_progress": true, "deleted": false, "stop_timer": true},
				{"id": "901", "name": "Отменена", "internal_name": "Cancelled", "color": null, "in_progress": false, "deleted": false, "stop_timer": false, "prominent": true}
			],
			"list_info": {"has_more_rows": false, "start_index": 4, "row_count": 2}
		}`))
	}))
	defer srv.Close()

	svc, err := NewService(srv.URL, "svc-token", "udf_tg_id", false)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	statuses, err := svc.FetchStatuses(context.Background())
	if err != nil {
		t.Fatalf("FetchStatuses: %v", err)
	}
	if calls != 2 || len(statuses) != 4 {
		t.Fatalf("expected 2 paginated calls and 4 non-deleted statuses, got calls=%d statuses=%+v", calls, statuses)
	}
	if got := InferStatusEmoji(statuses[0].InternalName, statuses[0].Color, statuses[0].InProgress, statuses[0].StopTimer); got != "🔴" {
		t.Fatalf("expected 🔴 for Open, got %q", got)
	}
	if got := InferStatusEmoji(statuses[1].InternalName, statuses[1].Color, statuses[1].InProgress, statuses[1].StopTimer); got != "⚪" {
		t.Fatalf("expected ⚪ for Resolved, got %q", got)
	}
	if got := InferStatusEmoji("In Progress", "", true, false); got != "🔥" {
		t.Fatalf("expected 🔥 for In Progress, got %q", got)
	}
	if got := InferStatusEmoji("Assigned", "", true, false); got != "🟠" {
		t.Fatalf("expected 🟠 for Assigned, got %q", got)
	}
	if got := InferStatusEmoji("Onhold", "", true, true); got != "" {
		t.Fatalf("expected empty emoji for Onhold, got %q", got)
	}
	if got := InferStatusEmoji(statuses[2].InternalName, statuses[2].Color, statuses[2].InProgress, statuses[2].StopTimer); got != "⏳" {
		t.Fatalf("expected ⏳ for custom stop_timer status, got %q", got)
	}
	if got := InferStatusEmoji(statuses[3].InternalName, statuses[3].Color, statuses[3].InProgress, statuses[3].StopTimer); got != "❌" {
		t.Fatalf("expected ❌ for Cancelled, got %q", got)
	}
}

func TestService_MockSDPServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("authtoken")
		switch r.URL.Path {
		case "/api/v3/technicians":
			if token != "svc-token" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"response_status":{"status_code":4000,"status":"failed"}}`))
				return
			}
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"technicians":[{"id":"42","name":"Alice Tech"}]
			}`))
		case "/api/v3/requests":
			if token != "user-token" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"response_status":{"status_code":4000,"status":"failed"}}`))
				return
			}
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"list_info":{"has_more_rows":false,"page":1,"row_count":8},
				"requests":[{"id":"606","subject":"VPN issue"}]
			}`))
		case "/api/v3/requests/606":
			if token != "user-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"request":{"id":"606","subject":"VPN issue"}
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	svc, err := NewService(srv.URL, "svc-token", "udf_tg_id", false)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}

	ctx := context.Background()
	tech, err := svc.FindTechnicianByTelegramID(ctx, 123456)
	if err != nil {
		t.Fatalf("FindTechnicianByTelegramID failed: %v", err)
	}
	if tech.ID != "42" || tech.Name != "Alice Tech" {
		t.Fatalf("unexpected tech: %+v", tech)
	}

	if err := svc.ValidateTechnicianToken(ctx, "user-token"); err != nil {
		t.Fatalf("ValidateTechnicianToken valid failed: %v", err)
	}
	badErr := svc.ValidateTechnicianToken(ctx, "wrong-token")
	if badErr == nil || !IsAuthError(badErr) {
		t.Fatalf("expected IsAuthError for wrong token, got %v", badErr)
	}

	listResp, err := svc.ListRequests(ctx, "user-token", FilterMyOpen, "42", nil, 1, 8)
	if err != nil || len(listResp.Requests) != 1 || listResp.Requests[0].ID != "606" {
		t.Fatalf("ListRequests unexpected: %+v, err=%v", listResp, err)
	}

	// FilterMyGroups with no groups should return empty immediately without hitting /api/v3/requests
	emptyGrpResp, err := svc.ListRequests(ctx, "user-token", FilterMyGroups, "42", nil, 1, 8)
	if err != nil || len(emptyGrpResp.Requests) != 0 {
		t.Fatalf("expected empty response for MyGroups with 0 groups, got %+v, err=%v", emptyGrpResp, err)
	}

	req, err := svc.GetRequest(ctx, "user-token", "606")
	if err != nil || req.Subject != "VPN issue" {
		t.Fatalf("GetRequest unexpected: %+v, err=%v", req, err)
	}

	if gotURL := svc.TicketWebURL("606"); gotURL != srv.URL+"/WorkOrder.do?woMode=viewWO&woID=606" {
		t.Fatalf("unexpected TicketWebURL: %q", gotURL)
	}

	// Ensure sdp.APIError check works directly
	if !IsAuthError(&sdp.APIError{HTTPStatusCode: http.StatusForbidden}) {
		t.Fatal("expected 403 to be recognized as auth error")
	}
	if !IsAuthError(&sdp.APIError{
		HTTPStatusCode: http.StatusBadRequest,
		ResponseStatus: sdp.FlexibleResponseStatus{
			{
				StatusCode: 4000,
				Status:     "failed",
				Messages: []sdp.ResponseMessage{
					{Message: "Support Rep key in the request is invalid. Unable to authenticate."},
				},
			},
		},
	}) {
		t.Fatal("expected HTTP 400 invalid Support Rep key to be recognized as auth error")
	}
}
