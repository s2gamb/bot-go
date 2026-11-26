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
	"github.com/s2gamb/bot-go/internal/crypto"
	"github.com/s2gamb/bot-go/internal/sdp"
	"github.com/s2gamb/bot-go/internal/store"
)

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
	if !strings.Contains(lastSentTxt, "E-42") || !strings.Contains(lastSentTxt, "[Image]") {
		t.Fatalf("expected ticket detail with sanitized description and [Image], got: %s", lastSentTxt)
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
		parsed.Task.Status["name"] != sdp.StatusOpen {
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

	// Step 1b: Edit menu lists Technician, Status, Description, and Back to Task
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

	var (
		mu             sync.Mutex
		lastUpdateBody string
		currentStatus  = sdp.StatusInProgress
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

	var (
		mu             sync.Mutex
		status501      = sdp.StatusInProgress
		desc501        = "<p>&nbsp;</p>" // Empty HTML should be treated as missing description
		status502      = sdp.StatusOpen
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
			status502 = sdp.StatusCompleted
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

	// Step 1: In-progress task #501 detail renders "✅ Mark as Done" (dn:501:1) next to "✏️ Edit"
	sendCB(1, "a:tsk:606:my:1:v:501:1")
	tgMu.Lock()
	for _, want := range []string{
		"Mark as Done",
		"a:tsk:606:my:1:dn:501:1",
		"a:tsk:606:my:1:ed:501:1",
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

	// Step 4: Edit menu renders "🗑 Delete" button
	sendCB(9, "a:tsk:606:my:1:ed:501:1")
	tgMu.Lock()
	if !strings.Contains(lastEditTxt, "Delete") || !strings.Contains(lastEditTxt, "a:tsk:606:my:1:dl:501:1") {
		t.Fatalf("expected Delete button in edit menu, got: %s", lastEditTxt)
	}
	tgMu.Unlock()

	// Step 5: Clicking "🗑 Delete" shows confirmation prompt with Yes, Delete and Cancel
	sendCB(10, "a:tsk:606:my:1:dl:501:1")
	tgMu.Lock()
	for _, want := range []string{
		"Delete Task #501?",
		"Yes, Delete",
		"a:tsk:606:my:1:dlc:501:1",
		"a:tsk:606:my:1:ed:501:1",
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
