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
	tasksProvider := NewTasksProvider(sdpSvc, 8, logger)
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

	// Step D: Clicking placeholder "➕ Add Task" answers with Coming soon alert
	sendCB(4, "a:tsk:606:my:1:add")
	mu.Lock()
	if !strings.Contains(lastCallbackAns, "coming soon") {
		t.Fatalf("expected coming soon alert for Add Task placeholder, got: %s", lastCallbackAns)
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
}
