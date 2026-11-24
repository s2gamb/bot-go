package bot

import (
	"testing"
	"time"

	"github.com/s2gamb/bot-go/internal/sdp"
)

func TestDialogManager_LifecycleAndTTL(t *testing.T) {
	current := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	dm := NewDialogManager(10 * time.Minute)
	dm.now = func() time.Time { return current }

	if _, ok := dm.Get(777); ok {
		t.Fatal("expected no dialog initially")
	}

	dm.Set(777, &PendingDialog{
		ActionID:      "tsk",
		Step:          "add_title",
		TicketID:      "606",
		Filter:        sdp.FilterMyOpen,
		Page:          1,
		TaskPage:      1,
		ChatID:        777,
		EditMessageID: 10,
	})

	got, ok := dm.Get(777)
	if !ok || got.TicketID != "606" || got.Step != "add_title" {
		t.Fatalf("unexpected dialog from Get: %+v ok=%v", got, ok)
	}

	// Overwrite dialog
	dm.Set(777, &PendingDialog{
		ActionID: "tsk",
		Step:     "add_title",
		TicketID: "707",
	})
	got, ok = dm.Get(777)
	if !ok || got.TicketID != "707" {
		t.Fatalf("expected overwritten dialog for #707, got %+v ok=%v", got, ok)
	}

	// Advance past TTL -> expires
	current = current.Add(11 * time.Minute)
	if _, ok := dm.Get(777); ok {
		t.Fatal("expected dialog to expire after TTL")
	}

	// Set again and Clear
	dm.Set(777, &PendingDialog{ActionID: "tsk", TicketID: "808"})
	cleared, existed := dm.Clear(777)
	if !existed || cleared.TicketID != "808" {
		t.Fatalf("expected Clear to return #808, got %+v existed=%v", cleared, existed)
	}
	if _, ok := dm.Get(777); ok {
		t.Fatal("expected no dialog after Clear")
	}
}
