package store

import (
	"context"
	"testing"
)

func TestSupportRepStore_ReplaceAllAndPagination(t *testing.T) {
	ctx := context.Background()
	db, err := OpenSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite failed: %v", err)
	}
	defer db.Close()

	st := NewSupportRepStore(db)

	// Empty table returns empty slice, hasMore=false
	reps, hasMore, err := st.ListPage(ctx, 1, 2)
	if err != nil {
		t.Fatalf("ListPage(empty) failed: %v", err)
	}
	if len(reps) != 0 || hasMore {
		t.Fatalf("expected empty page, got len=%d hasMore=%v", len(reps), hasMore)
	}

	// ReplaceAll filters empty login_name and sorts alphabetically
	seed := []SupportRep{
		{SDPTechnicianID: "3", Name: "Charlie Tech", LoginName: "charlie"},
		{SDPTechnicianID: "1", Name: "alice Tech", LoginName: "alice"},
		{SDPTechnicianID: "2", Name: "Bob Tech", LoginName: "bob"},
		{SDPTechnicianID: "4", Name: "No Login", LoginName: "   "},
	}
	if err := st.ReplaceAll(ctx, seed); err != nil {
		t.Fatalf("ReplaceAll failed: %v", err)
	}

	p1, more1, err := st.ListPage(ctx, 1, 2)
	if err != nil {
		t.Fatalf("ListPage(1) failed: %v", err)
	}
	if !more1 || len(p1) != 2 || p1[0].SDPTechnicianID != "1" || p1[1].SDPTechnicianID != "2" {
		t.Fatalf("unexpected page 1: %+v hasMore=%v", p1, more1)
	}

	p2, more2, err := st.ListPage(ctx, 2, 2)
	if err != nil {
		t.Fatalf("ListPage(2) failed: %v", err)
	}
	if more2 || len(p2) != 1 || p2[0].SDPTechnicianID != "3" {
		t.Fatalf("unexpected page 2: %+v hasMore=%v", p2, more2)
	}

	// Atomic replacement removes old entries
	if err := st.ReplaceAll(ctx, []SupportRep{
		{SDPTechnicianID: "9", Name: "Zoe Tech", LoginName: "zoe"},
	}); err != nil {
		t.Fatalf("second ReplaceAll failed: %v", err)
	}
	p3, more3, err := st.ListPage(ctx, 1, 8)
	if err != nil {
		t.Fatalf("ListPage after replace failed: %v", err)
	}
	if more3 || len(p3) != 1 || p3[0].SDPTechnicianID != "9" {
		t.Fatalf("unexpected rows after replace: %+v hasMore=%v", p3, more3)
	}
}
