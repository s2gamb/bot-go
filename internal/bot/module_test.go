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

type customPlugModule struct {
	mu           sync.Mutex
	ui           *config.UIConfig
	enabled      bool
	clearedUsers []int64
}

func (m *customPlugModule) ID() string { return "wlg" }

func (m *customPlugModule) SetUIConfig(ui *config.UIConfig) {
	m.mu.Lock()
	m.ui = ui
	m.mu.Unlock()
}

func (m *customPlugModule) Enabled(_ *config.UIConfig) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.enabled
}

func (m *customPlugModule) ClearUserCache(userID int64) {
	m.mu.Lock()
	m.clearedUsers = append(m.clearedUsers, userID)
	m.mu.Unlock()
}

func (m *customPlugModule) TicketButtons(bc TicketButtonContext) map[string]models.InlineKeyboardButton {
	return map[string]models.InlineKeyboardButton{
		"worklogs_plug": {
			Text:         "Worklogs",
			CallbackData: EncodeActionCallback(m.ID(), bc.Req.ID, bc.Filter, bc.Page),
		},
	}
}

func (m *customPlugModule) Handle(ctx context.Context, ac *ActionContext) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})
	m.mu.Lock()
	ui := m.ui
	m.mu.Unlock()

	rows := BuildActionGrid(ui, "worklog_plug_screen", ui.ScreenGrid("worklog_plug_screen"), map[string]ButtonResolver{
		"log_time": func() *models.InlineKeyboardButton {
			return &models.InlineKeyboardButton{
				Text:         "+ Log Time",
				CallbackData: EncodeActionSubCallback(m.ID(), ac.TicketID, ac.Filter, ac.Page, "add"),
			}
		},
	})
	EditOrSendMessage(ctx, ac.Bot, ac.ChatID, ac.MessageID, "⏱ <b>Worklogs</b>", &models.InlineKeyboardMarkup{InlineKeyboard: rows})
}

func TestPlugAndPlayModuleRegistry_CustomAndDefaultModules(t *testing.T) {
	ctx := context.Background()

	// 1. Register a brand-new module's ModuleConfigSpec without editing internal/config or router files.
	config.RegisterModuleConfigSpec(config.ModuleConfigSpec{
		Name: "worklogs_plug",
		Screens: []config.ScreenSpec{
			{
				Screen:         "worklog_plug_screen",
				AllowedActions: []string{"log_time"},
				DefaultGrid:    [][]string{{"log_time"}},
				ParentActions: map[string][]string{
					config.ScreenTicketDetail: {"worklogs_plug"},
				},
			},
		},
	})

	ic, err := config.ParseInstanceConfig([]byte(`{
		"core": {
			"ticket_detail": {
				"layout": [
					["tasks"],
					["conversation"],
					["worklogs_plug"]
				]
			}
		},
		"modules": {
			"tasks": { "enabled": false }
		},
		"labels": {
			"worklogs_plug": "Time Logs"
		}
	}`))
	if err != nil {
		t.Fatalf("ParseInstanceConfig: %v", err)
	}

	sdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"response_status":{"status_code":2000,"status":"success"},
			"request":{"id":"500","subject":"Plug-and-play test","status":{"id":"1","name":"Открыта"}}
		}`))
	}))
	defer sdpSrv.Close()

	var (
		tgMu        sync.Mutex
		lastEditTxt string
		lastAnsTxt  string
	)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		tgMu.Lock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			lastEditTxt = string(b)
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			lastAnsTxt = string(b)
		}
		tgMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/answerCallbackQuery") {
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":10,"chat":{"id":777,"type":"private"}}}`))
	}))
	defer tgSrv.Close()

	db, _ := store.OpenSQLite(ctx, ":memory:")
	defer db.Close()
	cipher, _ := crypto.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	techStore := store.NewTechnicianStore(db, cipher)
	_ = techStore.Upsert(ctx, store.TechnicianRecord{
		TelegramUserID:    777,
		SDPTechnicianID:   "42",
		SDPTechnicianName: "Alice",
	}, "tok")

	sdpSvc, _ := sdp.NewService(sdpSrv.URL, "svc", "udf_tg", false)
	sdpSvc.SetStatusRegistry(loadTestInstanceConfig(t).StatusRegistry())
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	plug := &customPlugModule{enabled: true}
	factories := append(DefaultModules(), func(_ ModuleDeps) Module { return plug })

	router := NewRouter(techStore, sdpSvc, 8, logger)
	router.SetUIConfig(ic.UIConfig())
	router.RegisterModuleFactories(ModuleDeps{
		DB:       db,
		SDP:      sdpSvc,
		RepStore: store.NewSupportRepStore(db),
		PerPage:  8,
		Logger:   logger,
	}, factories...)

	b, _ := tgbot.New("123:TEST", tgbot.WithServerURL(tgSrv.URL), tgbot.WithSkipGetMe(), tgbot.WithNotAsyncHandlers())
	router.Register(b)

	var mim models.MaybeInaccessibleMessage
	_ = json.Unmarshal([]byte(`{"message_id":10,"date":1700000000,"chat":{"id":777,"type":"private"}}`), &mim)

	sendCB := func(data string) {
		b.ProcessUpdate(ctx, &models.Update{
			ID: 1,
			CallbackQuery: &models.CallbackQuery{
				ID:      "cb",
				From:    models.User{ID: 777},
				Message: mim,
				Data:    data,
			},
		})
	}

	// 2. Ticket Detail hides disabled Tasks (propagated automatically via Router.SetUIConfig!),
	// shows Conversation, and renders custom plug-in button with custom label "Time Logs".
	sendCB("d:500:my:1")
	tgMu.Lock()
	detBody := lastEditTxt
	tgMu.Unlock()
	if strings.Contains(detBody, "a:tsk:") {
		t.Fatalf("expected disabled Tasks module omitted via auto-propagated UIConfig, got: %s", detBody)
	}
	if !strings.Contains(detBody, "Conversations") || !strings.Contains(detBody, "Time Logs") || !strings.Contains(detBody, "a:wlg:500:my:1") {
		t.Fatalf("expected Conversation and custom Time Logs button on Ticket Detail, got: %s", detBody)
	}

	// 3. Clicking custom module callback dispatches to customPlugModule.Handle and renders its registered default grid.
	sendCB("a:wlg:500:my:1")
	tgMu.Lock()
	plugBody := lastEditTxt
	tgMu.Unlock()
	if !strings.Contains(plugBody, "Worklogs") || !strings.Contains(plugBody, "+ Log Time") {
		t.Fatalf("expected custom module screen rendered, got: %s", plugBody)
	}

	// 4. ModuleGate dynamically blocks disabled custom module callbacks.
	plug.mu.Lock()
	plug.enabled = false
	plug.mu.Unlock()
	sendCB("a:wlg:500:my:1")
	tgMu.Lock()
	ans := lastAnsTxt
	tgMu.Unlock()
	if !strings.Contains(ans, "not enabled") {
		t.Fatalf("expected disabled alert from ModuleGate, got: %s", ans)
	}

	// 5. InvalidateUserListCache propagates to custom UserCacheClearer.
	router.InvalidateUserListCache(777)
	plug.mu.Lock()
	cleared := len(plug.clearedUsers)
	plug.mu.Unlock()
	if cleared != 1 {
		t.Fatalf("expected ClearUserCache(777) called once, got %d", cleared)
	}
}
