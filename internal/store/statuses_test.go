package store

import (
	"context"
	"testing"
)

func TestStatusStore_ReplaceAllAndListAll(t *testing.T) {
	ctx := context.Background()
	db, err := OpenSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite failed: %v", err)
	}
	defer db.Close()

	st := NewStatusStore(db)

	empty, err := st.ListAll(ctx)
	if err != nil || len(empty) != 0 {
		t.Fatalf("expected empty statuses, got %+v err=%v", empty, err)
	}

	seed := []RequestStatus{
		{SDPStatusID: "301", Name: "Запрос разработчикам", InternalName: "Запрос разработчикам", Color: "#9999ff", InProgress: true, StopTimer: true},
		{SDPStatusID: "2", Name: "Открыта", InternalName: "Open", Color: "#ff6633", InProgress: true, Prominent: true},
		{SDPStatusID: "4", Name: "Выполнена", InternalName: "Resolved", Color: "#00ff66", InProgress: false, StopTimer: true, Prominent: true},
		{SDPStatusID: " ", Name: "Invalid"},
	}
	if err := st.ReplaceAll(ctx, seed); err != nil {
		t.Fatalf("ReplaceAll failed: %v", err)
	}

	got, err := st.ListAll(ctx)
	if err != nil {
		t.Fatalf("ListAll failed: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 valid statuses, got %+v", got)
	}
	if got[0].SDPStatusID != "2" || got[1].SDPStatusID != "4" || got[2].SDPStatusID != "301" {
		t.Fatalf("expected numeric ID ordering [2, 4, 301], got %+v", got)
	}
	if !got[0].InProgress || got[1].InProgress || !got[2].StopTimer {
		t.Fatalf("unexpected boolean flags: %+v", got)
	}

	if err := st.ReplaceAll(ctx, []RequestStatus{
		{SDPStatusID: "1", Name: "Закрыта", InternalName: "Closed", InProgress: false, Prominent: true},
	}); err != nil {
		t.Fatalf("second ReplaceAll failed: %v", err)
	}
	got2, err := st.ListAll(ctx)
	if err != nil || len(got2) != 1 || got2[0].SDPStatusID != "1" {
		t.Fatalf("expected atomic replace to leave 1 row, got %+v err=%v", got2, err)
	}
}
