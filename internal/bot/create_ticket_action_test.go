package bot

import (
	"context"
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

func TestCreateTicketProvider_ListButtons(t *testing.T) {
	p := NewCreateTicketProvider(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	btns := p.ListButtons(ListButtonContext{
		Filter: sdp.FilterMyOpen,
		Page:   2,
	})
	btn, ok := btns[config.ActionAddTicket]
	if !ok {
		t.Fatalf("expected %q button when ticket_create is enabled", config.ActionAddTicket)
	}
	if btn.Text != "+ New Ticket" {
		t.Fatalf("unexpected button text: %q", btn.Text)
	}
	if btn.CallbackData != "c:new:my:2" {
		t.Fatalf("unexpected callback data: %q", btn.CallbackData)
	}

	disabledCfg, err := config.ParseInstanceConfig([]byte(`{
		"features": { "ticket_create": { "enabled": false } }
	}`))
	if err != nil {
		t.Fatalf("ParseInstanceConfig: %v", err)
	}
	p.SetUIConfig(disabledCfg.UIConfig())
	if disabledBtns := p.ListButtons(ListButtonContext{Filter: sdp.FilterMyOpen, Page: 1}); disabledBtns != nil {
		t.Fatalf("expected nil buttons when ticket_create is disabled, got %#v", disabledBtns)
	}
}

func TestCreateTicketProvider_ComingSoonFlow(t *testing.T) {
	ctx := context.Background()

	sdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"response_status":[{"status_code":2000,"status":"success"}],
			"requests":[
				{"id":"101","subject":"VPN issue","status":{"id":"2","name":"Открыта"}}
			],
			"list_info":{"has_more_rows":false,"start_index":1,"row_count":8}
		}`))
	}))
	defer sdpSrv.Close()

	var (
		tgMu        sync.Mutex
		lastSentTxt string
		lastEditTxt string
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

	instCfg := loadTestInstanceConfig(t)
	sdpSvc, _ := sdp.NewService(sdpSrv.URL, "svc-token", "udf_tg", false)
	sdpSvc.SetStatusRegistry(instCfg.StatusRegistry())

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	createProv := NewCreateTicketProvider(sdpSvc, logger)
	createProv.SetUIConfig(instCfg.UIConfig())

	router := NewRouter(st, sdpSvc, 8, logger)
	router.SetUIConfig(instCfg.UIConfig())
	router.RegisterListActionProviders(createProv)

	b, _ := tgbot.New("123:TEST", tgbot.WithServerURL(tgSrv.URL), tgbot.WithSkipGetMe(), tgbot.WithNotAsyncHandlers(), tgbot.WithDefaultHandler(router.DefaultHandler))
	router.Register(b)

	// 1. /start renders the "+ New Ticket" button in Zone 3.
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
	sent := lastSentTxt
	tgMu.Unlock()
	if !strings.Contains(sent, "+ New Ticket") || !strings.Contains(sent, "c:new:my:1") {
		t.Fatalf("expected New Ticket button in list keyboard, got: %s", sent)
	}

	// 2. Clicking "+ New Ticket" renders the Coming soon message with a Back to List button.
	b.ProcessUpdate(ctx, &models.Update{
		ID: 2,
		CallbackQuery: &models.CallbackQuery{
			ID:   "cb-new-1",
			From: models.User{ID: 1000},
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{
					ID:   100,
					Chat: models.Chat{ID: 1000, Type: models.ChatTypePrivate},
				},
			},
			Data: EncodeListActionCallback(ListRouteCreateTicket, sdp.FilterMyOpen, 1, ""),
		},
	})
	tgMu.Lock()
	edited := lastEditTxt
	tgMu.Unlock()
	if !strings.Contains(edited, "Coming soon!") || !strings.Contains(edited, "« Back to List") || !strings.Contains(edited, "l:my:1") {
		t.Fatalf("expected Coming soon view with Back to List button, got: %s", edited)
	}

	// 3. When ticket_create is disabled, clicking the callback answers with an alert.
	disabledCfg, err := config.ParseInstanceConfig([]byte(`{
		"features": { "ticket_create": { "enabled": false } }
	}`))
	if err != nil {
		t.Fatalf("ParseInstanceConfig: %v", err)
	}
	createProv.SetUIConfig(disabledCfg.UIConfig())
	router.SetUIConfig(disabledCfg.UIConfig())

	tgMu.Lock()
	lastEditTxt = ""
	lastAnsTxt = ""
	tgMu.Unlock()

	b.ProcessUpdate(ctx, &models.Update{
		ID: 3,
		CallbackQuery: &models.CallbackQuery{
			ID:   "cb-new-disabled",
			From: models.User{ID: 1000},
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{
					ID:   100,
					Chat: models.Chat{ID: 1000, Type: models.ChatTypePrivate},
				},
			},
			Data: EncodeListActionCallback(ListRouteCreateTicket, sdp.FilterMyOpen, 1, ""),
		},
	})
	tgMu.Lock()
	ans := lastAnsTxt
	editAfterDisable := lastEditTxt
	tgMu.Unlock()
	if !strings.Contains(ans, "not enabled") || editAfterDisable != "" {
		t.Fatalf("expected disabled alert and no edit; ans=%q edit=%q", ans, editAfterDisable)
	}
}
