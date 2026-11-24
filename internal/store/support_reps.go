package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// SupportRep represents an assignable SupportCenter Plus technician synced into SQLite.
type SupportRep struct {
	SDPTechnicianID string
	Name            string
	LoginName       string
}

// SupportRepStore persists and queries synced SupportCenter Plus support reps.
type SupportRepStore struct {
	db *sql.DB
}

// NewSupportRepStore creates a new SupportRepStore backed by db.
func NewSupportRepStore(db *sql.DB) *SupportRepStore {
	return &SupportRepStore{db: db}
}

// ReplaceAll atomically replaces all synced support reps in a single transaction.
func (s *SupportRepStore) ReplaceAll(ctx context.Context, reps []SupportRep) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin support_reps tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if _, err := tx.ExecContext(ctx, `DELETE FROM support_reps`); err != nil {
		return fmt.Errorf("store: clear support_reps: %w", err)
	}

	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO support_reps (sdp_technician_id, name, login_name, updated_at)
VALUES (?, ?, ?, CURRENT_TIMESTAMP)
ON CONFLICT(sdp_technician_id) DO UPDATE SET
    name       = excluded.name,
    login_name = excluded.login_name,
    updated_at = CURRENT_TIMESTAMP
`)
	if err != nil {
		return fmt.Errorf("store: prepare support_reps insert: %w", err)
	}
	defer func() {
		_ = stmt.Close()
	}()

	for _, r := range reps {
		id := strings.TrimSpace(r.SDPTechnicianID)
		login := strings.TrimSpace(r.LoginName)
		if id == "" || login == "" {
			continue
		}
		name := strings.TrimSpace(r.Name)
		if name == "" {
			name = login
		}
		if _, err := stmt.ExecContext(ctx, id, name, login); err != nil {
			return fmt.Errorf("store: insert support rep %s: %w", id, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit support_reps tx: %w", err)
	}
	return nil
}

// ListPage returns a 1-indexed alphabetical page of support reps and whether more pages exist.
func (s *SupportRepStore) ListPage(ctx context.Context, page, perPage int) ([]SupportRep, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, nil
	}
	if page < 1 {
		page = 1
	}
	if perPage < 1 {
		perPage = 8
	}

	offset := (page - 1) * perPage
	rows, err := s.db.QueryContext(ctx, `
SELECT sdp_technician_id, name, login_name
FROM support_reps
ORDER BY name COLLATE NOCASE ASC, sdp_technician_id ASC
LIMIT ? OFFSET ?
`, perPage+1, offset)
	if err != nil {
		return nil, false, fmt.Errorf("store: list support reps (page %d): %w", page, err)
	}
	defer func() {
		_ = rows.Close()
	}()

	reps := make([]SupportRep, 0, perPage)
	for rows.Next() {
		var r SupportRep
		if err := rows.Scan(&r.SDPTechnicianID, &r.Name, &r.LoginName); err != nil {
			return nil, false, fmt.Errorf("store: scan support rep: %w", err)
		}
		reps = append(reps, r)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("store: iterate support reps: %w", err)
	}

	hasMore := false
	if len(reps) > perPage {
		hasMore = true
		reps = reps[:perPage]
	}

	return reps, hasMore, nil
}
