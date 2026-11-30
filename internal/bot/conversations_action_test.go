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

func TestConversationsProvider_EndToEndTimelineNotesReplyAndFiles(t *testing.T) {
	ctx := context.Background()
	pdfBytes := []byte("%PDF-1.4\n%reply attachment\n")

	var (
		mu             sync.Mutex
		notesListCalls int
		convsListCalls int
		postedNote     map[string]any
		postedReply    map[string]any
	)

	// 1. Mock SupportCenter Plus server
	sdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("authtoken") != "alice-valid-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/requests/619":
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"request":{
					"id":"619",
					"subject":"VPN disconnects",
					"has_notes":true,
					"status":{"id":"1","name":"Открыта"},
					"requester":{"id":"99","name":"Bob User","email_id":"bob@example.com"}
				}
			}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/requests/620":
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"request":{
					"id":"620",
					"subject":"No email requester",
					"status":{"id":"1","name":"Открыта"},
					"requester":{"id":"100","name":"Walk-in User"}
				}
			}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/requests/619/notes":
			mu.Lock()
			notesListCalls++
			mu.Unlock()
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"list_info":{"has_more_rows":false,"start_index":1,"row_count":1},
				"notes":[
					{"id":"9601","show_to_requester":false,"added_by":{"name":"admin"},"added_time":{"display_value":"30/11/2026 17:18","value":"2000"}}
				]
			}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/requests/619/conversations":
			mu.Lock()
			convsListCalls++
			mu.Unlock()
			_, _ = w.Write([]byte(`{
				"response_status":[{"status_code":2000,"status":"success"}],
				"list_info":{"has_more_rows":false,"start_index":1,"row_count":2},
				"conversations":[
					{"id":"1028","type":"reply","sender":{"name":"Alice Tech"},"sent_time":{"display_value":"30/11/2026 17:20","value":"3000"},"has_attachments":true,"content_url":"/api/v3/requests/619/notifications/1028"},
					{"id":"1015","type":"conversation","sender":{"name":"Bob User"},"sent_time":{"display_value":"30/11/2026 17:10","value":"1000"},"content_url":"/api/v3/requests/619/notifications/1015"}
				]
			}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/requests/619/notifications/1028":
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"notification":{
					"id":"1028",
					"type":"reply",
					"subject":"Re: [Request ID :^@619^@] : VPN disconnects",
					"description":"<p>Please check attached guide.</p>",
					"sender":{"name":"Alice Tech"},
					"to":[{"email_id":"bob@example.com"}],
					"cc":[{"email_id":"manager@example.com"}],
					"attachments":[{"id":"88","name":"guide.pdf","content_type":"application/pdf","content_url":"/api/v3/requests/619/attachments/88/download"}]
				}
			}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v3/requests/619/attachments/88/download":
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("Content-Disposition", `attachment; filename="guide.pdf"`)
			_, _ = w.Write(pdfBytes)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/requests/619/notes":
			_ = r.ParseForm()
			var body map[string]any
			_ = json.Unmarshal([]byte(r.FormValue("input_data")), &body)
			mu.Lock()
			postedNote = body["note"].(map[string]any)
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"response_status":{"status_code":2000,"status":"success"},"note":{"id":"9605"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v3/requests/619/notifications":
			_ = r.ParseForm()
			var body map[string]any
			_ = json.Unmarshal([]byte(r.FormValue("input_data")), &body)
			mu.Lock()
			postedReply = body["notification"].(map[string]any)
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"response_status":{"status_code":2000,"status":"success"},"notification":{"id":"1029"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer sdpSrv.Close()

	// 2. Mock Telegram server
	type tgCall struct {
		path string
		body string
	}
	var (
		tgMu    sync.Mutex
		tgCalls []tgCall
	)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bBytes, _ := io.ReadAll(r.Body)
		tgMu.Lock()
		tgCalls = append(tgCalls, tgCall{path: r.URL.Path, body: string(bBytes)})
		tgMu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":999,"is_bot":true,"first_name":"SDPBot"}}`))
		case strings.HasSuffix(r.URL.Path, "/deleteMessage"), strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"), strings.HasSuffix(r.URL.Path, "/sendChatAction"):
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":10,"date":1700000000,"chat":{"id":777,"type":"private"},"text":"ok"}}`))
		}
	}))
	defer tgSrv.Close()

	// 3. Setup store, config (with ^@ delimiter), provider, router
	db, err := store.OpenSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer db.Close()

	cipher, _ := crypto.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	techStore := store.NewTechnicianStore(db, cipher)
	if err := techStore.Upsert(ctx, store.TechnicianRecord{
		TelegramUserID:    777,
		SDPTechnicianID:   "42",
		SDPTechnicianName: "Alice Tech",
	}, "alice-valid-token"); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	ic, err := config.ParseInstanceConfig([]byte(`{
		"modules": {
			"conversation": {
				"flows": {
					"default_visibility": "private",
					"confirm_reply": true,
					"reply_id_delimiter": "^@"
				}
			}
		}
	}`))
	if err != nil {
		t.Fatalf("ParseInstanceConfig: %v", err)
	}
	uiCfg := ic.UIConfig()

	sdpSvc, err := sdp.NewService(sdpSrv.URL, "svc-token", "udf_tg", false)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	sdpSvc.SetStatusRegistry(loadTestInstanceConfig(t).StatusRegistry())

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	convProv := NewConversationsProvider(sdpSvc, 2, logger) // perPage=2 to test pagination & cache
	convProv.SetUIConfig(uiCfg)

	router := NewRouter(techStore, sdpSvc, 8, logger, convProv)
	router.SetUIConfig(uiCfg)

	b, err := tgbot.New("123:TESTTOKEN",
		tgbot.WithServerURL(tgSrv.URL),
		tgbot.WithNotAsyncHandlers(),
		tgbot.WithDefaultHandler(router.DefaultHandler),
	)
	if err != nil {
		t.Fatalf("tgbot.New: %v", err)
	}
	router.Register(b)

	var mim models.MaybeInaccessibleMessage
	_ = json.Unmarshal([]byte(`{"message_id":10,"date":1700000000,"chat":{"id":777,"type":"private"}}`), &mim)

	sendCB := func(id, data string) string {
		tgMu.Lock()
		tgCalls = nil
		tgMu.Unlock()
		b.ProcessUpdate(ctx, &models.Update{
			ID: 1,
			CallbackQuery: &models.CallbackQuery{
				ID:      id,
				From:    models.User{ID: 777},
				Message: mim,
				Data:    data,
			},
		})
		tgMu.Lock()
		defer tgMu.Unlock()
		if len(tgCalls) == 0 {
			return ""
		}
		return tgCalls[len(tgCalls)-1].body
	}

	// Step A: Ticket #619 detail displays "Conversations •"
	detBody := sendCB("cb-det", "d:619:my:1")
	if !strings.Contains(detBody, "Conversations •") || !strings.Contains(detBody, "a:nts:619:my:1") {
		t.Fatalf("expected Conversation • button on ticket #619 detail, got: %s", detBody)
	}

	// Step B: By default (cache_ttl_seconds omitted -> 0), timeline fetches live without caching
	tl1 := sendCB("cb-tl1", "a:nts:619:my:1")
	for _, want := range []string{
		"a:nts:619:my:1:v:c1028:1",
		"a:nts:619:my:1:v:n9601:1",
		"a:nts:619:my:1:p:2",
		`{"text":"+ Add Note","callback_data":"a:nts:619:my:1:add:1"}`,
		`{"text":"Reply","callback_data":"a:nts:619:my:1:rp:1"}`,
	} {
		if !strings.Contains(tl1, want) {
			t.Fatalf("expected %q in timeline page 1, got: %s", want, tl1)
		}
	}
	_ = sendCB("cb-tl2-uncached", "a:nts:619:my:1:p:2")
	mu.Lock()
	if notesListCalls != 2 || convsListCalls != 2 {
		t.Fatalf("expected default cache_ttl_seconds=0 to fetch live on page 2 (calls=%d/%d)", notesListCalls, convsListCalls)
	}
	mu.Unlock()

	// Step B1b: Opting into modules.conversation.cache_ttl_seconds=60 enables TimelineCache (and r:1 bypasses it)
	cachedIC, err := config.ParseInstanceConfig([]byte(`{
		"modules": {
			"conversation": {
				"cache_ttl_seconds": 60,
				"flows": {
					"default_visibility": "private",
					"confirm_reply": true,
					"reply_id_delimiter": "^@"
				}
			}
		}
	}`))
	if err != nil {
		t.Fatalf("ParseInstanceConfig(cached): %v", err)
	}
	router.SetUIConfig(cachedIC.UIConfig())

	_ = sendCB("cb-tl1-cached", "a:nts:619:my:1")
	_ = sendCB("cb-tl2-cached", "a:nts:619:my:1:p:2")
	mu.Lock()
	if notesListCalls != 3 || convsListCalls != 3 {
		t.Fatalf("expected opted-in cache_ttl_seconds=60 to hit cache on page 2 (calls=%d/%d)", notesListCalls, convsListCalls)
	}
	mu.Unlock()

	// Step B2: Cancelling "+ Add Note" from page 2 returns to page 2
	_ = sendCB("cb-add-p2", "a:nts:619:my:1:add:2")
	cancelP2 := sendCB("cb-cnl-p2", "a:nts:619:my:1:cnl")
	if !strings.Contains(cancelP2, "Page 2") {
		t.Fatalf("expected cancelling Add Note from page 2 to return to Page 2, got: %s", cancelP2)
	}

	_ = sendCB("cb-tlr", "a:nts:619:my:1:r:1")
	mu.Lock()
	if notesListCalls != 4 || convsListCalls != 4 {
		t.Fatalf("expected r:1 refresh to bypass TimelineCache (calls=%d/%d)", notesListCalls, convsListCalls)
	}
	mu.Unlock()

	// Restore default uncached UI config for remaining steps
	router.SetUIConfig(uiCfg)

	// Step C: Clear cache (simulating >60s expiry), then view conversation #1028 -> resolves statelessly & shows unified 2-row footer + Files (1) & Reply
	convProv.ClearUserCache(777)
	entryBody := sendCB("cb-v", "a:nts:619:my:1:v:c1028:1")
	for _, want := range []string{
		"Reply #1028",
		"manager@example.com",
		"Files (1)",
		"a:nts:619:my:1:f:c1028:1",
		"a:nts:619:my:1:rp:c1028:1",
		"Refresh •",
		"« Back to Conversations",
		"« Back to Ticket",
	} {
		if !strings.Contains(entryBody, want) {
			t.Fatalf("expected %q in entry detail, got: %s", want, entryBody)
		}
	}

	// Step C2: Non-auth SDP error (404 on missing entry) preserves "« Back to Conversations" & "« Back to Ticket"
	errEntryBody := sendCB("cb-v-404", "a:nts:619:my:1:v:c99999:2")
	if !strings.Contains(errEntryBody, "« Back to Conversations") || !strings.Contains(errEntryBody, "a:nts:619:my:1:p:2") || !strings.Contains(errEntryBody, "« Back to Ticket") {
		t.Fatalf("expected non-auth entry error to keep Back to Conversation (page 2) and Back to Ticket, got: %s", errEntryBody)
	}

	_ = sendCB("cb-dl", "a:nts:619:my:1:fx:c1028:0")
	tgMu.Lock()
	var sawDoc bool
	for _, c := range tgCalls {
		if strings.HasSuffix(c.path, "/sendDocument") && strings.Contains(c.body, "guide.pdf") && strings.Contains(c.body, `"callback_data":"mc"`) {
			sawDoc = true
		}
	}
	tgMu.Unlock()
	if !sawDoc {
		t.Fatalf("expected /sendDocument with guide.pdf and mc Close button, calls=%+v", tgCalls)
	}

	// Step D: Add Note -> toggle visibility to Public -> send text -> deletes user message & POSTs show_to_requester=true
	_ = sendCB("cb-add", "a:nts:619:my:1:add")
	visBody := sendCB("cb-vis", "a:nts:619:my:1:vis")
	if !strings.Contains(visBody, "Public") {
		t.Fatalf("expected visibility toggled to Public, got: %s", visBody)
	}

	tgMu.Lock()
	tgCalls = nil
	tgMu.Unlock()
	b.ProcessUpdate(ctx, &models.Update{
		ID: 2,
		Message: &models.Message{
			ID:   201,
			From: &models.User{ID: 777},
			Chat: models.Chat{ID: 777, Type: models.ChatTypePrivate},
			Text: "Checked tunnel status",
		},
	})
	mu.Lock()
	if postedNote == nil || postedNote["show_to_requester"] != true || postedNote["description"] != "Checked tunnel status" {
		t.Fatalf("unexpected posted note: %+v", postedNote)
	}
	mu.Unlock()
	tgMu.Lock()
	var deletedUserMsg bool
	for _, c := range tgCalls {
		if strings.HasSuffix(c.path, "/deleteMessage") && strings.Contains(c.body, "201") {
			deletedUserMsg = true
		}
	}
	tgMu.Unlock()
	if !deletedUserMsg {
		t.Fatal("expected user's note text message to be deleted")
	}

	// Step E: Reply to conversation #1028 -> inherits CC + ^@ delimiter -> preview -> Edit -> Send
	rpPrompt := sendCB("cb-rp", "a:nts:619:my:1:rp:c1028:1")
	if !strings.Contains(rpPrompt, "bob@example.com") || !strings.Contains(rpPrompt, "manager@example.com") || !strings.Contains(rpPrompt, "^@619^@") {
		t.Fatalf("expected requester+CC+^@619^@ in reply prompt, got: %s", rpPrompt)
	}

	tgMu.Lock()
	tgCalls = nil
	tgMu.Unlock()
	b.ProcessUpdate(ctx, &models.Update{
		ID: 3,
		Message: &models.Message{
			ID:   202,
			From: &models.User{ID: 777},
			Chat: models.Chat{ID: 777, Type: models.ChatTypePrivate},
			Text: "First draft",
		},
	})
	tgMu.Lock()
	previewBody := tgCalls[len(tgCalls)-1].body
	tgMu.Unlock()
	if !strings.Contains(previewBody, "Confirm Reply") || !strings.Contains(previewBody, "a:nts:619:my:1:snd") {
		t.Fatalf("expected reply confirmation preview, got: %s", previewBody)
	}

	// Edit keeps draft and re-opens prompt
	editBody := sendCB("cb-edt", "a:nts:619:my:1:edt")
	if !strings.Contains(editBody, "First draft") {
		t.Fatalf("expected Edit to display previous draft, got: %s", editBody)
	}

	// Send new text -> preview -> confirm Send
	b.ProcessUpdate(ctx, &models.Update{
		ID: 4,
		Message: &models.Message{
			ID:   203,
			From: &models.User{ID: 777},
			Chat: models.Chat{ID: 777, Type: models.ChatTypePrivate},
			Text: "Final reply text",
		},
	})
	_ = sendCB("cb-snd", "a:nts:619:my:1:snd")
	mu.Lock()
	if postedReply == nil || postedReply["type"] != "reply" || postedReply["description"] != "Final reply text" {
		t.Fatalf("unexpected posted reply: %+v", postedReply)
	}
	if subj, _ := postedReply["subject"].(string); subj != "Re: [Request ID :^@619^@] : VPN disconnects" {
		t.Fatalf("unexpected reply subject: %q", subj)
	}
	mu.Unlock()

	// Step F: Ticket #620 requester without email -> ShowAlert warning, no dialog opened
	noEmailResp := sendCB("cb-noemail", "a:nts:620:my:1:rp")
	if !strings.Contains(noEmailResp, "no email") {
		t.Fatalf("expected no-email alert for ticket #620, got: %s", noEmailResp)
	}
	if _, active := router.dialogs.Get(777); active {
		t.Fatal("expected no active dialog when requester has no email")
	}

	// Step G: /cancel while replying to conversation #1028 returns to entry detail
	_ = sendCB("cb-rp2", "a:nts:619:my:1:rp:c1028:1")
	tgMu.Lock()
	tgCalls = nil
	tgMu.Unlock()
	b.ProcessUpdate(ctx, &models.Update{
		ID: 5,
		Message: &models.Message{
			ID:   204,
			From: &models.User{ID: 777},
			Chat: models.Chat{ID: 777, Type: models.ChatTypePrivate},
			Text: "/cancel",
			Entities: []models.MessageEntity{
				{Type: models.MessageEntityTypeBotCommand, Offset: 0, Length: 7},
			},
		},
	})
	tgMu.Lock()
	cancelBody := tgCalls[len(tgCalls)-1].body
	tgMu.Unlock()
	if !strings.Contains(cancelBody, "Reply #1028") {
		t.Fatalf("expected /cancel during message reply to return to Reply #1028 detail, got: %s", cancelBody)
	}
}

func TestConversationsProvider_FeatureFlagsAndCallbackBudget(t *testing.T) {
	// 1. 19-digit IDs stay strictly <= 64 bytes on every sub-route.
	longTicket := "1234567890123456789"
	longEntry := "c9876543210987654321"
	subs := []string{
		"p:99:99",
		"r:99",
		"v:" + longEntry + ":99",
		"f:" + longEntry + ":99:9",
		"fx:" + longEntry + ":99",
		"fi:" + longEntry + ":99",
		"fall:" + longEntry + ":9",
		"rp:" + longEntry + ":99",
		"add", "vis", "rp", "snd", "edt", "cnl",
	}
	for _, sub := range subs {
		raw := PrefixDetailAction + ActionRouteNotes + ":" + longTicket + ":grp:99:" + sub
		if len(raw) > maxCallbackDataBytes {
			t.Errorf("callback %q exceeded 64 bytes (%d)", raw, len(raw))
		}
	}

	// 2. Disabled add_note/reply hides buttons via UIConfig.
	ic, err := config.ParseInstanceConfig([]byte(`{
		"modules": {
			"conversation": {
				"enabled": true,
				"capabilities": {
					"add_note": false,
					"reply": false
				}
			}
		}
	}`))
	if err != nil {
		t.Fatalf("ParseInstanceConfig: %v", err)
	}
	if ic.UIConfig().Features.ConversationAddNote || ic.UIConfig().Features.ConversationReply {
		t.Fatalf("expected add_note and reply disabled")
	}
}
