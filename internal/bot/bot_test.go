package bot

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/s2gamb/bot-go/internal/config"
	"github.com/s2gamb/bot-go/internal/crypto"
	"github.com/s2gamb/bot-go/internal/sdp"
	"github.com/s2gamb/bot-go/internal/store"
)

const testFixtureConfigJSON = `{
  "statuses": {
    "tickets": [
      { "name": "Открыта", "emoji": "🟢" },
      { "name": "Назначена", "emoji": "🔵" },
      { "name": "В работе", "emoji": "🔧" },
      { "name": "Приостановлена", "emoji": "🟡" },
      { "name": "Выполнена", "emoji": "✅", "terminal": true },
      { "name": "Закрыта", "emoji": "⚫", "terminal": true },
      { "name": "Отменена", "emoji": "❌", "terminal": true }
    ],
    "tasks": {
      "initial": "Открыта",
      "completed": "Выполнена",
      "options": [
        { "code": "op", "name": "Открыта", "emoji": "🟢" },
        { "code": "ip", "name": "В работе", "emoji": "🔧" },
        { "code": "oh", "name": "Приостановлена", "emoji": "🟡" },
        { "code": "cm", "name": "Выполнена", "emoji": "✅", "terminal": true },
        { "code": "cl", "name": "Закрыта", "emoji": "⚫", "terminal": true },
        { "code": "cn", "name": "Отменена", "emoji": "❌", "terminal": true }
      ]
    }
  }
}`

func loadTestInstanceConfig(t *testing.T) *config.InstanceConfig {
	t.Helper()
	ic, err := config.ParseInstanceConfig([]byte(testFixtureConfigJSON))
	if err != nil {
		t.Fatalf("ParseInstanceConfig: %v", err)
	}
	return ic
}

func TestCallbackEncodingDecoding(t *testing.T) {
	// List callback
	listData := EncodeListCallback(sdp.FilterUnassigned, 3)
	if listData != "l:un:3" {
		t.Fatalf("unexpected listData: %q", listData)
	}
	f, page, ok := DecodeListCallback(listData)
	if !ok || f != sdp.FilterUnassigned || page != 3 {
		t.Fatalf("DecodeListCallback failed: f=%q page=%d ok=%v", f, page, ok)
	}

	// Filter picker callback
	fpData := EncodeFilterPickerCallback(sdp.FilterMyGroups, 2)
	if fpData != "fp:grp:2" {
		t.Fatalf("unexpected fpData: %q", fpData)
	}
	f2, page2, ok := DecodeFilterPickerCallback(fpData)
	if !ok || f2 != sdp.FilterMyGroups || page2 != 2 {
		t.Fatalf("DecodeFilterPickerCallback failed: f=%q page=%d ok=%v", f2, page2, ok)
	}

	// Detail callback
	detData := EncodeDetailCallback("606", sdp.FilterMyOpen, 1)
	if detData != "d:606:my:1" {
		t.Fatalf("unexpected detData: %q", detData)
	}
	tID, f3, page3, ok := DecodeDetailCallback(detData)
	if !ok || tID != "606" || f3 != sdp.FilterMyOpen || page3 != 1 {
		t.Fatalf("DecodeDetailCallback failed: id=%q f=%q page=%d ok=%v", tID, f3, page3, ok)
	}

	// Action callback (without sub-payload)
	actData := EncodeActionCallback("notes", "606", sdp.FilterMyOpen, 1)
	if actData != "a:notes:606:my:1" {
		t.Fatalf("unexpected actData: %q", actData)
	}
	actID, tID2, f4, page4, sub, ok := DecodeActionCallback(actData)
	if !ok || actID != "notes" || tID2 != "606" || f4 != sdp.FilterMyOpen || page4 != 1 || sub != "" {
		t.Fatalf("DecodeActionCallback failed: act=%q id=%q f=%q page=%d sub=%q ok=%v", actID, tID2, f4, page4, sub, ok)
	}

	// Action callback (with multi-segment sub-payload)
	subData := EncodeActionSubCallback("tsk", "606", sdp.FilterMyGroups, 2, "v:987654:3")
	if subData != "a:tsk:606:grp:2:v:987654:3" {
		t.Fatalf("unexpected subData: %q", subData)
	}
	actID2, tID3, f5, page5, sub2, ok := DecodeActionCallback(subData)
	if !ok || actID2 != "tsk" || tID3 != "606" || f5 != sdp.FilterMyGroups || page5 != 2 || sub2 != "v:987654:3" {
		t.Fatalf("DecodeActionCallback(sub) failed: act=%q id=%q f=%q page=%d sub=%q ok=%v", actID2, tID3, f5, page5, sub2, ok)
	}

	// Root list action callback (v2 Create Ticket)
	listActData := EncodeListActionCallback(ListRouteCreateTicket, sdp.FilterMyGroups, 2, "step1")
	if listActData != "c:new:grp:2:step1" {
		t.Fatalf("unexpected listActData: %q", listActData)
	}
	laID, f6, page6, laSub, ok := DecodeListActionCallback(listActData)
	if !ok || laID != ListRouteCreateTicket || f6 != sdp.FilterMyGroups || page6 != 2 || laSub != "step1" {
		t.Fatalf("DecodeListActionCallback failed: act=%q f=%q page=%d sub=%q ok=%v", laID, f6, page6, laSub, ok)
	}
}

func TestRouter_EndToEndFlow(t *testing.T) {
	ctx := context.Background()

	// 1. Setup mock SupportCenter Plus server
	sdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("authtoken")
		switch r.URL.Path {
		case "/api/v3/technicians":
			if token != "svc-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"technicians":[{"id":"42","name":"Alice Tech"}]
			}`))
		case "/api/v3/requests":
			if token != "alice-valid-token" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"response_status":{"status_code":4000,"status":"failed"}}`))
				return
			}
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"list_info":{"has_more_rows":true,"page":1,"row_count":8},
				"requests":[{"id":"606","subject":"Printer on 3rd floor is offline"}]
			}`))
		case "/api/v3/requests/606":
			if token != "alice-valid-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"request":{
					"id":"606",
					"subject":"Printer on 3rd floor is offline",
					"description":"<p>Error code <b>E-42</b> <img src='img.png'/></p>",
					"status":{"id":"1","name":"Open"}
				}
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer sdpSrv.Close()

	// 2. Setup mock Telegram Bot API server
	var (
		mu          sync.Mutex
		tgCalls     []string
		lastSentTxt string
	)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		bodyStr := string(bodyBytes)

		mu.Lock()
		tgCalls = append(tgCalls, r.URL.Path)
		lastSentTxt = bodyStr
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/getMe") {
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":999,"is_bot":true,"first_name":"SDPBot"}}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/deleteMessage") || strings.HasSuffix(r.URL.Path, "/answerCallbackQuery") {
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":10,"date":1700000000,"chat":{"id":777,"type":"private"},"text":"ok"}}`))
	}))
	defer tgSrv.Close()

	// 3. Initialize store, sdp service, router, and bot
	db, err := store.OpenSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite failed: %v", err)
	}
	defer db.Close()

	cipher, _ := crypto.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	st := store.NewTechnicianStore(db, cipher)
	sdpSvc, err := sdp.NewService(sdpSrv.URL, "svc-token", "udf_tg_id", false)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	sdpSvc.SetStatusRegistry(loadTestInstanceConfig(t).StatusRegistry())

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := NewRouter(st, sdpSvc, 8, logger)

	b, err := tgbot.New("123:TESTTOKEN",
		tgbot.WithServerURL(tgSrv.URL),
		tgbot.WithNotAsyncHandlers(),
		tgbot.WithDefaultHandler(router.DefaultHandler),
	)
	if err != nil {
		t.Fatalf("tgbot.New failed: %v", err)
	}
	router.Register(b)

	// Step A: /start before authenticating -> prompts for /auth
	b.ProcessUpdate(ctx, &models.Update{
		ID: 1,
		Message: &models.Message{
			ID:   100,
			From: &models.User{ID: 777},
			Chat: models.Chat{ID: 777, Type: models.ChatTypePrivate},
			Text: "/start",
			Entities: []models.MessageEntity{
				{Type: models.MessageEntityTypeBotCommand, Offset: 0, Length: 6},
			},
		},
	})
	mu.Lock()
	if !strings.Contains(lastSentTxt, "/auth") {
		t.Fatalf("expected /auth prompt before linking, got: %s", lastSentTxt)
	}
	mu.Unlock()

	// Step B: /auth alice-valid-token -> deletes message and stores encrypted token
	b.ProcessUpdate(ctx, &models.Update{
		ID: 2,
		Message: &models.Message{
			ID:   101,
			From: &models.User{ID: 777},
			Chat: models.Chat{ID: 777, Type: models.ChatTypePrivate},
			Text: "/auth alice-valid-token",
			Entities: []models.MessageEntity{
				{Type: models.MessageEntityTypeBotCommand, Offset: 0, Length: 5},
			},
		},
	})
	mu.Lock()
	if !strings.Contains(lastSentTxt, "Authenticated as") || !strings.Contains(lastSentTxt, "Alice Tech") {
		t.Fatalf("expected authentication confirmation, got: %s", lastSentTxt)
	}
	mu.Unlock()

	// Step C: /start after authenticating -> renders ticket list with #606
	b.ProcessUpdate(ctx, &models.Update{
		ID: 3,
		Message: &models.Message{
			ID:   102,
			From: &models.User{ID: 777},
			Chat: models.Chat{ID: 777, Type: models.ChatTypePrivate},
			Text: "/start",
			Entities: []models.MessageEntity{
				{Type: models.MessageEntityTypeBotCommand, Offset: 0, Length: 6},
			},
		},
	})
	mu.Lock()
	if !strings.Contains(lastSentTxt, "My Open Tickets") || !strings.Contains(lastSentTxt, "#606") {
		t.Fatalf("expected ticket list with #606, got: %s", lastSentTxt)
	}
	_, markupPart, hasMarkup := strings.Cut(lastSentTxt, `name="reply_markup"`)
	if !hasMarkup {
		t.Fatalf("expected reply_markup in ticket list payload, got: %s", lastSentTxt)
	}
	idxTicket := strings.Index(markupPart, "#606")
	idxPage := strings.Index(markupPart, "Page 1")
	idxFilter := strings.Index(markupPart, "Filter:")
	idxRefresh := strings.Index(markupPart, "Refresh")
	if idxTicket < 0 || idxPage <= idxTicket || idxFilter <= idxPage || idxRefresh <= idxFilter {
		t.Fatalf("expected 4-zone Ticket List order (Ticket -> Paginator -> Filter -> Refresh), got: %s", lastSentTxt)
	}
	mu.Unlock()

	// Step D: Click ticket #606 detail callback ("d:606:my:1")
	var mim models.MaybeInaccessibleMessage
	_ = json.Unmarshal([]byte(`{"message_id":10,"date":1700000000,"chat":{"id":777,"type":"private"}}`), &mim)

	b.ProcessUpdate(ctx, &models.Update{
		ID: 4,
		CallbackQuery: &models.CallbackQuery{
			ID:      "cb-1",
			From:    models.User{ID: 777},
			Message: mim,
			Data:    "d:606:my:1",
		},
	})
	mu.Lock()
	if !strings.Contains(lastSentTxt, "E-42") || !strings.Contains(lastSentTxt, "[Image #1]") {
		t.Fatalf("expected ticket detail with sanitized description and [Image #1], got: %s", lastSentTxt)
	}
	mu.Unlock()
}

func TestTasksProvider_EndToEndFlow(t *testing.T) {
	ctx := context.Background()

	// 1. Setup mock SupportCenter Plus server with populated (#606) and empty (#607) task lists
	sdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("authtoken")
		if token != "alice-valid-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v3/requests/606":
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"request":{
					"id":"606",
					"subject":"Printer on 3rd floor is offline",
					"status":{"id":"1","name":"Открыта"}
				}
			}`))
		case "/api/v3/requests/606/tasks":
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"list_info":{"has_more_rows":true,"page":1,"row_count":8},
				"tasks":[
					{"id":"501","title":"Check power cable","status":{"id":"1","name":"Открыта"}},
					{"id":"502","title":"Replace toner","status":{"id":"3","name":"Выполнена"}}
				]
			}`))
		case "/api/v3/requests/606/tasks/501":
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"task":{
					"id":"501",
					"title":"Check power cable",
					"description":"<p>Verify <b>AC outlet</b></p>",
					"status":{"id":"1","name":"В работе"},
					"owner":{"id":"42","name":"Alice Tech"},
					"percent_complete":40
				}
			}`))
		case "/api/v3/requests/607/tasks":
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"list_info":{"has_more_rows":false,"page":1,"row_count":8},
				"tasks":[]
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer sdpSrv.Close()

	// 2. Setup mock Telegram Bot API server capturing both answerCallbackQuery and editMessageText
	var (
		mu              sync.Mutex
		lastEditTxt     string
		lastCallbackAns string
	)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		bodyStr := string(bodyBytes)

		mu.Lock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			lastEditTxt = bodyStr
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			lastCallbackAns = bodyStr
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/getMe") {
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":999,"is_bot":true,"first_name":"SDPBot"}}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/answerCallbackQuery") {
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":10,"date":1700000000,"chat":{"id":777,"type":"private"},"text":"ok"}}`))
	}))
	defer tgSrv.Close()

	// 3. Initialize store (pre-authenticated technician), sdp service, router with TasksProvider
	db, err := store.OpenSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite failed: %v", err)
	}
	defer db.Close()

	cipher, _ := crypto.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	st := store.NewTechnicianStore(db, cipher)
	if err := st.Upsert(ctx, store.TechnicianRecord{
		TelegramUserID:    777,
		SDPTechnicianID:   "42",
		SDPTechnicianName: "Alice Tech",
	}, "alice-valid-token"); err != nil {
		t.Fatalf("Upsert technician failed: %v", err)
	}

	sdpSvc, err := sdp.NewService(sdpSrv.URL, "svc-token", "udf_tg_id", false)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	sdpSvc.SetStatusRegistry(loadTestInstanceConfig(t).StatusRegistry())

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	tasksProvider := NewTasksProvider(sdpSvc, store.NewSupportRepStore(db), 8, logger)
	router := NewRouter(st, sdpSvc, 8, logger, tasksProvider)

	b, err := tgbot.New("123:TESTTOKEN",
		tgbot.WithServerURL(tgSrv.URL),
		tgbot.WithNotAsyncHandlers(),
		tgbot.WithDefaultHandler(router.DefaultHandler),
	)
	if err != nil {
		t.Fatalf("tgbot.New failed: %v", err)
	}
	router.Register(b)

	var mim models.MaybeInaccessibleMessage
	_ = json.Unmarshal([]byte(`{"message_id":10,"date":1700000000,"chat":{"id":777,"type":"private"}}`), &mim)

	sendCB := func(id int64, data string) {
		b.ProcessUpdate(ctx, &models.Update{
			ID: id,
			CallbackQuery: &models.CallbackQuery{
				ID:      "cb-tsk",
				From:    models.User{ID: 777},
				Message: mim,
				Data:    data,
			},
		})
	}

	// Step A: Ticket detail renders "✅ Tasks" button with callback "a:tsk:606:my:1"
	sendCB(1, "d:606:my:1")
	mu.Lock()
	if !strings.Contains(lastEditTxt, "Tasks") || !strings.Contains(lastEditTxt, "a:tsk:606:my:1") {
		t.Fatalf("expected Tasks button on ticket detail, got: %s", lastEditTxt)
	}
	mu.Unlock()

	// Step B: Clicking "✅ Tasks" renders populated task list, Next pagination, Add Task, and Back to Ticket
	sendCB(2, "a:tsk:606:my:1")
	mu.Lock()
	for _, want := range []string{
		"Tasks for Ticket #606",
		"Check power cable",
		"Replace toner",
		"a:tsk:606:my:1:v:501:1",
		"a:tsk:606:my:1:p:2",
		"Add Task",
		"a:tsk:606:my:1:add",
		"d:606:my:1",
	} {
		if !strings.Contains(lastEditTxt, want) {
			t.Fatalf("expected %q in task list edit, got: %s", want, lastEditTxt)
		}
	}
	mu.Unlock()

	// Step C: Clicking task #501 renders task detail with sanitized description & Back to Tasks breadcrumb
	sendCB(3, "a:tsk:606:my:1:v:501:1")
	mu.Lock()
	for _, want := range []string{
		"Task #501",
		"Check power cable",
		"AC outlet",
		"40%",
		"Back to Tasks",
		"a:tsk:606:my:1:p:1",
		"d:606:my:1",
	} {
		if !strings.Contains(lastEditTxt, want) {
			t.Fatalf("expected %q in task detail edit, got: %s", want, lastEditTxt)
		}
	}
	mu.Unlock()

	// Step D: Clicking "➕ Add Task" renders prompt with Cancel button
	sendCB(4, "a:tsk:606:my:1:add")
	mu.Lock()
	for _, want := range []string{
		"New Task for Ticket #606",
		"Cancel",
		"a:tsk:606:my:1:cancel",
	} {
		if !strings.Contains(lastEditTxt, want) {
			t.Fatalf("expected %q in Add Task prompt, got: %s", want, lastEditTxt)
		}
	}
	mu.Unlock()

	// Step E: Ticket #607 with empty task list renders empty message + Add Task + Back to Ticket
	sendCB(5, "a:tsk:607:grp:2")
	mu.Lock()
	for _, want := range []string{
		"No tasks found for this ticket.",
		"Add Task",
		"a:tsk:607:grp:2:add",
		"d:607:grp:2",
	} {
		if !strings.Contains(lastEditTxt, want) {
			t.Fatalf("expected %q in empty task list edit, got: %s", want, lastEditTxt)
		}
	}
	mu.Unlock()
	_ = lastCallbackAns
}

func TestTasksProvider_AddTaskFlow(t *testing.T) {
	ctx := context.Background()

	var (
		mu              sync.Mutex
		createdPayload  string
		createCallCount int
	)

	// 1. Setup mock SupportCenter Plus server
	sdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("authtoken") != "alice-valid-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/requests/606":
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"request":{
					"id":"606",
					"subject":"Printer offline",
					"account":{"id":"99","name":"Acme Corp"},
					"status":{"id":"1","name":"Открыта"}
				}
			}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/requests/606/tasks":
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"list_info":{"has_more_rows":false,"page":1,"row_count":8},
				"tasks":[
					{"id":"501","title":"Existing task","status":{"id":"1","name":"Открыта"}}
				]
			}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/requests/606/tasks":
			_ = r.ParseForm()
			mu.Lock()
			createdPayload = r.FormValue("input_data")
			createCallCount++
			mu.Unlock()
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"task":{
					"id":"503",
					"title":"Check power cable",
					"status":{"id":"1","name":"Открыта"},
					"owner":{"id":"42","name":"Alice Tech"}
				}
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer sdpSrv.Close()

	// 2. Setup mock Telegram Bot API server
	var (
		tgMu         sync.Mutex
		lastEditTxt  string
		deletedCount int
	)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		bodyStr := string(bodyBytes)

		tgMu.Lock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			lastEditTxt = bodyStr
		case strings.HasSuffix(r.URL.Path, "/deleteMessage"):
			deletedCount++
		}
		tgMu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/getMe") {
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":999,"is_bot":true,"first_name":"SDPBot"}}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/deleteMessage") || strings.HasSuffix(r.URL.Path, "/answerCallbackQuery") {
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":10,"date":1700000000,"chat":{"id":777,"type":"private"},"text":"ok"}}`))
	}))
	defer tgSrv.Close()

	// 3. Initialize store, sdp service, router with TasksProvider
	db, err := store.OpenSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite failed: %v", err)
	}
	defer db.Close()

	cipher, _ := crypto.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	st := store.NewTechnicianStore(db, cipher)
	if err := st.Upsert(ctx, store.TechnicianRecord{
		TelegramUserID:    777,
		SDPTechnicianID:   "42",
		SDPTechnicianName: "Alice Tech",
	}, "alice-valid-token"); err != nil {
		t.Fatalf("Upsert technician failed: %v", err)
	}

	sdpSvc, err := sdp.NewService(sdpSrv.URL, "svc-token", "udf_tg_id", false)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	sdpSvc.SetStatusRegistry(loadTestInstanceConfig(t).StatusRegistry())

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	tasksProvider := NewTasksProvider(sdpSvc, store.NewSupportRepStore(db), 8, logger)
	router := NewRouter(st, sdpSvc, 8, logger, tasksProvider)

	b, err := tgbot.New("123:TESTTOKEN",
		tgbot.WithServerURL(tgSrv.URL),
		tgbot.WithNotAsyncHandlers(),
		tgbot.WithDefaultHandler(router.DefaultHandler),
	)
	if err != nil {
		t.Fatalf("tgbot.New failed: %v", err)
	}
	router.Register(b)

	var mim models.MaybeInaccessibleMessage
	_ = json.Unmarshal([]byte(`{"message_id":10,"date":1700000000,"chat":{"id":777,"type":"private"}}`), &mim)

	sendCB := func(id int64, data string) {
		b.ProcessUpdate(ctx, &models.Update{
			ID: id,
			CallbackQuery: &models.CallbackQuery{
				ID:      "cb-add",
				From:    models.User{ID: 777},
				Message: mim,
				Data:    data,
			},
		})
	}
	sendText := func(id int64, msgID int, txt string, isCmd bool) {
		msg := &models.Message{
			ID:   msgID,
			From: &models.User{ID: 777},
			Chat: models.Chat{ID: 777, Type: models.ChatTypePrivate},
			Text: txt,
		}
		if isCmd {
			msg.Entities = []models.MessageEntity{
				{Type: models.MessageEntityTypeBotCommand, Offset: 0, Length: len(txt)},
			}
		}
		b.ProcessUpdate(ctx, &models.Update{ID: id, Message: msg})
	}

	// Step 1: Start Add Task dialog
	sendCB(1, "a:tsk:606:my:1:add")
	if _, ok := router.dialogs.Get(777); !ok {
		t.Fatal("expected active dialog after clicking Add Task")
	}

	// Step 2: Oversized title keeps dialog active and shows validation error
	sendText(2, 201, strings.Repeat("a", 251), false)
	if _, ok := router.dialogs.Get(777); !ok {
		t.Fatal("expected dialog to remain active after validation error")
	}
	tgMu.Lock()
	if !strings.Contains(lastEditTxt, "between 1 and 250 characters") {
		t.Fatalf("expected validation error message, got: %s", lastEditTxt)
	}
	tgMu.Unlock()

	// Step 3: Valid title creates task with owner + account + Открыта, deletes user msg, lands on Task #503 detail
	sendText(3, 202, "Check power cable", false)
	if _, ok := router.dialogs.Get(777); ok {
		t.Fatal("expected dialog to be cleared after successful task creation")
	}

	mu.Lock()
	if createCallCount != 1 {
		t.Fatalf("expected 1 CreateTask call, got %d", createCallCount)
	}
	var parsed struct {
		Task struct {
			Title   string            `json:"title"`
			Owner   map[string]string `json:"owner"`
			Account map[string]string `json:"account"`
			Status  map[string]string `json:"status"`
		} `json:"task"`
	}
	if err := json.Unmarshal([]byte(createdPayload), &parsed); err != nil {
		t.Fatalf("failed to decode CreateTask input_data %q: %v", createdPayload, err)
	}
	if parsed.Task.Title != "Check power cable" ||
		parsed.Task.Owner["id"] != "42" ||
		len(parsed.Task.Account) != 0 ||
		parsed.Task.Status["name"] != sdpSvc.Statuses().TaskInitialStatus() {
		t.Fatalf("unexpected CreateTask payload: %+v", parsed.Task)
	}
	mu.Unlock()

	tgMu.Lock()
	if deletedCount < 2 {
		t.Fatalf("expected user messages to be deleted, deletedCount=%d", deletedCount)
	}
	for _, want := range []string{
		"Task created!",
		"Task #503",
		"Check power cable",
		"Back to Tasks",
		"a:tsk:606:my:1:p:1",
		"d:606:my:1",
	} {
		if !strings.Contains(lastEditTxt, want) {
			t.Fatalf("expected %q in post-create task detail, got: %s", want, lastEditTxt)
		}
	}
	tgMu.Unlock()

	// Step 4: Cancel via inline Cancel button
	sendCB(4, "a:tsk:606:my:1:add")
	sendCB(5, "a:tsk:606:my:1:cancel")
	if _, ok := router.dialogs.Get(777); ok {
		t.Fatal("expected dialog cleared after clicking Cancel")
	}
	tgMu.Lock()
	if !strings.Contains(lastEditTxt, "Tasks for Ticket #606") {
		t.Fatalf("expected return to task list on cancel, got: %s", lastEditTxt)
	}
	tgMu.Unlock()

	// Step 5: Cancel via /cancel command
	sendCB(6, "a:tsk:606:my:1:add")
	sendText(7, 203, "/cancel", true)
	if _, ok := router.dialogs.Get(777); ok {
		t.Fatal("expected dialog cleared after /cancel")
	}
	tgMu.Lock()
	if !strings.Contains(lastEditTxt, "Tasks for Ticket #606") {
		t.Fatalf("expected return to task list on /cancel, got: %s", lastEditTxt)
	}
	tgMu.Unlock()

	// Step 6: Stale dialog cleared on navigating back to Ticket Detail
	sendCB(8, "a:tsk:606:my:1:add")
	sendCB(9, "d:606:my:1")
	if _, ok := router.dialogs.Get(777); ok {
		t.Fatal("expected stale dialog cleared on navigating to ticket detail")
	}
}

func TestTasksProvider_ChangeTechnicianFlow(t *testing.T) {
	ctx := context.Background()

	var (
		mu             sync.Mutex
		lastUpdateBody string
		currentOwnerID = "42"
		currentOwnerNm = "Alice Tech"
	)

	// 1. Setup mock SupportCenter Plus server
	sdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/technicians":
			if r.Header.Get("authtoken") != "svc-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"list_info":{"has_more_rows":false,"page":1,"row_count":100},
				"technicians":[
					{"id":"42","name":"Alice Tech","login_name":"alice","status":"ACTIVE"},
					{"id":"55","name":"Bob Tech","login_name":"bob","status":"ACTIVE"},
					{"id":"66","name":"Charlie Tech","login_name":"charlie","status":"ACTIVE"},
					{"id":"77","name":"No Login User","login_name":"","status":"ACTIVE"},
					{"id":"88","name":"Inactive Rep","login_name":"inactive","status":"INACTIVE"}
				]
			}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/requests/606/tasks/501":
			if r.Header.Get("authtoken") != "alice-valid-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			mu.Lock()
			ownerJSON := "null"
			if currentOwnerID != "" {
				ownerJSON = `{"id":"` + currentOwnerID + `","name":"` + currentOwnerNm + `"}`
			}
			mu.Unlock()
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"task":{
					"id":"501",
					"title":"Check power cable",
					"status":{"id":"1","name":"В работе"},
					"owner":` + ownerJSON + `
				}
			}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v3/requests/606/tasks/501":
			if r.Header.Get("authtoken") != "alice-valid-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = r.ParseForm()
			raw := r.FormValue("input_data")
			mu.Lock()
			lastUpdateBody = raw
			var parsed struct {
				Task struct {
					Owner *struct {
						ID string `json:"id"`
					} `json:"owner"`
				} `json:"task"`
			}
			_ = json.Unmarshal([]byte(raw), &parsed)
			if parsed.Task.Owner == nil {
				currentOwnerID = ""
				currentOwnerNm = ""
			} else {
				currentOwnerID = parsed.Task.Owner.ID
				if currentOwnerID == "55" {
					currentOwnerNm = "Bob Tech"
				}
			}
			ownerJSON := "null"
			if currentOwnerID != "" {
				ownerJSON = `{"id":"` + currentOwnerID + `","name":"` + currentOwnerNm + `"}`
			}
			mu.Unlock()
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"task":{
					"id":"501",
					"title":"Check power cable",
					"status":{"id":"1","name":"В работе"},
					"owner":` + ownerJSON + `
				}
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer sdpSrv.Close()

	// 2. Setup mock Telegram Bot API server
	var (
		tgMu            sync.Mutex
		lastEditTxt     string
		lastCallbackAns string
	)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		bodyStr := string(bodyBytes)

		tgMu.Lock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			lastEditTxt = bodyStr
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			lastCallbackAns = bodyStr
		}
		tgMu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/getMe") {
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":999,"is_bot":true,"first_name":"SDPBot"}}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/answerCallbackQuery") {
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":10,"date":1700000000,"chat":{"id":777,"type":"private"},"text":"ok"}}`))
	}))
	defer tgSrv.Close()

	// 3. Initialize store, sync support reps via FetchSupportReps, init router with perPage=2
	db, err := store.OpenSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite failed: %v", err)
	}
	defer db.Close()

	cipher, _ := crypto.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	st := store.NewTechnicianStore(db, cipher)
	if err := st.Upsert(ctx, store.TechnicianRecord{
		TelegramUserID:    777,
		SDPTechnicianID:   "42",
		SDPTechnicianName: "Alice Tech",
	}, "alice-valid-token"); err != nil {
		t.Fatalf("Upsert technician failed: %v", err)
	}

	sdpSvc, err := sdp.NewService(sdpSrv.URL, "svc-token", "udf_tg_id", false)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	sdpSvc.SetStatusRegistry(loadTestInstanceConfig(t).StatusRegistry())

	fetchedReps, err := sdpSvc.FetchSupportReps(ctx)
	if err != nil {
		t.Fatalf("FetchSupportReps failed: %v", err)
	}
	if len(fetchedReps) != 3 {
		t.Fatalf("expected 3 active reps with non-empty login_name, got %d: %+v", len(fetchedReps), fetchedReps)
	}
	repRows := make([]store.SupportRep, 0, len(fetchedReps))
	for _, r := range fetchedReps {
		repRows = append(repRows, store.SupportRep{
			SDPTechnicianID: r.SDPTechnicianID,
			Name:            r.Name,
			LoginName:       r.LoginName,
		})
	}
	repStore := store.NewSupportRepStore(db)
	if err := repStore.ReplaceAll(ctx, repRows); err != nil {
		t.Fatalf("ReplaceAll support reps failed: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	tasksProvider := NewTasksProvider(sdpSvc, repStore, 2, logger)
	router := NewRouter(st, sdpSvc, 8, logger, tasksProvider)

	b, err := tgbot.New("123:TESTTOKEN",
		tgbot.WithServerURL(tgSrv.URL),
		tgbot.WithNotAsyncHandlers(),
		tgbot.WithDefaultHandler(router.DefaultHandler),
	)
	if err != nil {
		t.Fatalf("tgbot.New failed: %v", err)
	}
	router.Register(b)

	var mim models.MaybeInaccessibleMessage
	_ = json.Unmarshal([]byte(`{"message_id":10,"date":1700000000,"chat":{"id":777,"type":"private"}}`), &mim)

	sendCB := func(id int64, data string) {
		b.ProcessUpdate(ctx, &models.Update{
			ID: id,
			CallbackQuery: &models.CallbackQuery{
				ID:      "cb-own",
				From:    models.User{ID: 777},
				Message: mim,
				Data:    data,
			},
		})
	}

	// Step 1: Task detail includes "✏️ Edit" button
	sendCB(1, "a:tsk:606:my:1:v:501:1")
	tgMu.Lock()
	if !strings.Contains(lastEditTxt, "Edit") || !strings.Contains(lastEditTxt, "a:tsk:606:my:1:ed:501:1") {
		t.Fatalf("expected Edit button on task detail, got: %s", lastEditTxt)
	}
	tgMu.Unlock()

	// Step 1b: Edit menu lists Technician, Status, Description (1 per row, no Delete), and Back to Task
	sendCB(10, "a:tsk:606:my:1:ed:501:1")
	tgMu.Lock()
	for _, want := range []string{
		"Edit Task #501",
		"Technician",
		"a:tsk:606:my:1:ot:501:1:1",
		"Status",
		"a:tsk:606:my:1:st:501:1",
		"Description",
		"a:tsk:606:my:1:ds:501:1",
		"a:tsk:606:my:1:v:501:1",
	} {
		if !strings.Contains(lastEditTxt, want) {
			t.Fatalf("expected %q in edit menu, got: %s", want, lastEditTxt)
		}
	}
	if strings.Contains(lastEditTxt, "Delete") || strings.Contains(lastEditTxt, "a:tsk:606:my:1:dl:501:1") {
		t.Fatalf("did not expect Delete button in edit menu, got: %s", lastEditTxt)
	}
	tgMu.Unlock()

	// Step 2: Open owner picker page 1 -> shows ✓ Alice Tech, Bob Tech, Unassign, Next » (page 2), Back to Edit
	sendCB(2, "a:tsk:606:my:1:ot:501:1:1")
	tgMu.Lock()
	for _, want := range []string{
		"Change Technician for Task #501",
		"✓ Alice Tech",
		"Bob Tech",
		"Unassign",
		"a:tsk:606:my:1:os:501:1:55",
		"a:tsk:606:my:1:os:501:1:0",
		"a:tsk:606:my:1:ot:501:1:2",
		"a:tsk:606:my:1:ed:501:1",
	} {
		if !strings.Contains(lastEditTxt, want) {
			t.Fatalf("expected %q in owner picker page 1, got: %s", want, lastEditTxt)
		}
	}
	tgMu.Unlock()

	// Step 3: Navigate to page 2 -> shows Charlie Tech and « Prev
	sendCB(3, "a:tsk:606:my:1:ot:501:1:2")
	tgMu.Lock()
	for _, want := range []string{
		"Charlie Tech",
		"a:tsk:606:my:1:os:501:1:66",
		"a:tsk:606:my:1:ot:501:1:1",
	} {
		if !strings.Contains(lastEditTxt, want) {
			t.Fatalf("expected %q in owner picker page 2, got: %s", want, lastEditTxt)
		}
	}
	tgMu.Unlock()

	// Step 4: Select Bob Tech (#55) -> updates owner immediately and returns to refreshed Task Detail
	sendCB(4, "a:tsk:606:my:1:os:501:1:55")
	mu.Lock()
	if !strings.Contains(lastUpdateBody, `"id":"55"`) {
		t.Fatalf("expected PUT payload with owner id 55, got: %s", lastUpdateBody)
	}
	mu.Unlock()
	tgMu.Lock()
	if !strings.Contains(lastCallbackAns, "Technician updated") {
		t.Fatalf("expected Technician updated toast, got: %s", lastCallbackAns)
	}
	if !strings.Contains(lastEditTxt, "Bob Tech") || !strings.Contains(lastEditTxt, "Task #501") {
		t.Fatalf("expected refreshed task detail with Bob Tech, got: %s", lastEditTxt)
	}
	tgMu.Unlock()

	// Step 5: Unassign (0) -> sends owner: null and returns to refreshed Task Detail showing Unassigned
	sendCB(5, "a:tsk:606:my:1:os:501:1:0")
	mu.Lock()
	if !strings.Contains(lastUpdateBody, `"owner":null`) {
		t.Fatalf("expected PUT payload with owner:null, got: %s", lastUpdateBody)
	}
	mu.Unlock()
	tgMu.Lock()
	if !strings.Contains(lastCallbackAns, "Task unassigned") {
		t.Fatalf("expected Task unassigned toast, got: %s", lastCallbackAns)
	}
	if !strings.Contains(lastEditTxt, "Unassigned") {
		t.Fatalf("expected refreshed task detail showing Unassigned, got: %s", lastEditTxt)
	}
	tgMu.Unlock()
}

func TestTasksProvider_EditStatusAndDescriptionFlow(t *testing.T) {
	ctx := context.Background()
	ic := loadTestInstanceConfig(t)
	reg := ic.StatusRegistry()
	ipOpt, ok := reg.ResolveTaskCode("ip")
	if !ok {
		t.Fatal("expected task status code 'ip' in test fixture")
	}

	var (
		mu             sync.Mutex
		lastUpdateBody string
		currentStatus  = ipOpt.Name
		currentDesc    = "Initial description"
	)

	// 1. Setup mock SupportCenter Plus server
	sdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("authtoken") != "alice-valid-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/requests/606/tasks/501":
			mu.Lock()
			st := currentStatus
			desc := currentDesc
			mu.Unlock()
			respBytes, _ := json.Marshal(map[string]any{
				"response_status": map[string]any{"status_code": 2000, "status": "success"},
				"task": map[string]any{
					"id":          "501",
					"title":       "Check power cable",
					"description": desc,
					"status":      map[string]any{"id": "1", "name": st},
					"owner":       map[string]any{"id": "42", "name": "Alice Tech"},
				},
			})
			_, _ = w.Write(respBytes)
		case r.Method == http.MethodPut && r.URL.Path == "/api/v3/requests/606/tasks/501":
			_ = r.ParseForm()
			raw := r.FormValue("input_data")
			mu.Lock()
			lastUpdateBody = raw
			var parsed struct {
				Task struct {
					Status *struct {
						Name string `json:"name"`
					} `json:"status"`
					Description *string `json:"description"`
				} `json:"task"`
			}
			_ = json.Unmarshal([]byte(raw), &parsed)
			if parsed.Task.Status != nil && parsed.Task.Status.Name != "" {
				currentStatus = parsed.Task.Status.Name
			}
			if parsed.Task.Description != nil {
				currentDesc = *parsed.Task.Description
			}
			st := currentStatus
			desc := currentDesc
			mu.Unlock()
			respBytes, _ := json.Marshal(map[string]any{
				"response_status": map[string]any{"status_code": 2000, "status": "success"},
				"task": map[string]any{
					"id":          "501",
					"title":       "Check power cable",
					"description": desc,
					"status":      map[string]any{"id": "3", "name": st},
					"owner":       map[string]any{"id": "42", "name": "Alice Tech"},
				},
			})
			_, _ = w.Write(respBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer sdpSrv.Close()

	// 2. Setup mock Telegram Bot API server
	var (
		tgMu            sync.Mutex
		lastEditTxt     string
		lastCallbackAns string
		deletedCount    int
	)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		bodyStr := string(bodyBytes)

		tgMu.Lock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			lastEditTxt = bodyStr
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			lastCallbackAns = bodyStr
		case strings.HasSuffix(r.URL.Path, "/deleteMessage"):
			deletedCount++
		}
		tgMu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/getMe") {
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":999,"is_bot":true,"first_name":"SDPBot"}}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/deleteMessage") || strings.HasSuffix(r.URL.Path, "/answerCallbackQuery") {
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":10,"date":1700000000,"chat":{"id":777,"type":"private"},"text":"ok"}}`))
	}))
	defer tgSrv.Close()

	// 3. Initialize store, sdp service, router
	db, err := store.OpenSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite failed: %v", err)
	}
	defer db.Close()

	cipher, _ := crypto.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	st := store.NewTechnicianStore(db, cipher)
	if err := st.Upsert(ctx, store.TechnicianRecord{
		TelegramUserID:    777,
		SDPTechnicianID:   "42",
		SDPTechnicianName: "Alice Tech",
	}, "alice-valid-token"); err != nil {
		t.Fatalf("Upsert technician failed: %v", err)
	}

	sdpSvc, err := sdp.NewService(sdpSrv.URL, "svc-token", "udf_tg_id", false)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	sdpSvc.SetStatusRegistry(loadTestInstanceConfig(t).StatusRegistry())

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	tasksProvider := NewTasksProvider(sdpSvc, store.NewSupportRepStore(db), 8, logger)
	router := NewRouter(st, sdpSvc, 8, logger, tasksProvider)

	b, err := tgbot.New("123:TESTTOKEN",
		tgbot.WithServerURL(tgSrv.URL),
		tgbot.WithNotAsyncHandlers(),
		tgbot.WithDefaultHandler(router.DefaultHandler),
	)
	if err != nil {
		t.Fatalf("tgbot.New failed: %v", err)
	}
	router.Register(b)

	var mim models.MaybeInaccessibleMessage
	_ = json.Unmarshal([]byte(`{"message_id":10,"date":1700000000,"chat":{"id":777,"type":"private"}}`), &mim)

	sendCB := func(id int64, data string) {
		b.ProcessUpdate(ctx, &models.Update{
			ID: id,
			CallbackQuery: &models.CallbackQuery{
				ID:      "cb-ed",
				From:    models.User{ID: 777},
				Message: mim,
				Data:    data,
			},
		})
	}
	sendText := func(id int64, msgID int, txt string, isCmd bool) {
		msg := &models.Message{
			ID:   msgID,
			From: &models.User{ID: 777},
			Chat: models.Chat{ID: 777, Type: models.ChatTypePrivate},
			Text: txt,
		}
		if isCmd {
			msg.Entities = []models.MessageEntity{
				{Type: models.MessageEntityTypeBotCommand, Offset: 0, Length: len(txt)},
			}
		}
		b.ProcessUpdate(ctx, &models.Update{ID: id, Message: msg})
	}

	// Step 1: Open Status picker -> shows ✓ on current status ("В работе") and all 6 statuses
	sendCB(1, "a:tsk:606:my:1:st:501:1")
	tgMu.Lock()
	for _, want := range []string{
		"Change Status for Task #501",
		"✓ 🔧 В работе",
		"Открыта",
		"Приостановлена",
		"Выполнена",
		"Закрыта",
		"Отменена",
		"a:tsk:606:my:1:ss:501:1:cm",
		"a:tsk:606:my:1:ed:501:1",
	} {
		if !strings.Contains(lastEditTxt, want) {
			t.Fatalf("expected %q in status picker, got: %s", want, lastEditTxt)
		}
	}
	tgMu.Unlock()

	// Step 2: Select "Выполнена" (cm) -> PUT status and return to refreshed Task Detail
	sendCB(2, "a:tsk:606:my:1:ss:501:1:cm")
	mu.Lock()
	if !strings.Contains(lastUpdateBody, `"name":"Выполнена"`) {
		t.Fatalf("expected PUT payload with Выполнена, got: %s", lastUpdateBody)
	}
	mu.Unlock()
	tgMu.Lock()
	if !strings.Contains(lastCallbackAns, "Status updated") {
		t.Fatalf("expected Status updated toast, got: %s", lastCallbackAns)
	}
	if !strings.Contains(lastEditTxt, "Выполнена") || !strings.Contains(lastEditTxt, "Task #501") {
		t.Fatalf("expected refreshed task detail with Выполнена, got: %s", lastEditTxt)
	}
	tgMu.Unlock()

	// Step 3: Start Edit Description dialog
	sendCB(3, "a:tsk:606:my:1:ds:501:1")
	if _, ok := router.dialogs.Get(777); !ok {
		t.Fatal("expected active edit_desc dialog")
	}
	tgMu.Lock()
	if !strings.Contains(lastEditTxt, "Edit Description for Task #501") || !strings.Contains(lastEditTxt, "a:tsk:606:my:1:dsc:501:1") {
		t.Fatalf("expected edit description prompt, got: %s", lastEditTxt)
	}
	tgMu.Unlock()

	// Step 4: Oversized description (>4000 runes) keeps dialog active and shows validation error
	sendText(4, 301, strings.Repeat("x", 4001), false)
	if _, ok := router.dialogs.Get(777); !ok {
		t.Fatal("expected dialog to stay active after oversized description")
	}
	tgMu.Lock()
	if !strings.Contains(lastEditTxt, "between 1 and 4000 characters") {
		t.Fatalf("expected validation hint, got: %s", lastEditTxt)
	}
	tgMu.Unlock()

	// Step 5: Valid description deletes user message, updates SDP, clears dialog, and lands on Task Detail
	sendText(5, 302, "Replaced power cord and verified voltage.", false)
	if _, ok := router.dialogs.Get(777); ok {
		t.Fatal("expected dialog cleared after description update")
	}
	mu.Lock()
	if !strings.Contains(lastUpdateBody, `"description":"Replaced power cord and verified voltage."`) {
		t.Fatalf("expected PUT description payload, got: %s", lastUpdateBody)
	}
	mu.Unlock()
	tgMu.Lock()
	if deletedCount < 2 {
		t.Fatalf("expected user messages deleted, deletedCount=%d", deletedCount)
	}
	for _, want := range []string{
		"Description updated!",
		"Task #501",
		"Replaced power cord and verified voltage.",
		"a:tsk:606:my:1:ed:501:1",
	} {
		if !strings.Contains(lastEditTxt, want) {
			t.Fatalf("expected %q in updated task detail, got: %s", want, lastEditTxt)
		}
	}
	tgMu.Unlock()

	// Step 6: Cancel description via inline Cancel button -> returns to Edit Menu
	sendCB(6, "a:tsk:606:my:1:ds:501:1")
	sendCB(7, "a:tsk:606:my:1:dsc:501:1")
	if _, ok := router.dialogs.Get(777); ok {
		t.Fatal("expected dialog cleared on inline Cancel")
	}
	tgMu.Lock()
	if !strings.Contains(lastEditTxt, "Edit Task #501") {
		t.Fatalf("expected return to Edit Task menu on Cancel, got: %s", lastEditTxt)
	}
	tgMu.Unlock()

	// Step 7: Cancel description via /cancel -> returns to Edit Menu
	sendCB(8, "a:tsk:606:my:1:ds:501:1")
	sendText(9, 303, "/cancel", true)
	if _, ok := router.dialogs.Get(777); ok {
		t.Fatal("expected dialog cleared on /cancel")
	}
	tgMu.Lock()
	if !strings.Contains(lastEditTxt, "Edit Task #501") {
		t.Fatalf("expected return to Edit Task menu on /cancel, got: %s", lastEditTxt)
	}
	tgMu.Unlock()
}

func TestTasksProvider_MarkDoneAndDeleteFlow(t *testing.T) {
	ctx := context.Background()
	ic := loadTestInstanceConfig(t)
	reg := ic.StatusRegistry()
	ipOpt, ok := reg.ResolveTaskCode("ip")
	if !ok {
		t.Fatal("expected task status code 'ip' in test fixture")
	}

	var (
		mu             sync.Mutex
		status501      = ipOpt.Name
		desc501        = "<p>&nbsp;</p>" // Empty HTML should be treated as missing description
		status502      = reg.TaskInitialStatus()
		desc502        = "Already documented steps"
		lastUpdateBody string
		deleteCalled   bool
	)

	// 1. Setup mock SupportCenter Plus server
	sdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("authtoken") != "alice-valid-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/requests/606/tasks":
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"list_info":{"has_more_rows":false,"page":1,"row_count":8},
				"tasks":[]
			}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/requests/606/tasks/501":
			mu.Lock()
			st, desc := status501, desc501
			mu.Unlock()
			respBytes, _ := json.Marshal(map[string]any{
				"response_status": map[string]any{"status_code": 2000, "status": "success"},
				"task": map[string]any{
					"id":          "501",
					"title":       "Check power cable",
					"description": desc,
					"status":      map[string]any{"id": "1", "name": st},
					"owner":       map[string]any{"id": "42", "name": "Alice Tech"},
				},
			})
			_, _ = w.Write(respBytes)
		case r.Method == http.MethodPut && r.URL.Path == "/api/v3/requests/606/tasks/501":
			_ = r.ParseForm()
			raw := r.FormValue("input_data")
			mu.Lock()
			lastUpdateBody = raw
			var parsed struct {
				Task struct {
					Status *struct {
						Name string `json:"name"`
					} `json:"status"`
					Description *string `json:"description"`
				} `json:"task"`
			}
			_ = json.Unmarshal([]byte(raw), &parsed)
			if parsed.Task.Status != nil && parsed.Task.Status.Name != "" {
				status501 = parsed.Task.Status.Name
			}
			if parsed.Task.Description != nil {
				desc501 = *parsed.Task.Description
			}
			st, desc := status501, desc501
			mu.Unlock()
			respBytes, _ := json.Marshal(map[string]any{
				"response_status": map[string]any{"status_code": 2000, "status": "success"},
				"task": map[string]any{
					"id":          "501",
					"title":       "Check power cable",
					"description": desc,
					"status":      map[string]any{"id": "3", "name": st},
					"owner":       map[string]any{"id": "42", "name": "Alice Tech"},
				},
			})
			_, _ = w.Write(respBytes)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/requests/606/tasks/502":
			mu.Lock()
			st, desc := status502, desc502
			mu.Unlock()
			respBytes, _ := json.Marshal(map[string]any{
				"response_status": map[string]any{"status_code": 2000, "status": "success"},
				"task": map[string]any{
					"id":          "502",
					"title":       "Replace toner",
					"description": desc,
					"status":      map[string]any{"id": "1", "name": st},
					"owner":       map[string]any{"id": "42", "name": "Alice Tech"},
				},
			})
			_, _ = w.Write(respBytes)
		case r.Method == http.MethodPut && r.URL.Path == "/api/v3/requests/606/tasks/502":
			_ = r.ParseForm()
			raw := r.FormValue("input_data")
			mu.Lock()
			lastUpdateBody = raw
			status502 = reg.TaskCompletedStatus()
			st, desc := status502, desc502
			mu.Unlock()
			respBytes, _ := json.Marshal(map[string]any{
				"response_status": map[string]any{"status_code": 2000, "status": "success"},
				"task": map[string]any{
					"id":          "502",
					"title":       "Replace toner",
					"description": desc,
					"status":      map[string]any{"id": "3", "name": st},
					"owner":       map[string]any{"id": "42", "name": "Alice Tech"},
				},
			})
			_, _ = w.Write(respBytes)
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v3/requests/606/tasks/501":
			mu.Lock()
			deleteCalled = true
			mu.Unlock()
			_, _ = w.Write([]byte(`{"response_status":{"status_code":2000,"status":"success"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer sdpSrv.Close()

	// 2. Setup mock Telegram Bot API server
	var (
		tgMu            sync.Mutex
		lastEditTxt     string
		lastCallbackAns string
		deletedCount    int
	)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		bodyStr := string(bodyBytes)

		tgMu.Lock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			lastEditTxt = bodyStr
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			lastCallbackAns = bodyStr
		case strings.HasSuffix(r.URL.Path, "/deleteMessage"):
			deletedCount++
		}
		tgMu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/getMe") {
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":999,"is_bot":true,"first_name":"SDPBot"}}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/deleteMessage") || strings.HasSuffix(r.URL.Path, "/answerCallbackQuery") {
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":10,"date":1700000000,"chat":{"id":777,"type":"private"},"text":"ok"}}`))
	}))
	defer tgSrv.Close()

	// 3. Initialize store, sdp service, router
	db, err := store.OpenSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite failed: %v", err)
	}
	defer db.Close()

	cipher, _ := crypto.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	st := store.NewTechnicianStore(db, cipher)
	if err := st.Upsert(ctx, store.TechnicianRecord{
		TelegramUserID:    777,
		SDPTechnicianID:   "42",
		SDPTechnicianName: "Alice Tech",
	}, "alice-valid-token"); err != nil {
		t.Fatalf("Upsert technician failed: %v", err)
	}

	sdpSvc, err := sdp.NewService(sdpSrv.URL, "svc-token", "udf_tg_id", false)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	sdpSvc.SetStatusRegistry(loadTestInstanceConfig(t).StatusRegistry())

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	tasksProvider := NewTasksProvider(sdpSvc, store.NewSupportRepStore(db), 8, logger)
	router := NewRouter(st, sdpSvc, 8, logger, tasksProvider)

	b, err := tgbot.New("123:TESTTOKEN",
		tgbot.WithServerURL(tgSrv.URL),
		tgbot.WithNotAsyncHandlers(),
		tgbot.WithDefaultHandler(router.DefaultHandler),
	)
	if err != nil {
		t.Fatalf("tgbot.New failed: %v", err)
	}
	router.Register(b)

	var mim models.MaybeInaccessibleMessage
	_ = json.Unmarshal([]byte(`{"message_id":10,"date":1700000000,"chat":{"id":777,"type":"private"}}`), &mim)

	sendCB := func(id int64, data string) {
		b.ProcessUpdate(ctx, &models.Update{
			ID: id,
			CallbackQuery: &models.CallbackQuery{
				ID:      "cb-md",
				From:    models.User{ID: 777},
				Message: mim,
				Data:    data,
			},
		})
	}
	sendText := func(id int64, msgID int, txt string, isCmd bool) {
		msg := &models.Message{
			ID:   msgID,
			From: &models.User{ID: 777},
			Chat: models.Chat{ID: 777, Type: models.ChatTypePrivate},
			Text: txt,
		}
		if isCmd {
			msg.Entities = []models.MessageEntity{
				{Type: models.MessageEntityTypeBotCommand, Offset: 0, Length: len(txt)},
			}
		}
		b.ProcessUpdate(ctx, &models.Update{ID: id, Message: msg})
	}

	// Step 1: In-progress task #501 detail renders "✅ Mark as Done", "✏️ Edit", and "🗑 Delete" on separate rows
	sendCB(1, "a:tsk:606:my:1:v:501:1")
	tgMu.Lock()
	for _, want := range []string{
		"Mark as Done",
		"a:tsk:606:my:1:dn:501:1",
		"a:tsk:606:my:1:ed:501:1",
		"Delete",
		"a:tsk:606:my:1:dl:501:1",
	} {
		if !strings.Contains(lastEditTxt, want) {
			t.Fatalf("expected %q on in-progress task detail, got: %s", want, lastEditTxt)
		}
	}
	tgMu.Unlock()

	// Step 2: Clicking "✅ Mark as Done" on #501 (empty HTML description) prompts for description instead of PUT
	sendCB(2, "a:tsk:606:my:1:dn:501:1")
	if _, ok := router.dialogs.Get(777); !ok {
		t.Fatal("expected active done_desc dialog for task without description")
	}
	mu.Lock()
	if lastUpdateBody != "" {
		t.Fatalf("expected no PUT yet before description provided, got: %s", lastUpdateBody)
	}
	mu.Unlock()
	tgMu.Lock()
	if !strings.Contains(lastEditTxt, "Complete Task #501") || !strings.Contains(lastEditTxt, "a:tsk:606:my:1:dnc:501:1") {
		t.Fatalf("expected description prompt with Cancel button, got: %s", lastEditTxt)
	}
	tgMu.Unlock()

	// Step 2b: Cancel via inline button (dnc:501:1) returns to Task Detail
	sendCB(3, "a:tsk:606:my:1:dnc:501:1")
	if _, ok := router.dialogs.Get(777); ok {
		t.Fatal("expected dialog cleared on dnc cancel")
	}
	tgMu.Lock()
	if !strings.Contains(lastEditTxt, "Task #501") || !strings.Contains(lastEditTxt, "Mark as Done") {
		t.Fatalf("expected return to Task #501 detail on cancel, got: %s", lastEditTxt)
	}
	tgMu.Unlock()

	// Step 2c: Cancel via /cancel returns to Task Detail
	sendCB(4, "a:tsk:606:my:1:dn:501:1")
	sendText(5, 401, "/cancel", true)
	if _, ok := router.dialogs.Get(777); ok {
		t.Fatal("expected dialog cleared on /cancel")
	}
	tgMu.Lock()
	if !strings.Contains(lastEditTxt, "Task #501") {
		t.Fatalf("expected return to Task #501 detail on /cancel, got: %s", lastEditTxt)
	}
	tgMu.Unlock()

	// Step 2d: Providing description atomically sets description + Выполнена, deletes user msg, hides Mark as Done
	sendCB(6, "a:tsk:606:my:1:dn:501:1")
	sendText(7, 402, "Power cable re-seated and tested.", false)
	if _, ok := router.dialogs.Get(777); ok {
		t.Fatal("expected dialog cleared after completing task")
	}
	mu.Lock()
	if !strings.Contains(lastUpdateBody, `"name":"Выполнена"`) || !strings.Contains(lastUpdateBody, `"description":"Power cable re-seated and tested."`) {
		t.Fatalf("expected atomic PUT with description and Выполнена, got: %s", lastUpdateBody)
	}
	mu.Unlock()
	tgMu.Lock()
	if deletedCount < 2 {
		t.Fatalf("expected user messages deleted, deletedCount=%d", deletedCount)
	}
	if !strings.Contains(lastEditTxt, "Task marked as done!") || strings.Contains(lastEditTxt, "Mark as Done") {
		t.Fatalf("expected completed Task #501 detail with Mark as Done hidden, got: %s", lastEditTxt)
	}
	tgMu.Unlock()

	// Step 3: Task #502 WITH existing description completes in 1 click without dialog
	sendCB(8, "a:tsk:606:my:1:dn:502:1")
	if _, ok := router.dialogs.Get(777); ok {
		t.Fatal("expected no dialog when task already has a description")
	}
	tgMu.Lock()
	if !strings.Contains(lastCallbackAns, "Marked as done.") {
		t.Fatalf("expected Marked as done toast, got: %s", lastCallbackAns)
	}
	if strings.Contains(lastEditTxt, "Mark as Done") || !strings.Contains(lastEditTxt, "Task #502") {
		t.Fatalf("expected completed Task #502 detail with Mark as Done hidden, got: %s", lastEditTxt)
	}
	tgMu.Unlock()

	// Step 4: Edit menu omits "🗑 Delete" button (Delete lives on Task Detail)
	sendCB(9, "a:tsk:606:my:1:ed:501:1")
	tgMu.Lock()
	if strings.Contains(lastEditTxt, "Delete") || strings.Contains(lastEditTxt, "a:tsk:606:my:1:dl:501:1") {
		t.Fatalf("did not expect Delete button in edit menu, got: %s", lastEditTxt)
	}
	tgMu.Unlock()

	// Step 5: Clicking "🗑 Delete" from Task Detail shows confirmation prompt with Yes, Delete and Cancel -> Task Detail
	sendCB(10, "a:tsk:606:my:1:dl:501:1")
	tgMu.Lock()
	for _, want := range []string{
		"Delete Task #501?",
		"Yes, Delete",
		"a:tsk:606:my:1:dlc:501:1",
		"a:tsk:606:my:1:v:501:1",
	} {
		if !strings.Contains(lastEditTxt, want) {
			t.Fatalf("expected %q in delete confirmation, got: %s", want, lastEditTxt)
		}
	}
	tgMu.Unlock()

	// Step 6: Clicking "🗑 Yes, Delete" deletes task via SDP, shows toast, and returns to Tasks List
	sendCB(11, "a:tsk:606:my:1:dlc:501:1")
	mu.Lock()
	if !deleteCalled {
		t.Fatal("expected DELETE /api/v3/requests/606/tasks/501 to be called")
	}
	mu.Unlock()
	tgMu.Lock()
	if !strings.Contains(lastCallbackAns, "Task deleted.") {
		t.Fatalf("expected Task deleted toast, got: %s", lastCallbackAns)
	}
	if !strings.Contains(lastEditTxt, "Tasks for Ticket #606") {
		t.Fatalf("expected return to Tasks List after delete, got: %s", lastEditTxt)
	}
	tgMu.Unlock()
}

func TestRouter_TemplateSpecificDetailFields(t *testing.T) {
	ctx := context.Background()

	// Custom English/international instance config proving zero hardcoded statuses or templates
	customCfg, err := config.ParseInstanceConfig([]byte(`{
		"statuses": {
			"tickets": [
				{"name": "Triaged", "emoji": "🟣"},
				{"name": "Archived", "emoji": "⬛", "terminal": true}
			],
			"tasks": {
				"initial": "Todo",
				"completed": "Shipped",
				"options": [
					{"code": "td", "name": "Todo", "emoji": "🟣"},
					{"code": "sh", "name": "Shipped", "emoji": "🚀", "terminal": true}
				]
			}
		},
		"templates": {
			"301": {
				"fields": [
					{"field": "udf_sline_2102", "label": "Special Field"}
				]
			}
		}
	}`))
	if err != nil {
		t.Fatalf("ParseInstanceConfig: %v", err)
	}

	sdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/requests":
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"list_info":{"has_more_rows":false,"page":1,"row_count":8},
				"requests":[{"id":"3010","subject":"Matching template ticket","status":{"id":"1","name":"Triaged"}}]
			}`))
		case "/api/v3/requests/3010":
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"request":{
					"id":"3010",
					"subject":"Matching template ticket",
					"status":{"id":"1","name":"Triaged"},
					"template":{"id":"301","name":"Custom Template"},
					"udf_fields":{"udf_sline_2102":"SPECIAL-VALUE-301"}
				}
			}`))
		case "/api/v3/requests/9990":
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"request":{
					"id":"9990",
					"subject":"Other template ticket",
					"status":{"id":"1","name":"Triaged"},
					"template":{"id":"999","name":"Default Template"},
					"udf_fields":{"udf_sline_2102":"SHOULD-NOT-SHOW"}
				}
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer sdpSrv.Close()

	var tgMu sync.Mutex
	var lastEditTxt string
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/editMessageText") {
			tgMu.Lock()
			lastEditTxt = string(body)
			tgMu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":100,"chat":{"id":1000,"type":"private"}}}`))
	}))
	defer tgSrv.Close()

	db, err := store.OpenSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer func() { _ = db.Close() }()

	cipher, err := crypto.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	st := store.NewTechnicianStore(db, cipher)
	if err := st.Upsert(ctx, store.TechnicianRecord{
		TelegramUserID:    1000,
		SDPTechnicianID:   "42",
		SDPTechnicianName: "Alice Tech",
	}, "alice-valid-token"); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	sdpSvc, err := sdp.NewService(sdpSrv.URL, "svc-token", "udf_sline_tg", false)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	sdpSvc.SetStatusRegistry(customCfg.StatusRegistry())

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := NewRouter(st, sdpSvc, 8, logger)
	router.SetTemplateFields(customCfg.TemplateFields())

	b, err := tgbot.New("123:TEST", tgbot.WithServerURL(tgSrv.URL), tgbot.WithSkipGetMe(), tgbot.WithNotAsyncHandlers())
	if err != nil {
		t.Fatalf("tgbot.New: %v", err)
	}
	router.Register(b)

	sendCB := func(updateID int64, data string) string {
		b.ProcessUpdate(ctx, &models.Update{
			ID: updateID,
			CallbackQuery: &models.CallbackQuery{
				ID:   "cb-1",
				From: models.User{ID: 1000},
				Data: data,
				Message: models.MaybeInaccessibleMessage{
					Message: &models.Message{
						ID:   100,
						Chat: models.Chat{ID: 1000, Type: models.ChatTypePrivate},
					},
				},
			},
		})
		tgMu.Lock()
		defer tgMu.Unlock()
		return lastEditTxt
	}

	// Custom ticket status "Triaged" renders custom emoji "🟣" in ticket list
	gotList := sendCB(1, EncodeListCallback(sdp.FilterMyOpen, 1))
	if !strings.Contains(gotList, "#3010 🟣 Matching template ticket") {
		t.Fatalf("expected custom status emoji 🟣 in list button, got: %s", gotList)
	}

	got301 := sendCB(2, EncodeDetailCallback("3010", sdp.FilterMyOpen, 1))
	if !strings.Contains(got301, "Special Field") || !strings.Contains(got301, "SPECIAL-VALUE-301") {
		t.Fatalf("expected template 301 field in detail view, got: %s", got301)
	}

	got999 := sendCB(3, EncodeDetailCallback("9990", sdp.FilterMyOpen, 1))
	if strings.Contains(got999, "Special Field") || strings.Contains(got999, "SHOULD-NOT-SHOW") {
		t.Fatalf("did not expect template 301 field for template 999, got: %s", got999)
	}
}

type mockCreateTicketProvider struct{}

func (m *mockCreateTicketProvider) ID() string { return ListRouteCreateTicket }

func (m *mockCreateTicketProvider) ListButtons(bc ListButtonContext) map[string]models.InlineKeyboardButton {
	return map[string]models.InlineKeyboardButton{
		config.ActionAddTicket: {
			Text:         "➕ Add Ticket",
			CallbackData: EncodeListActionCallback(m.ID(), bc.Filter, bc.Page, ""),
		},
	}
}

func (m *mockCreateTicketProvider) Handle(ctx context.Context, lac *ListActionContext) {
	_, _ = lac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: lac.Callback.ID,
		Text:            "Create Ticket wizard opened",
	})
}

func TestRouter_AutoSyncedStatusesAndRefreshNotModified(t *testing.T) {
	ctx := context.Background()

	sdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/statuses":
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"statuses":[
					{"id":"2","name":"Открыта","internal_name":"Open","in_progress":true,"prominent":true},
					{"id":"6","name":"В работе","internal_name":"In Progress","in_progress":true,"prominent":true},
					{"id":"4","name":"Выполнена","internal_name":"Resolved","in_progress":false,"prominent":true}
				],
				"list_info":{"has_more_rows":false,"start_index":1,"row_count":100}
			}`))
		case "/api/v3/requests":
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"list_info":{"has_more_rows":false,"page":1,"row_count":8},
				"requests":[{"id":"606","subject":"Auto-synced status ticket","status":{"id":"6","name":"В работе"}}]
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer sdpSrv.Close()

	var (
		tgMu             sync.Mutex
		sendMessageCalls int
		editNotModified  bool
	)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		tgMu.Lock()
		isNotMod := editNotModified
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			sendMessageCalls++
		}
		tgMu.Unlock()

		if strings.HasSuffix(r.URL.Path, "/editMessageText") && isNotMod {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: message is not modified"}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/answerCallbackQuery") {
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":100,"chat":{"id":1000,"type":"private"}}}`))
	}))
	defer tgSrv.Close()

	db, err := store.OpenSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer func() { _ = db.Close() }()

	cipher, _ := crypto.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	st := store.NewTechnicianStore(db, cipher)
	_ = st.Upsert(ctx, store.TechnicianRecord{
		TelegramUserID:    1000,
		SDPTechnicianID:   "42",
		SDPTechnicianName: "Alice Tech",
	}, "alice-token")

	sdpSvc, err := sdp.NewService(sdpSrv.URL, "svc-token", "udf_tg", false)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// Sync statuses from /api/v3/statuses -> SQLite -> empty {} InstanceConfig
	fetched, err := sdpSvc.FetchStatuses(ctx)
	if err != nil {
		t.Fatalf("FetchStatuses: %v", err)
	}
	statusStore := store.NewStatusStore(db)
	rows := make([]store.RequestStatus, 0, len(fetched))
	for _, s := range fetched {
		rows = append(rows, store.RequestStatus{
			SDPStatusID:  s.ID,
			Name:         s.Name,
			InternalName: s.InternalName,
			InProgress:   s.InProgress,
			Prominent:    s.Prominent,
		})
	}
	if err := statusStore.ReplaceAll(ctx, rows); err != nil {
		t.Fatalf("StatusStore.ReplaceAll: %v", err)
	}
	persisted, err := statusStore.ListAll(ctx)
	if err != nil || len(persisted) != 3 {
		t.Fatalf("StatusStore.ListAll: got %+v, err=%v", persisted, err)
	}

	emptyCfg, err := config.ParseInstanceConfig([]byte(`{}`))
	if err != nil {
		t.Fatalf("ParseInstanceConfig({}): %v", err)
	}
	sdpSvc.SetStatusRegistry(emptyCfg.BuildStatusRegistry(fetched))

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := NewRouter(st, sdpSvc, 8, logger)
	router.SetUIConfig(emptyCfg.UIConfig())

	b, err := tgbot.New("123:TEST", tgbot.WithServerURL(tgSrv.URL), tgbot.WithSkipGetMe(), tgbot.WithNotAsyncHandlers())
	if err != nil {
		t.Fatalf("tgbot.New: %v", err)
	}
	router.Register(b)

	// Simulate Refresh returning "message is not modified": EditOrSendMessage must NOT fall back to sendMessage
	tgMu.Lock()
	editNotModified = true
	tgMu.Unlock()

	b.ProcessUpdate(ctx, &models.Update{
		ID: 1,
		CallbackQuery: &models.CallbackQuery{
			ID:   "cb-refresh",
			From: models.User{ID: 1000},
			Data: EncodeListCallback(sdp.FilterMyOpen, 1),
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{
					ID:   100,
					Chat: models.Chat{ID: 1000, Type: models.ChatTypePrivate},
				},
			},
		},
	})

	tgMu.Lock()
	if sendMessageCalls != 0 {
		t.Fatalf("expected 0 duplicate sendMessage calls on 'message is not modified', got %d", sendMessageCalls)
	}
	tgMu.Unlock()
}

func TestRouter_DeclarativeLayoutsFeaturesAndFlows(t *testing.T) {
	ctx := context.Background()

	customCfg, err := config.ParseInstanceConfig([]byte(`{
		"statuses": {
			"tickets": [
				{"id": "2", "name": "Open", "internal_name": "Open", "emoji": "🟢"},
				{"id": "6", "name": "Working", "internal_name": "In Progress", "emoji": "🔧"},
				{"id": "4", "name": "Done", "internal_name": "Resolved", "emoji": "✅", "terminal": true}
			]
		},
		"core": {
			"ticket_list": {
				"filters": ["grp", "my"],
				"default_filter": "grp",
				"layout": [
					["add_ticket"]
				]
			}
		},
		"modules": {
			"tasks": {
				"capabilities": {
					"delete": false
				},
				"flows": {
					"mark_done_require_description": false,
					"after_create": "task_list"
				},
				"layouts": {
					"task_detail": [
						["mark_done", "status"]
					]
				}
			}
		},
		"labels": {
			"add_ticket": "➕ New Request",
			"task_detail.mark_done": "✅ Quick Complete",
			"filter.grp": "Team Queue"
		}
	}`))
	if err != nil {
		t.Fatalf("ParseInstanceConfig: %v", err)
	}

	var (
		mu       sync.Mutex
		taskStat = "Working"
	)
	sdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/requests":
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"list_info":{"has_more_rows":true,"page":1,"row_count":8},
				"requests":[{"id":"700","subject":"Group ticket","status":{"id":"6","name":"Working"}}]
			}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/requests/700/tasks":
			mu.Lock()
			st := taskStat
			mu.Unlock()
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"list_info":{"has_more_rows":false,"page":1,"row_count":8},
				"tasks":[{"id":"801","title":"Empty desc task","status":{"id":"6","name":"` + st + `"}}]
			}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/requests/700/tasks":
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"task":{"id":"802","title":"Created task","status":{"id":"2","name":"Open"}}
			}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/requests/700/tasks/801":
			mu.Lock()
			st := taskStat
			mu.Unlock()
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"task":{"id":"801","title":"Empty desc task","status":{"id":"6","name":"` + st + `"}}
			}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v3/requests/700/tasks/801":
			mu.Lock()
			taskStat = "Done"
			mu.Unlock()
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"task":{"id":"801","title":"Empty desc task","status":{"id":"4","name":"Done"}}
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer sdpSrv.Close()

	var (
		tgMu        sync.Mutex
		lastEditTxt string
		lastSentTxt string
		lastAnsTxt  string
	)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		tgMu.Lock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			lastEditTxt = string(body)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			lastSentTxt = string(body)
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			lastAnsTxt = string(body)
		}
		tgMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/answerCallbackQuery") || strings.HasSuffix(r.URL.Path, "/deleteMessage") {
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":100,"chat":{"id":1000,"type":"private"}}}`))
	}))
	defer tgSrv.Close()

	db, err := store.OpenSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer func() { _ = db.Close() }()

	_ = store.NewGroupStore(db).ReplaceAll(ctx, []store.TechnicianGroup{
		{SDPTechnicianID: "42", SupportGroupID: "10", SupportGroupName: "Ops"},
	})
	cipher, _ := crypto.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	st := store.NewTechnicianStore(db, cipher)
	_ = st.Upsert(ctx, store.TechnicianRecord{
		TelegramUserID:    1000,
		SDPTechnicianID:   "42",
		SDPTechnicianName: "Alice Tech",
	}, "alice-token")

	sdpSvc, _ := sdp.NewService(sdpSrv.URL, "svc-token", "udf_tg", false)
	sdpSvc.SetStatusRegistry(customCfg.StatusRegistry())

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	tasksProv := NewTasksProvider(sdpSvc, store.NewSupportRepStore(db), 8, logger)
	tasksProv.SetUIConfig(customCfg.UIConfig())

	router := NewRouter(st, sdpSvc, 8, logger, tasksProv)
	router.SetUIConfig(customCfg.UIConfig())
	router.RegisterListActionProviders(&mockCreateTicketProvider{})

	b, _ := tgbot.New("123:TEST", tgbot.WithServerURL(tgSrv.URL), tgbot.WithSkipGetMe(), tgbot.WithNotAsyncHandlers(), tgbot.WithDefaultHandler(router.DefaultHandler))
	router.Register(b)

	// 1. /start opens configured default_filter "grp" ("Team Queue") with 4-zone order:
	// Ticket (#700) -> Paginator (Page 1) -> Zone 3 (➕ New Request) -> Zone 4 (Filter | Refresh)
	b.ProcessUpdate(ctx, &models.Update{
		ID: 1,
		Message: &models.Message{
			ID:       10,
			From:     &models.User{ID: 1000},
			Chat:     models.Chat{ID: 1000, Type: models.ChatTypePrivate},
			Text:     "/start",
			Entities: []models.MessageEntity{{Type: models.MessageEntityTypeBotCommand, Offset: 0, Length: 6}},
		},
	})
	tgMu.Lock()
	_, markupPart, hasMarkup := strings.Cut(lastSentTxt, `name="reply_markup"`)
	if !hasMarkup {
		t.Fatalf("expected reply_markup in ticket list payload, got: %s", lastSentTxt)
	}
	iItem := strings.Index(markupPart, "#700")
	iPag := strings.Index(markupPart, "Page 1")
	iAdd := strings.Index(markupPart, "➕ New Request")
	iFlt := strings.Index(markupPart, "Team Queue")
	iRef := strings.Index(markupPart, "Refresh •")
	if iItem < 0 || iPag <= iItem || iAdd <= iPag || iFlt <= iAdd || iRef <= iFlt {
		t.Fatalf("expected 4-zone order (Items -> Paginator -> Add -> Footer), got: %s", lastSentTxt)
	}
	tgMu.Unlock()

	sendCB := func(id int64, data string) string {
		b.ProcessUpdate(ctx, &models.Update{
			ID: id,
			CallbackQuery: &models.CallbackQuery{
				ID:   "cb",
				From: models.User{ID: 1000},
				Data: data,
				Message: models.MaybeInaccessibleMessage{
					Message: &models.Message{ID: 100, Chat: models.Chat{ID: 1000, Type: models.ChatTypePrivate}},
				},
			},
		})
		tgMu.Lock()
		defer tgMu.Unlock()
		return lastEditTxt
	}

	// 2. Flattened task_detail shows "✅ Quick Complete" and "Status" directly (no "Edit"),
	// and Status Picker's Back button returns directly to Task Detail ("v:801:1") instead of Edit Menu ("ed:801:1")
	detTxt := sendCB(2, EncodeActionSubCallback("tsk", "700", sdp.FilterMyGroups, 1, "v:801:1"))
	if !strings.Contains(detTxt, "✅ Quick Complete") || !strings.Contains(detTxt, `"text":"Status"`) || strings.Contains(detTxt, `"text":"Edit"`) {
		t.Fatalf("expected flattened task_detail layout with custom label, got: %s", detTxt)
	}
	pickerTxt := sendCB(3, EncodeActionSubCallback("tsk", "700", sdp.FilterMyGroups, 1, "st:801:1"))
	if !strings.Contains(pickerTxt, "Back to Task") || !strings.Contains(pickerTxt, "v:801:1") {
		t.Fatalf("expected Status Picker Back button to route directly to Task Detail, got: %s", pickerTxt)
	}

	// 3. Handler-level feature gating: stale delete callback ("dl:801:1") is blocked when features.tasks.delete=false
	_ = sendCB(4, EncodeActionSubCallback("tsk", "700", sdp.FilterMyGroups, 1, "dl:801:1"))
	tgMu.Lock()
	if !strings.Contains(lastAnsTxt, "disabled") {
		t.Fatalf("expected disabled alert for blocked delete action, got: %s", lastAnsTxt)
	}
	tgMu.Unlock()

	// 4. Flow mark_done_require_description=false completes task #801 immediately despite empty description
	doneTxt := sendCB(5, EncodeActionSubCallback("tsk", "700", sdp.FilterMyGroups, 1, "dn:801:1"))
	if !strings.Contains(doneTxt, "✅ Done") || strings.Contains(doneTxt, "Quick Complete") {
		t.Fatalf("expected immediate completion without description prompt, got: %s", doneTxt)
	}

	// 5. Flow after_create="task_list" returns to Tasks for Ticket #700 list after creating a task
	_ = sendCB(6, EncodeActionSubCallback("tsk", "700", sdp.FilterMyGroups, 1, "add"))
	b.ProcessUpdate(ctx, &models.Update{
		ID: 7,
		Message: &models.Message{
			ID:   11,
			From: &models.User{ID: 1000},
			Chat: models.Chat{ID: 1000, Type: models.ChatTypePrivate},
			Text: "Created task",
		},
	})
	tgMu.Lock()
	if !strings.Contains(lastEditTxt, "Tasks for Ticket #700") {
		t.Fatalf("expected after_create=task_list to render task list, got: %s", lastEditTxt)
	}
	tgMu.Unlock()
}

func TestEditOrSendMessage_NilKeyboardOmitsReplyMarkup(t *testing.T) {
	ctx := context.Background()

	var (
		mu       sync.Mutex
		requests []string
	)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, string(bodyBytes))
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":10,"date":1700000000,"chat":{"id":777,"type":"private"},"text":"ok"}}`))
	}))
	defer tgSrv.Close()

	b, err := tgbot.New("123:TEST", tgbot.WithServerURL(tgSrv.URL), tgbot.WithSkipGetMe(), tgbot.WithNotAsyncHandlers())
	if err != nil {
		t.Fatalf("tgbot.New failed: %v", err)
	}

	EditOrSendMessage(ctx, b, 777, 0, "auth error message", nil)
	EditOrSendMessage(ctx, b, 777, 10, "auth error edited", nil)

	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("expected 2 Telegram requests (sendMessage + editMessageText), got %d", len(requests))
	}
	for i, body := range requests {
		if strings.Contains(body, `name="reply_markup"`) {
			t.Fatalf("request %d unexpectedly sent reply_markup for nil keyboard: %s", i, body)
		}
	}
}

func TestTicketList_OmitsPaginatorOnSingleOrEmptyPage(t *testing.T) {
	ctx := context.Background()
	db, err := store.OpenSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite failed: %v", err)
	}
	defer func() { _ = db.Close() }()

	cipher, err := crypto.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewCipher failed: %v", err)
	}
	st := store.NewTechnicianStore(db, cipher)
	if err := st.Upsert(ctx, store.TechnicianRecord{
		TelegramUserID:    555,
		SDPTechnicianID:   "9001",
		SDPTechnicianName: "Alice Tech",
	}, "valid-token"); err != nil {
		t.Fatalf("Upsert failed: %v", err)
	}

	var (
		mu          sync.Mutex
		sdpResponse = `{"response_status":[{"status_code":2000,"status":"success"}],"list_info":{"has_more_rows":false,"page":1,"row_count":8},"requests":[]}`
		lastSentTxt string
	)

	sdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		resp := sdpResponse
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(resp))
	}))
	defer sdpSrv.Close()

	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		mu.Lock()
		lastSentTxt = string(bodyBytes)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":10,"date":1700000000,"chat":{"id":555,"type":"private"},"text":"ok"}}`))
	}))
	defer tgSrv.Close()

	sdpSvc, err := sdp.NewService(sdpSrv.URL, "svc-token", "udf_tg", false)
	if err != nil {
		t.Fatalf("sdp.NewService failed: %v", err)
	}
	router := NewRouter(st, sdpSvc, 8, slog.New(slog.NewTextHandler(io.Discard, nil)))
	b, err := tgbot.New("123:TEST", tgbot.WithServerURL(tgSrv.URL), tgbot.WithSkipGetMe(), tgbot.WithNotAsyncHandlers())
	if err != nil {
		t.Fatalf("tgbot.New failed: %v", err)
	}
	router.Register(b)

	sendStart := func(updateID int64) string {
		b.ProcessUpdate(ctx, &models.Update{
			ID: updateID,
			Message: &models.Message{
				ID:       int(updateID),
				From:     &models.User{ID: 555},
				Chat:     models.Chat{ID: 555, Type: models.ChatTypePrivate},
				Text:     "/start",
				Entities: []models.MessageEntity{{Type: models.MessageEntityTypeBotCommand, Offset: 0, Length: 6}},
			},
		})
		mu.Lock()
		defer mu.Unlock()
		return lastSentTxt
	}

	// Empty list on page 1 -> no paginator row in reply_markup
	emptyBody := sendStart(1)
	_, emptyMarkup, hasEmptyMarkup := strings.Cut(emptyBody, `name="reply_markup"`)
	if !hasEmptyMarkup {
		t.Fatalf("expected reply_markup on empty ticket list, got: %s", emptyBody)
	}
	if strings.Contains(emptyMarkup, "Page 1") || strings.Contains(emptyMarkup, `"callback_data":"noop"`) {
		t.Fatalf("expected no paginator on empty ticket list, got: %s", emptyMarkup)
	}

	// Single page with items on page 1 -> no paginator row in reply_markup
	mu.Lock()
	sdpResponse = `{"response_status":[{"status_code":2000,"status":"success"}],"list_info":{"has_more_rows":false,"page":1,"row_count":8},"requests":[{"id":"701","subject":"Only ticket","status":{"id":"2","name":"Open"}}]}`
	mu.Unlock()
	singleBody := sendStart(2)
	_, singleMarkup, hasSingleMarkup := strings.Cut(singleBody, `name="reply_markup"`)
	if !hasSingleMarkup {
		t.Fatalf("expected reply_markup on single-page ticket list, got: %s", singleBody)
	}
	if !strings.Contains(singleMarkup, "#701") {
		t.Fatalf("expected ticket #701 in single-page list, got: %s", singleMarkup)
	}
	if strings.Contains(singleMarkup, "Page 1") || strings.Contains(singleMarkup, `"callback_data":"noop"`) {
		t.Fatalf("expected no paginator on single-page ticket list, got: %s", singleMarkup)
	}
}

func TestListCallbackWithReturnEncodingDecoding(t *testing.T) {
	cb := EncodeListCallbackWithReturn(sdp.FilterMyOpen, 1, 8)
	if cb != "l:my:1:8" {
		t.Fatalf("expected l:my:1:8, got %q", cb)
	}
	f, page, ret, ok := DecodeListCallbackWithReturn(cb)
	if !ok || f != sdp.FilterMyOpen || page != 1 || ret != 8 {
		t.Fatalf("DecodeListCallbackWithReturn failed: f=%q page=%d ret=%d ok=%v", f, page, ret, ok)
	}

	// Backward-compatible DecodeListCallback ignores returnPage.
	f2, page2, ok2 := DecodeListCallback(cb)
	if !ok2 || f2 != sdp.FilterMyOpen || page2 != 1 {
		t.Fatalf("DecodeListCallback failed: f=%q page=%d ok=%v", f2, page2, ok2)
	}

	// returnPage <= 1 omits the suffix.
	if got := EncodeListCallbackWithReturn(sdp.FilterMyOpen, 1, 1); got != "l:my:1" {
		t.Fatalf("expected l:my:1 for returnPage=1, got %q", got)
	}
	if _, _, _, ok := DecodeListCallbackWithReturn("l:my:1:1"); ok {
		t.Fatalf("expected returnPage=1 to be rejected")
	}
	if _, _, _, ok := DecodeListCallbackWithReturn("l:my:1:abc"); ok {
		t.Fatalf("expected non-numeric returnPage to be rejected")
	}
}

func TestBuildPaginatorRowWithReturn(t *testing.T) {
	pageCB := func(p int) string { return EncodeListCallback(sdp.FilterMyOpen, p) }
	jumpCB := func(from int) string { return EncodeListCallbackWithReturn(sdp.FilterMyOpen, 1, from) }

	// Page 1 without returnPage -> Page 1 is noop.
	row1 := BuildPaginatorRowWithReturn(1, 0, true, false, pageCB, jumpCB)
	if len(row1) != 2 || row1[0].Text != "Page 1" || row1[0].CallbackData != CallbackNoop || row1[1].CallbackData != "l:my:2" {
		t.Fatalf("unexpected page 1 row: %+v", row1)
	}

	// Page 8 -> Page 8 jumps to page 1 carrying returnPage=8.
	row8 := BuildPaginatorRowWithReturn(8, 0, true, false, pageCB, jumpCB)
	if len(row8) != 3 || row8[0].CallbackData != "l:my:7" || row8[1].Text != "Page 8" || row8[1].CallbackData != "l:my:1:8" || row8[2].CallbackData != "l:my:9" {
		t.Fatalf("unexpected page 8 row: %+v", row8)
	}

	// Page 1 with returnPage=8 -> sequential click on Page 1 returns to page 8.
	row1Return := BuildPaginatorRowWithReturn(1, 8, true, false, pageCB, jumpCB)
	if len(row1Return) != 2 || row1Return[0].Text != "Page 1" || row1Return[0].CallbackData != "l:my:8" || row1Return[1].CallbackData != "l:my:2" {
		t.Fatalf("unexpected page 1 return row: %+v", row1Return)
	}
}

func TestTicketListPageButtonJumpToFirstAndSequentialReturn(t *testing.T) {
	ctx := context.Background()
	db, err := store.OpenSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite failed: %v", err)
	}
	defer func() { _ = db.Close() }()

	cipher, err := crypto.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewCipher failed: %v", err)
	}
	st := store.NewTechnicianStore(db, cipher)
	if err := st.Upsert(ctx, store.TechnicianRecord{
		TelegramUserID:    555,
		SDPTechnicianID:   "9001",
		SDPTechnicianName: "Alice Tech",
	}, "valid-token"); err != nil {
		t.Fatalf("Upsert failed: %v", err)
	}

	var (
		mu            sync.Mutex
		lastEditedTxt string
	)

	sdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"response_status":[{"status_code":2000,"status":"success"}],"list_info":{"has_more_rows":true,"page":1,"row_count":8},"requests":[{"id":"701","subject":"Sample ticket","status":{"id":"2","name":"Open"}}]}`))
	}))
	defer sdpSrv.Close()

	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/editMessageText") || strings.HasSuffix(r.URL.Path, "/sendMessage") {
			mu.Lock()
			lastEditedTxt = string(bodyBytes)
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":10,"date":1700000000,"chat":{"id":555,"type":"private"},"text":"ok"}}`))
	}))
	defer tgSrv.Close()

	sdpSvc, err := sdp.NewService(sdpSrv.URL, "svc-token", "udf_tg", false)
	if err != nil {
		t.Fatalf("sdp.NewService failed: %v", err)
	}
	router := NewRouter(st, sdpSvc, 8, slog.New(slog.NewTextHandler(io.Discard, nil)))
	b, err := tgbot.New("123:TEST", tgbot.WithServerURL(tgSrv.URL), tgbot.WithSkipGetMe(), tgbot.WithNotAsyncHandlers())
	if err != nil {
		t.Fatalf("tgbot.New failed: %v", err)
	}
	router.Register(b)

	sendCB := func(updateID int64, data string) string {
		b.ProcessUpdate(ctx, &models.Update{
			ID: updateID,
			CallbackQuery: &models.CallbackQuery{
				ID:   "cb-" + data,
				From: models.User{ID: 555},
				Message: models.MaybeInaccessibleMessage{
					Message: &models.Message{
						ID:   10,
						Chat: models.Chat{ID: 555, Type: models.ChatTypePrivate},
					},
				},
				Data: data,
			},
		})
		mu.Lock()
		defer mu.Unlock()
		return lastEditedTxt
	}

	// 1. Open Page 8 -> Page 8 button should jump to Page 1 carrying returnPage=8 (l:my:1:8).
	page8Body := sendCB(1, EncodeListCallback(sdp.FilterMyOpen, 8))
	if !strings.Contains(page8Body, "Page 8") || !strings.Contains(page8Body, `"callback_data":"l:my:1:8"`) {
		t.Fatalf("expected Page 8 button to jump to page 1 with returnPage=8, got: %s", page8Body)
	}

	// 2. Click Page 8 (l:my:1:8) -> lands on Page 1 with Page 1 button pointing back to Page 8 (l:my:8).
	page1From8Body := sendCB(2, "l:my:1:8")
	if !strings.Contains(page1From8Body, "Page 1") || !strings.Contains(page1From8Body, `"text":"Page 1","callback_data":"l:my:8"`) {
		t.Fatalf("expected Page 1 button to return to page 8, got: %s", page1From8Body)
	}

	// 3. Sequential click on Page 1 (l:my:8) -> returns to Page 8, ready to jump to Page 1 again.
	backTo8Body := sendCB(3, "l:my:8")
	if !strings.Contains(backTo8Body, "Page 8") || !strings.Contains(backTo8Body, `"text":"Page 8","callback_data":"l:my:1:8"`) {
		t.Fatalf("expected return to Page 8, got: %s", backTo8Body)
	}

	// 4. Navigating normally to Page 1 (l:my:1) resets Page 1 button to noop.
	normalPage1Body := sendCB(4, "l:my:1")
	if !strings.Contains(normalPage1Body, `"text":"Page 1","callback_data":"noop"`) {
		t.Fatalf("expected normal Page 1 button to be noop, got: %s", normalPage1Body)
	}
}
