package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// RequestStatus represents a SupportCenter / ServiceDesk Plus status synced from /api/v3/statuses into SQLite.
type RequestStatus struct {
	SDPStatusID  string
	Name         string
	InternalName string
	Description  string
	Color        string
	InProgress   bool
	StopTimer    bool
	Prominent    bool
}

// StatusStore persists and queries synced SupportCenter Plus request statuses in SQLite.
type StatusStore struct {
	db *sql.DB
}

// NewStatusStore creates a new StatusStore backed by db.
func NewStatusStore(db *sql.DB) *StatusStore {
	return &StatusStore{db: db}
}

// ReplaceAll atomically replaces all synced request statuses in a single transaction.
func (s *StatusStore) ReplaceAll(ctx context.Context, statuses []RequestStatus) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin request_statuses tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if _, err := tx.ExecContext(ctx, `DELETE FROM request_statuses`); err != nil {
		return fmt.Errorf("store: clear request_statuses: %w", err)
	}

	if len(statuses) > 0 {
		stmt, err := tx.PrepareContext(ctx, `
INSERT INTO request_statuses (
    sdp_status_id, name, internal_name, description, color, in_progress, stop_timer, prominent, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
ON CONFLICT(sdp_status_id) DO UPDATE SET
    name          = excluded.name,
    internal_name = excluded.internal_name,
    description   = excluded.description,
    color         = excluded.color,
    in_progress   = excluded.in_progress,
    stop_timer    = excluded.stop_timer,
    prominent     = excluded.prominent,
    updated_at    = CURRENT_TIMESTAMP
`)
		if err != nil {
			return fmt.Errorf("store: prepare request_statuses insert: %w", err)
		}
		defer func() {
			_ = stmt.Close()
		}()

		for _, st := range statuses {
			id := strings.TrimSpace(st.SDPStatusID)
			name := strings.TrimSpace(st.Name)
			if id == "" || name == "" {
				continue
			}
			if _, err := stmt.ExecContext(
				ctx,
				id,
				name,
				strings.TrimSpace(st.InternalName),
				strings.TrimSpace(st.Description),
				strings.TrimSpace(st.Color),
				boolToInt(st.InProgress),
				boolToInt(st.StopTimer),
				boolToInt(st.Prominent),
			); err != nil {
				return fmt.Errorf("store: insert request status %s: %w", id, err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit request_statuses tx: %w", err)
	}
	return nil
}

// ListAll returns all synced request statuses ordered deterministically by numeric/string status ID.
func (s *StatusStore) ListAll(ctx context.Context) ([]RequestStatus, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}

	rows, err := s.db.QueryContext(ctx, `
SELECT sdp_status_id, name, internal_name, description, color, in_progress, stop_timer, prominent
FROM request_statuses
ORDER BY CAST(sdp_status_id AS INTEGER) ASC, sdp_status_id ASC
`)
	if err != nil {
		return nil, fmt.Errorf("store: list request statuses: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	var out []RequestStatus
	for rows.Next() {
		var (
			st        RequestStatus
			inProg    int
			stopTimer int
			prominent int
		)
		if err := rows.Scan(
			&st.SDPStatusID,
			&st.Name,
			&st.InternalName,
			&st.Description,
			&st.Color,
			&inProg,
			&stopTimer,
			&prominent,
		); err != nil {
			return nil, fmt.Errorf("store: scan request status: %w", err)
		}
		st.InProgress = inProg != 0
		st.StopTimer = stopTimer != 0
		st.Prominent = prominent != 0
		out = append(out, st)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate request statuses: %w", err)
	}
	return out, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
