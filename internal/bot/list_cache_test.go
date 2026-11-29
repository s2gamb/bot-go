package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/s2gamb/bot-go/internal/config"
	"github.com/s2gamb/bot-go/internal/crypto"
	"github.com/s2gamb/bot-go/internal/sdp"
	"github.com/s2gamb/bot-go/internal/store"
)

func TestEffectiveBucketPages(t *testing.T) {
	// Standard defaults: 8 per page, 8 bucket pages, 90s TTL -> 8 pages, 64 rows
	if p, rc := EffectiveBucketPages(8, 8, 90*time.Second); p != 8 || rc != 64 {
		t.Fatalf("expected (8, 64), got (%d, %d)", p, rc)
	}
	// Clamped to SDP's 100-row ceiling while keeping exact multiple of perPage: 30 per page -> max 3 pages (90 rows)
	if p, rc := EffectiveBucketPages(30, 8, 90*time.Second); p != 3 || rc != 90 {
		t.Fatalf("expected (3, 90), got (%d, %d)", p, rc)
	}
	// Max perPage=50 -> 2 pages (100 rows)
	if p, rc := EffectiveBucketPages(50, 8, 90*time.Second); p != 2 || rc != 100 {
		t.Fatalf("expected (2, 100), got (%d, %d)", p, rc)
	}
	// Disabled TTL -> 1 page, perPage rows
	if p, rc := EffectiveBucketPages(8, 8, 0); p != 1 || rc != 8 {
		t.Fatalf("expected (1, 8) when TTL=0, got (%d, %d)", p, rc)
	}
}

func TestListRefreshCallbackEncodingDecoding(t *testing.T) {
	cb := EncodeListRefreshCallback(sdp.FilterMyGroups, 4)
	if cb != "l:grp:4:r" {
		t.Fatalf("expected l:grp:4:r, got %q", cb)
	}
	f, page, ret, refresh, ok := DecodeListCallbackFull(cb)
	if !ok || f != sdp.FilterMyGroups || page != 4 || ret != 0 || !refresh {
		t.Fatalf("DecodeListCallbackFull failed: f=%q page=%d ret=%d refresh=%v ok=%v", f, page, ret, refresh, ok)
	}
	// DecodeListCallback extracts filter + page cleanly
	if f2, p2, ok2 := DecodeListCallback(cb); !ok2 || f2 != sdp.FilterMyGroups || p2 != 4 {
		t.Fatalf("DecodeListCallback failed on refresh callback: f=%q page=%d ok=%v", f2, p2, ok2)
	}
	// DecodeListCallbackWithReturn rejects ":r" since it expects an integer returnPage when 3 parts are present
	if _, _, _, ok3 := DecodeListCallbackWithReturn(cb); ok3 {
		t.Fatal("expected DecodeListCallbackWithReturn to return false for refresh suffix")
	}
}

func TestTicketListCache_TTLAndSweep(t *testing.T) {
	cache := NewTicketListCache()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	cache.now = func() time.Time { return now }

	bucket := TicketBucket{
		Items:          []CachedTicket{{ID: "1", Subject: "First", StatusName: "Open"}},
		BucketRowCount: 64,
		HasMoreRows:    false,
	}
	cache.Put(101, sdp.FilterMyOpen, 1, bucket, 90*time.Second)

	// Defensive copy check
	got, ok := cache.Get(101, sdp.FilterMyOpen, 1, 64)
	if !ok || len(got.Items) != 1 || got.Items[0].ID != "1" {
		t.Fatalf("expected cache hit, got %+v (ok=%v)", got, ok)
	}
	got.Items[0].ID = "mutated"
	got2, ok := cache.Get(101, sdp.FilterMyOpen, 1, 64)
	if !ok || got2.Items[0].ID != "1" {
		t.Fatalf("expected defensive copy on Get, got %+v", got2)
	}

	// Mismatched BucketRowCount misses
	if _, ok := cache.Get(101, sdp.FilterMyOpen, 1, 16); ok {
		t.Fatal("expected miss when BucketRowCount differs")
	}

	// Fixed TTL: reading at +60s does NOT extend expiration past +90s
	now = now.Add(60 * time.Second)
	if _, ok := cache.Get(101, sdp.FilterMyOpen, 1, 64); !ok {
		t.Fatal("expected hit at +60s within 90s fixed TTL")
	}
	now = now.Add(31 * time.Second) // +91s total
	if _, ok := cache.Get(101, sdp.FilterMyOpen, 1, 64); ok {
		t.Fatal("expected expiration miss at +91s (fixed TTL must not slide)")
	}

	// Trigger softSweepBucketCap cleanup
	for i := 1; i <= softSweepBucketCap+2; i++ {
		cache.Put(int64(i), sdp.FilterMyOpen, 1, bucket, 10*time.Second)
	}
	now = now.Add(15 * time.Second)
	cache.Put(9999, sdp.FilterMyOpen, 1, bucket, 60*time.Second)

	cache.mu.Lock()
	remaining := cache.totalBucketsLocked()
	cache.mu.Unlock()
	if remaining != 1 {
		t.Fatalf("expected expired buckets to be swept, leaving 1 active bucket, got %d", remaining)
	}
}

type mutatingMockProvider struct{}

func (m *mutatingMockProvider) ID() string { return ActionRouteTicketEdit }

func (m *mutatingMockProvider) TicketButtons(bc TicketButtonContext) map[string]models.InlineKeyboardButton {
	return nil
}

func (m *mutatingMockProvider) Handle(ctx context.Context, ac *ActionContext) {
	if ac.InvalidateListCache != nil {
		ac.InvalidateListCache()
	}
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})
}

func TestRouter_BucketPaginationRefreshFilterAndUserIsolation(t *testing.T) {
	ctx := context.Background()

	// Build 70 tickets for Alice (pages 1..9 at 8/page, spanning 2 buckets of 64)
	buildDataset := func(prefix string, count int) []map[string]any {
		out := make([]map[string]any, count)
		for i := 0; i < count; i++ {
			id := strconv.Itoa(1000 + i)
			out[i] = map[string]any{
				"id":      id,
				"subject": fmt.Sprintf("%s Ticket %d", prefix, i+1),
				"status":  map[string]any{"id": "2", "name": "Открыта"},
			}
		}
		return out
	}

	var (
		sdpMu         sync.Mutex
		sdpCalls      int
		aliceMyPrefix = "InitialMy"
		aliceUnPrefix = "InitialUn"
		bobMyPrefix   = "BobMy"
	)

	sdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/requests" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		token := r.Header.Get("authtoken")
		rawInput := r.URL.Query().Get("input_data")
		var parsed struct {
			ListInfo struct {
				Page           int `json:"page"`
				RowCount       int `json:"row_count"`
				SearchCriteria []struct {
					Field string `json:"field"`
					Value any    `json:"value"`
				} `json:"search_criteria"`
			} `json:"list_info"`
		}
		_ = json.Unmarshal([]byte(rawInput), &parsed)
		page := max(1, parsed.ListInfo.Page)
		rowCount := max(1, parsed.ListInfo.RowCount)

		isUnassigned := false
		for _, c := range parsed.ListInfo.SearchCriteria {
			if c.Field == "technician" && c.Value == nil {
				isUnassigned = true
			}
		}

		sdpMu.Lock()
		sdpCalls++
		var dataset []map[string]any
		switch token {
		case "alice-token":
			if isUnassigned {
				dataset = buildDataset(aliceUnPrefix, 12)
			} else {
				dataset = buildDataset(aliceMyPrefix, 70)
			}
		case "bob-token":
			dataset = buildDataset(bobMyPrefix, 5)
		default:
			sdpMu.Unlock()
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"response_status":{"status_code":4000,"status":"failed"}}`))
			return
		}
		sdpMu.Unlock()

		start := (page - 1) * rowCount
		var slice []map[string]any
		hasMore := false
		if start < len(dataset) {
			end := min(start+rowCount, len(dataset))
			slice = dataset[start:end]
			hasMore = end < len(dataset)
		}

		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"response_status": []map[string]any{{"status_code": 2000, "status": "success"}},
			"list_info": map[string]any{
				"has_more_rows": hasMore,
				"page":          page,
				"row_count":     rowCount,
			},
			"requests": slice,
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer sdpSrv.Close()

	var (
		tgMu        sync.Mutex
		lastPayload string
	)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/editMessageText") || strings.HasSuffix(r.URL.Path, "/sendMessage") {
			tgMu.Lock()
			lastPayload = string(body)
			tgMu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/answerCallbackQuery") || strings.HasSuffix(r.URL.Path, "/deleteMessage") {
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":50,"chat":{"id":701,"type":"private"}}}`))
	}))
	defer tgSrv.Close()

	db, err := store.OpenSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer func() { _ = db.Close() }()

	cipher, _ := crypto.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	st := store.NewTechnicianStore(db, cipher)
	_ = st.Upsert(ctx, store.TechnicianRecord{TelegramUserID: 701, SDPTechnicianID: "42", SDPTechnicianName: "Alice"}, "alice-token")
	_ = st.Upsert(ctx, store.TechnicianRecord{TelegramUserID: 702, SDPTechnicianID: "43", SDPTechnicianName: "Bob"}, "bob-token")

	sdpSvc, err := sdp.NewService(sdpSrv.URL, "svc-token", "udf_tg", false)
	if err != nil {
		t.Fatalf("sdp.NewService: %v", err)
	}
	ic := loadTestInstanceConfig(t)
	sdpSvc.SetStatusRegistry(ic.StatusRegistry())

	router := NewRouter(st, sdpSvc, 8, slog.New(slog.NewTextHandler(io.Discard, nil)), &mutatingMockProvider{})
	router.SetUIConfig(ic.UIConfig())

	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	router.listCache.now = func() time.Time { return now }

	b, err := tgbot.New("123:TEST", tgbot.WithServerURL(tgSrv.URL), tgbot.WithSkipGetMe(), tgbot.WithNotAsyncHandlers())
	if err != nil {
		t.Fatalf("tgbot.New: %v", err)
	}
	router.Register(b)

	sendCB := func(userID int64, data string) string {
		b.ProcessUpdate(ctx, &models.Update{
			ID: 1,
			CallbackQuery: &models.CallbackQuery{
				ID:   "cb-" + data,
				From: models.User{ID: userID},
				Message: models.MaybeInaccessibleMessage{
					Message: &models.Message{
						ID:   50,
						Chat: models.Chat{ID: userID, Type: models.ChatTypePrivate},
					},
				},
				Data: data,
			},
		})
		tgMu.Lock()
		defer tgMu.Unlock()
		return lastPayload
	}

	sendCmd := func(userID int64, cmd string) string {
		b.ProcessUpdate(ctx, &models.Update{
			ID: 2,
			Message: &models.Message{
				ID:       60,
				From:     &models.User{ID: userID},
				Chat:     models.Chat{ID: userID, Type: models.ChatTypePrivate},
				Text:     cmd,
				Entities: []models.MessageEntity{{Type: models.MessageEntityTypeBotCommand, Offset: 0, Length: len(cmd)}},
			},
		})
		tgMu.Lock()
		defer tgMu.Unlock()
		return lastPayload
	}

	getCalls := func() int {
		sdpMu.Lock()
		defer sdpMu.Unlock()
		return sdpCalls
	}

	// 1. Alice /start -> fetches Bucket 1 (64 items, 1 SDP call) and renders Page 1 with Refresh callback "l:my:1:r"
	p1 := sendCmd(701, "/start")
	if getCalls() != 1 {
		t.Fatalf("expected 1 SDP call on /start, got %d", getCalls())
	}
	if !strings.Contains(p1, "InitialMy Ticket 1") || !strings.Contains(p1, `"callback_data":"l:my:1:r"`) {
		t.Fatalf("expected InitialMy Ticket 1 and refresh callback l:my:1:r, got: %s", p1)
	}

	// 2. Paginate through pages 2, 5, and 8 within Bucket 1 -> ZERO extra SDP calls!
	p2 := sendCB(701, "l:my:2")
	p5 := sendCB(701, "l:my:5")
	p8 := sendCB(701, "l:my:8")
	if getCalls() != 1 {
		t.Fatalf("expected 0 extra SDP calls for pages 2..8 in bucket 1, got total %d", getCalls())
	}
	if !strings.Contains(p2, "InitialMy Ticket 9") || !strings.Contains(p5, "InitialMy Ticket 33") || !strings.Contains(p8, "InitialMy Ticket 64") {
		t.Fatalf("unexpected sliced tickets across bucket 1 pages: p2=%s p5=%s p8=%s", p2, p5, p8)
	}
	if !strings.Contains(p8, `"callback_data":"l:my:9"`) {
		t.Fatalf("expected Next » to page 9 on page 8 when HasMoreRows=true, got: %s", p8)
	}

	// 3. Cross into Bucket 2 (Page 9: tickets 65..70) -> 1 SDP call for Bucket 2, no Next » beyond page 9
	p9 := sendCB(701, "l:my:9")
	if getCalls() != 2 {
		t.Fatalf("expected 2nd SDP call when crossing to page 9 (bucket 2), got %d", getCalls())
	}
	if !strings.Contains(p9, "InitialMy Ticket 65") || !strings.Contains(p9, "InitialMy Ticket 70") || strings.Contains(p9, "Next »") {
		t.Fatalf("expected final 6 tickets without Next » on page 9, got: %s", p9)
	}

	// 4. Jump Page 9 -> Page 1 -> Page 9 -> both buckets cached, ZERO extra SDP calls!
	_ = sendCB(701, "l:my:1:9")
	_ = sendCB(701, "l:my:9")
	if getCalls() != 2 {
		t.Fatalf("expected jump Page 9 <-> Page 1 to hit cached buckets 1 & 2, got %d SDP calls", getCalls())
	}

	// 5. Switch filter my -> un -> my: 'un' fetches once (3rd call), switching back to 'my' hits cache!
	un1 := sendCB(701, "l:un:1")
	if getCalls() != 3 || !strings.Contains(un1, "InitialUn Ticket 1") {
		t.Fatalf("expected 3rd SDP call for Unassigned filter, got calls=%d body=%s", getCalls(), un1)
	}
	_ = sendCB(701, "l:un:2") // page 2 of 12 unassigned tickets -> cached!
	_ = sendCB(701, "l:my:1") // back to My Open -> cached!
	if getCalls() != 3 {
		t.Fatalf("expected filter switching back-and-forth within TTL to hit cache, got %d SDP calls", getCalls())
	}

	// 6. Strict per-user RBAC isolation: Bob's /start never sees Alice's cache
	bob1 := sendCmd(702, "/start")
	if getCalls() != 4 || !strings.Contains(bob1, "BobMy Ticket 1") || strings.Contains(bob1, "InitialMy") {
		t.Fatalf("expected isolated fetch for Bob, got calls=%d body=%s", getCalls(), bob1)
	}

	// 7. Explicit Refresh ("l:my:1:r") busts Alice's 'my' filter cache and picks up upstream changes, leaving 'un' cached
	sdpMu.Lock()
	aliceMyPrefix = "RefreshedMy"
	aliceUnPrefix = "ChangedUnUpstream"
	sdpMu.Unlock()

	// Normal tap before refresh still serves snapshot
	staleP1 := sendCB(701, "l:my:1")
	if getCalls() != 4 || !strings.Contains(staleP1, "InitialMy Ticket 1") {
		t.Fatalf("expected cached snapshot before Refresh, got calls=%d body=%s", getCalls(), staleP1)
	}

	refreshedP1 := sendCB(701, EncodeListRefreshCallback(sdp.FilterMyOpen, 1))
	if getCalls() != 5 || !strings.Contains(refreshedP1, "RefreshedMy Ticket 1") {
		t.Fatalf("expected explicit Refresh to refetch from SDP, got calls=%d body=%s", getCalls(), refreshedP1)
	}
	// 'un' filter was not refreshed yet -> still cached
	stillCachedUn := sendCB(701, "l:un:1")
	if getCalls() != 5 || !strings.Contains(stillCachedUn, "InitialUn Ticket 1") {
		t.Fatalf("expected Refresh on 'my' to leave 'un' cached, got calls=%d body=%s", getCalls(), stillCachedUn)
	}

	// 8. Action mutation hook (InvalidateListCache) clears all of Alice's filters
	_ = sendCB(701, EncodeActionCallback(ActionRouteTicketEdit, "1000", sdp.FilterMyOpen, 1))
	freshUn := sendCB(701, "l:un:1")
	if getCalls() != 6 || !strings.Contains(freshUn, "ChangedUnUpstream Ticket 1") {
		t.Fatalf("expected InvalidateListCache hook to bust Alice's cache, got calls=%d body=%s", getCalls(), freshUn)
	}

	// 9. TTL expiration triggers fresh SDP fetch automatically
	sdpMu.Lock()
	aliceUnPrefix = "AfterTTLUn"
	sdpMu.Unlock()
	now = now.Add(91 * time.Second)
	expiredUn := sendCB(701, "l:un:1")
	if getCalls() != 7 || !strings.Contains(expiredUn, "AfterTTLUn Ticket 1") {
		t.Fatalf("expected expired TTL to refetch from SDP, got calls=%d body=%s", getCalls(), expiredUn)
	}

	// 10. cache_ttl_seconds: 0 disables bucket caching completely (every tap hits SDP with row_count=perPage)
	noCacheCfg, err := config.ParseInstanceConfig([]byte(`{"features":{"ticket_list":{"cache_ttl_seconds":0}}}`))
	if err != nil {
		t.Fatalf("ParseInstanceConfig(cache_ttl_seconds=0): %v", err)
	}
	router.SetUIConfig(noCacheCfg.UIConfig())
	_ = sendCB(701, "l:my:1")
	_ = sendCB(701, "l:my:1")
	if getCalls() != 9 {
		t.Fatalf("expected 2 live SDP calls when cache_ttl_seconds=0, got total %d", getCalls())
	}
}
