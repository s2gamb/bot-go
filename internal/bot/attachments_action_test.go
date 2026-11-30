package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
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
	sdpapi "github.com/s2gamb/sdp-go"
)

func buildValidPNGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 20, G: 180, B: 90, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestAttachmentsAndInlineImages_TicketTaskAndCloseFlow(t *testing.T) {
	ctx := context.Background()
	pngBytes := buildValidPNGBytes(t, 40, 30)
	pdfBytes := []byte("%PDF-1.4\n%ticket report\n")

	// 1. Mock SupportCenter Plus server
	sdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("authtoken") != "alice-valid-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v3/requests/606":
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"request":{
					"id":"606",
					"subject":"VPN error screenshot and logs",
					"description":"<p>Popup: <img src='/inline/WorkOrder/606/popup.png' alt='Auth Error'/> and tracker <img src='https://evil.example.com/p.gif'/></p>",
					"status":{"id":"1","name":"Открыта"},
					"attachments":[
						{"id":"901","name":"report.pdf","size":{"display_value":"24 KB","value":"24576"},"content_type":"application/pdf"},
						{"id":"902","name":"huge.iso","size":{"display_value":"60 MB","value":"62914560"},"content_type":"application/octet-stream"}
					]
				}
			}`))
		case "/api/v3/requests/607":
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"request":{
					"id":"607",
					"subject":"Plain text ticket without files",
					"description":"<p>No attachments or inline images here.</p>",
					"status":{"id":"1","name":"Открыта"}
				}
			}`))
		case "/api/v3/requests/606/attachments/901/download":
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("Content-Disposition", `attachment; filename="report.pdf"`)
			_, _ = w.Write(pdfBytes)
		case "/inline/WorkOrder/606/popup.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		case "/api/v3/requests/606/tasks/55":
			_, _ = w.Write([]byte(`{
				"response_status":{"status_code":2000,"status":"success"},
				"task":{
					"id":"55",
					"title":"Check firewall rule",
					"description":"<p>Rule diagram: <img src='/inline/Task/55/rule.png'/></p>",
					"status":{"id":"1","name":"Открыта"},
					"attachments":[
						{"id":"701","name":"fw.png","size":{"display_value":"4 KB","value":"4096"},"content_type":"image/png"}
					]
				}
			}`))
		case "/api/v3/requests/606/tasks/55/attachments/701/download":
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Disposition", `attachment; filename="fw.png"`)
			_, _ = w.Write(pngBytes)
		case "/inline/Task/55/rule.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer sdpSrv.Close()

	// 2. Mock Telegram Bot API server
	type recordedCall struct {
		path string
		body string
	}
	var (
		mu             sync.Mutex
		calls          []recordedCall
		failSendPhoto  bool
		failDeleteMsg  bool
	)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		bodyStr := string(bodyBytes)

		mu.Lock()
		calls = append(calls, recordedCall{path: r.URL.Path, body: bodyStr})
		rejectPhoto := failSendPhoto
		rejectDelete := failDeleteMsg
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":999,"is_bot":true,"first_name":"SDPBot"}}`))
		case strings.HasSuffix(r.URL.Path, "/sendPhoto") && rejectPhoto:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: PHOTO_INVALID_DIMENSIONS"}`))
		case strings.HasSuffix(r.URL.Path, "/deleteMessage") && rejectDelete:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: message can't be deleted for everyone"}`))
		case strings.HasSuffix(r.URL.Path, "/deleteMessage"), strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"), strings.HasSuffix(r.URL.Path, "/sendChatAction"):
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":42,"date":1700000000,"chat":{"id":777,"type":"private"},"text":"ok"}}`))
		}
	}))
	defer tgSrv.Close()

	// 3. Setup store, providers, and router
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
		t.Fatalf("Upsert tech: %v", err)
	}

	sdpSvc, err := sdp.NewService(sdpSrv.URL, "svc-token", "udf_tg_id", false)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ic := loadTestInstanceConfig(t)
	sdpSvc.SetStatusRegistry(ic.StatusRegistry())
	uiCfg := ic.UIConfig()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	tasksProv := NewTasksProvider(sdpSvc, store.NewSupportRepStore(db), 8, logger)
	tasksProv.SetUIConfig(uiCfg)
	attProv := NewAttachmentsProvider(sdpSvc, 8, logger)
	attProv.SetUIConfig(uiCfg)

	router := NewRouter(techStore, sdpSvc, 8, logger, tasksProv, attProv)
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

	sendCB := func(id, data string) {
		b.ProcessUpdate(ctx, &models.Update{
			ID: 1,
			CallbackQuery: &models.CallbackQuery{
				ID:      id,
				From:    models.User{ID: 777},
				Message: mim,
				Data:    data,
			},
		})
	}

	// Step A: Ticket #607 without attachments/inline images omits "📎 Files" button
	mu.Lock()
	calls = nil
	mu.Unlock()
	sendCB("cb-plain", "d:607:my:1")
	mu.Lock()
	plainBody := calls[len(calls)-1].body
	mu.Unlock()
	if strings.Contains(plainBody, "a:att:") || strings.Contains(plainBody, "Files (") {
		t.Fatalf("expected Ticket #607 without files to omit Files button, got: %s", plainBody)
	}

	// Step B: Ticket #606 has 2 attachments + 1 downloadable inline image (external tracker ignored) -> "📎 Files (3)"
	mu.Lock()
	calls = nil
	mu.Unlock()
	sendCB("cb-606", "d:606:my:1")
	mu.Lock()
	detBody := calls[len(calls)-1].body
	mu.Unlock()
	for _, want := range []string{"Files (3)", "a:att:606:my:1", "[Image #1]"} {
		if !strings.Contains(detBody, want) {
			t.Fatalf("expected %q in Ticket #606 detail payload, got: %s", want, detBody)
		}
	}

	// Step C: Open Ticket #606 files picker -> lists report.pdf, huge.iso, Inline Image #1, and Download All (3)
	mu.Lock()
	calls = nil
	mu.Unlock()
	sendCB("cb-picker", "a:att:606:my:1")
	mu.Lock()
	pickerBody := calls[len(calls)-1].body
	mu.Unlock()
	for _, want := range []string{"report.pdf", "huge.iso", "Inline Image #1", "Download All (3)", "a:att:606:my:1:a:901", "a:att:606:my:1:i:1"} {
		if !strings.Contains(pickerBody, want) {
			t.Fatalf("expected %q in Ticket #606 picker payload, got: %s", want, pickerBody)
		}
	}

	// Step D: Download PDF attachment -> uses /sendDocument with "mc" Close button
	mu.Lock()
	calls = nil
	mu.Unlock()
	sendCB("cb-pdf", "a:att:606:my:1:a:901")
	mu.Lock()
	var sawSendDoc bool
	for _, c := range calls {
		if strings.HasSuffix(c.path, "/sendDocument") && strings.Contains(c.body, "report.pdf") && strings.Contains(c.body, `"callback_data":"mc"`) {
			sawSendDoc = true
		}
	}
	mu.Unlock()
	if !sawSendDoc {
		t.Fatalf("expected /sendDocument with report.pdf and 'mc' Close button, calls=%+v", calls)
	}

	// Step E: Download inline PNG -> uses /sendPhoto
	mu.Lock()
	calls = nil
	mu.Unlock()
	sendCB("cb-img", "a:att:606:my:1:i:1")
	mu.Lock()
	var sawSendPhoto bool
	for _, c := range calls {
		if strings.HasSuffix(c.path, "/sendPhoto") && strings.Contains(c.body, "Inline Image #1") && strings.Contains(c.body, `"callback_data":"mc"`) {
			sawSendPhoto = true
		}
	}
	mu.Unlock()
	if !sawSendPhoto {
		t.Fatalf("expected /sendPhoto for inline PNG image, calls=%+v", calls)
	}

	// Step F: Simulate Telegram /sendPhoto rejection -> auto-falls back to /sendDocument
	mu.Lock()
	calls = nil
	failSendPhoto = true
	mu.Unlock()
	sendCB("cb-img-fallback", "a:att:606:my:1:i:1")
	mu.Lock()
	failSendPhoto = false
	var attemptedPhoto, fellBackToDoc bool
	for _, c := range calls {
		if strings.HasSuffix(c.path, "/sendPhoto") {
			attemptedPhoto = true
		}
		if strings.HasSuffix(c.path, "/sendDocument") && strings.Contains(c.body, "popup.png") {
			fellBackToDoc = true
		}
	}
	mu.Unlock()
	if !attemptedPhoto || !fellBackToDoc {
		t.Fatalf("expected /sendPhoto failure to automatically retry via /sendDocument (photo=%v doc=%v)", attemptedPhoto, fellBackToDoc)
	}

	// Step G: Oversized >50 MB attachment posts dismissible warning without editing away the SPA screen
	mu.Lock()
	calls = nil
	mu.Unlock()
	sendCB("cb-huge", "a:att:606:my:1:a:902")
	mu.Lock()
	var sawOversizeNotice, editedSPA bool
	for _, c := range calls {
		if strings.HasSuffix(c.path, "/sendMessage") && strings.Contains(c.body, "50 MB") && strings.Contains(c.body, `"callback_data":"mc"`) {
			sawOversizeNotice = true
		}
		if strings.HasSuffix(c.path, "/editMessageText") {
			editedSPA = true
		}
	}
	mu.Unlock()
	if !sawOversizeNotice || editedSPA {
		t.Fatalf("expected dismissible 50 MB warning without overwriting SPA message (notice=%v editedSPA=%v)", sawOversizeNotice, editedSPA)
	}

	// Step H: Task #55 detail exposes "📎 Files (2)" and downloads task attachment + inline image
	mu.Lock()
	calls = nil
	mu.Unlock()
	sendCB("cb-task-view", "a:tsk:606:my:1:v:55:1")
	mu.Lock()
	taskDetBody := calls[len(calls)-1].body
	mu.Unlock()
	if !strings.Contains(taskDetBody, "Files (2)") || !strings.Contains(taskDetBody, "a:tsk:606:my:1:at:55:1") {
		t.Fatalf("expected Task #55 detail to show Files (2) button, got: %s", taskDetBody)
	}

	mu.Lock()
	calls = nil
	mu.Unlock()
	sendCB("cb-task-batch", "a:tsk:606:my:1:fall:55:1:1")
	mu.Lock()
	photoCount := 0
	for _, c := range calls {
		if strings.HasSuffix(c.path, "/sendPhoto") {
			photoCount++
		}
	}
	mu.Unlock()
	if photoCount != 2 {
		t.Fatalf("expected Task #55 batch download to send 2 photos (fw.png + rule.png), got %d", photoCount)
	}

	// Step I: "[ 🗑 Close ]" ("mc") deletes the media message, and falls back to EditMessageReplyMarkup if >48h old
	var mediaMIM models.MaybeInaccessibleMessage
	_ = json.Unmarshal([]byte(`{"message_id":42,"date":1700000000,"chat":{"id":777,"type":"private"}}`), &mediaMIM)

	mu.Lock()
	calls = nil
	mu.Unlock()
	b.ProcessUpdate(ctx, &models.Update{
		ID: 2,
		CallbackQuery: &models.CallbackQuery{
			ID:      "cb-close-ok",
			From:    models.User{ID: 777},
			Message: mediaMIM,
			Data:    CallbackMediaClose,
		},
	})
	mu.Lock()
	var sawDelete bool
	for _, c := range calls {
		if strings.HasSuffix(c.path, "/deleteMessage") && strings.Contains(c.body, `name="message_id"`) && strings.Contains(c.body, "42") {
			sawDelete = true
		}
	}
	mu.Unlock()
	if !sawDelete {
		t.Fatalf("expected /deleteMessage for message_id 42 on 'mc' callback, calls=%+v", calls)
	}

	mu.Lock()
	calls = nil
	failDeleteMsg = true
	mu.Unlock()
	b.ProcessUpdate(ctx, &models.Update{
		ID: 3,
		CallbackQuery: &models.CallbackQuery{
			ID:      "cb-close-old",
			From:    models.User{ID: 777},
			Message: mediaMIM,
			Data:    CallbackMediaClose,
		},
	})
	mu.Lock()
	failDeleteMsg = false
	var sawStripMarkup bool
	for _, c := range calls {
		if strings.HasSuffix(c.path, "/editMessageReplyMarkup") {
			sawStripMarkup = true
		}
	}
	mu.Unlock()
	if !sawStripMarkup {
		t.Fatalf("expected fallback /editMessageReplyMarkup when /deleteMessage fails on >48h media, calls=%+v", calls)
	}
}

func TestAttachmentCallbackBudgets_And_CustomCountBadgeLabel(t *testing.T) {
	attProv := NewAttachmentsProvider(nil, 8, nil)
	tasksProv := NewTasksProvider(nil, nil, 8, nil)

	// 19-digit Snowflake IDs stay strictly <= 64 bytes via automatic index fallback when needed.
	longTicketID := "1234567890123456789"
	longTaskID := "9876543210987654321"
	longAttItem := MediaItem{
		Kind:          MediaKindAttachment,
		AttachmentIdx: 4,
		Attachment:    sdpapi.Attachment{ID: "5555555555555555555", Name: "doc.pdf"},
	}

	ticketCB := attProv.encodeSelectItemCallback(longTicketID, sdp.FilterMyGroups, 99, longAttItem)
	if len(ticketCB) > maxCallbackDataBytes {
		t.Fatalf("ticket callback exceeded 64 bytes (%d): %q", len(ticketCB), ticketCB)
	}
	taskCB := tasksProv.encodeSelectTaskMediaCallback(longTicketID, sdp.FilterMyGroups, 99, longTaskID, 12, longAttItem)
	if len(taskCB) > maxCallbackDataBytes {
		t.Fatalf("task callback exceeded 64 bytes (%d): %q", len(taskCB), taskCB)
	}
	if !strings.HasSuffix(taskCB, ":fx:"+longTaskID+":12:4") {
		t.Fatalf("expected 19-digit task+ticket+attachment IDs to fall back to compact fx index route, got %q", taskCB)
	}

	// Custom label override in config.json preserves trailing " (N)" count badge.
	ic, err := config.ParseInstanceConfig([]byte(`{
		"layouts": {
			"labels": {
				"attachments": "📎 Вложения"
			}
		}
	}`))
	if err != nil {
		t.Fatalf("ParseInstanceConfig: %v", err)
	}
	rows := BuildActionGrid(
		ic.UIConfig(),
		config.ScreenTicketDetail,
		[][]string{{config.ActionAttachments}},
		map[string]ButtonResolver{
			config.ActionAttachments: func() *models.InlineKeyboardButton {
				return &models.InlineKeyboardButton{Text: "📎 Files (3)", CallbackData: "a:att:1:my:1"}
			},
		},
	)
	if len(rows) != 1 || len(rows[0]) != 1 || rows[0][0].Text != "📎 Вложения (3)" {
		t.Fatalf("expected custom label override to preserve (3) count badge, got %+v", rows)
	}
}
