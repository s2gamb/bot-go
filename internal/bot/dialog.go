package bot

import (
	"sync"
	"time"

	"github.com/s2gamb/bot-go/internal/sdp"
)

const defaultDialogTTL = 10 * time.Minute

// PendingDialog holds ephemeral in-memory state for a technician currently
// expected to reply with a text message (e.g., entering a new task title).
type PendingDialog struct {
	ActionID      string
	Step          string
	TicketID      string
	TaskID        string
	Filter        sdp.FilterKind
	Page          int
	TaskPage      int
	RefKind       sdp.TimelineKind
	RefID         string
	Public        bool
	Draft         string
	ReplyTo       []string
	ReplyCC       []string
	ReplySubject  string
	ChatID        int64
	EditMessageID int
	ExpiresAt     time.Time
}

// DialogManager stores active per-user text-input dialogs in memory with a TTL.
type DialogManager struct {
	mu      sync.Mutex
	dialogs map[int64]*PendingDialog
	ttl     time.Duration
	now     func() time.Time
}

// NewDialogManager creates a DialogManager with the given TTL (defaults to 10 minutes if <= 0).
func NewDialogManager(ttl time.Duration) *DialogManager {
	if ttl <= 0 {
		ttl = defaultDialogTTL
	}
	return &DialogManager{
		dialogs: make(map[int64]*PendingDialog),
		ttl:     ttl,
		now:     time.Now,
	}
}

// Set stores or replaces the active dialog for userID and sets its expiration timestamp.
func (m *DialogManager) Set(userID int64, dlg *PendingDialog) {
	if m == nil || dlg == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	cp := *dlg
	cp.ExpiresAt = m.now().Add(m.ttl)
	m.dialogs[userID] = &cp
}

// Get returns the active non-expired dialog for userID, removing it if expired.
func (m *DialogManager) Get(userID int64) (*PendingDialog, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	dlg, ok := m.dialogs[userID]
	if !ok || dlg == nil {
		return nil, false
	}
	if !dlg.ExpiresAt.IsZero() && m.now().After(dlg.ExpiresAt) {
		delete(m.dialogs, userID)
		return nil, false
	}
	cp := *dlg
	return &cp, true
}

// Clear removes any active dialog for userID and returns the cleared dialog if one existed.
func (m *DialogManager) Clear(userID int64) (*PendingDialog, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	dlg, ok := m.dialogs[userID]
	delete(m.dialogs, userID)
	if !ok || dlg == nil {
		return nil, false
	}
	if !dlg.ExpiresAt.IsZero() && m.now().After(dlg.ExpiresAt) {
		return nil, false
	}
	cp := *dlg
	return &cp, true
}
