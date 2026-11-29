package sdp

import (
	"fmt"
	"strconv"
	"strings"
)

// DefaultStatusEmoji is displayed when a status has no configured or inferred emoji.
const DefaultStatusEmoji = "⚪"

// SyncedStatus represents a non-deleted request status fetched from /api/v3/statuses.
type SyncedStatus struct {
	ID           string
	Name         string
	InternalName string
	Description  string
	Color        string
	InProgress   bool
	StopTimer    bool
	Prominent    bool
}

// TicketStatus defines a configured or synced ticket status in SupportCenter / ServiceDesk Plus.
type TicketStatus struct {
	ID           string
	Code         string
	Name         string
	InternalName string
	Emoji        string
	NoEmoji      bool
	Terminal     bool
	Selectable   *bool
}

// StatusOption defines a selectable status option and its compact callback code.
type StatusOption struct {
	Code         string
	ID           string
	Name         string
	InternalName string
	Emoji        string
	NoEmoji      bool
	Terminal     bool
}

// TaskStatusOption is an alias for StatusOption used by task status pickers.
type TaskStatusOption = StatusOption

// TaskStatusConfig defines task lifecycle statuses and selectable status picker options.
type TaskStatusConfig struct {
	Initial   string
	Completed string
	Options   []TaskStatusOption
}

// StatusRegistry holds instance-specific ticket and task status definitions built from
// synced /api/v3/statuses records and optional config.json overrides.
type StatusRegistry struct {
	tickets          []TicketStatus
	ticketByLower    map[string]TicketStatus
	ticketByInternal map[string]TicketStatus
	ticketOptions    []StatusOption
	ticketByCode     map[string]StatusOption
	excludedOpen     []string
	taskInitial      string
	taskCompleted    string
	taskOptions      []TaskStatusOption
	taskByLower      map[string]TaskStatusOption
	taskByCode       map[string]TaskStatusOption
}

// InferStatusEmoji derives a sensible default status emoji from SDP's language-independent
// internal_name, timer/progress flags, or hex color.
func InferStatusEmoji(internalName, color string, inProgress, stopTimer bool) string {
	switch strings.ToLower(strings.TrimSpace(internalName)) {
	case "open", "new":
		return "🔴"
	case "assigned":
		return "🟠"
	case "in progress", "in_progress", "working":
		return "🔥"
	case "onhold", "on hold", "on_hold":
		return ""
	case "resolved", "completed":
		return "⚪"
	case "closed":
		return "⚫"
	case "cancelled", "canceled", "rejected":
		return "❌"
	}

	if !inProgress {
		return "⚫"
	}
	if stopTimer {
		return "⏳"
	}
	if emoji, ok := emojiFromHexColor(color); ok {
		return emoji
	}
	return DefaultStatusEmoji
}

func emojiFromHexColor(hexStr string) (string, bool) {
	c := strings.TrimPrefix(strings.TrimSpace(hexStr), "#")
	if len(c) != 6 {
		return "", false
	}
	rgb, err := strconv.ParseUint(c, 16, 32)
	if err != nil {
		return "", false
	}
	r := int((rgb >> 16) & 0xff)
	g := int((rgb >> 8) & 0xff)
	b := int(rgb & 0xff)

	maxC := max(r, max(g, b))
	minC := min(r, min(g, b))
	if maxC < 60 {
		return "⚫", true
	}
	if maxC-minC < 25 {
		return DefaultStatusEmoji, true
	}

	switch {
	case r >= g && g >= b && r-g < 50:
		return "🟡", true
	case r >= g && r > b:
		if g > 90 && b < 80 {
			return "🟠", true
		}
		return "🔴", true
	case g > r && g >= b:
		return "🟢", true
	case b >= r && r > g+30:
		return "🟣", true
	case b > r && b >= g:
		return "🔵", true
	default:
		return DefaultStatusEmoji, true
	}
}

// NewStatusRegistry constructs a deduplicated StatusRegistry from ticket and task statuses.
func NewStatusRegistry(tickets []TicketStatus, tasks TaskStatusConfig) *StatusRegistry {
	reg := &StatusRegistry{
		tickets:          make([]TicketStatus, 0, len(tickets)),
		ticketByLower:    make(map[string]TicketStatus, len(tickets)),
		ticketByInternal: make(map[string]TicketStatus, len(tickets)),
		ticketOptions:    make([]StatusOption, 0, len(tickets)),
		ticketByCode:     make(map[string]StatusOption, len(tickets)),
		taskInitial:      strings.TrimSpace(tasks.Initial),
		taskCompleted:    strings.TrimSpace(tasks.Completed),
		taskOptions:      make([]TaskStatusOption, 0, len(tasks.Options)),
		taskByLower:      make(map[string]TaskStatusOption, len(tasks.Options)),
		taskByCode:       make(map[string]TaskStatusOption, len(tasks.Options)),
	}

	usedTicketCodes := make(map[string]struct{}, len(tickets))
	for _, ts := range tickets {
		code := strings.TrimSpace(ts.Code)
		if code == "" {
			code = strings.TrimSpace(ts.ID)
		}
		if code != "" && len(code) <= 12 && !strings.ContainsAny(code, ": \t\r\n") {
			usedTicketCodes[code] = struct{}{}
		}
	}

	autoTicketIdx := 0
	for _, ts := range tickets {
		name := strings.TrimSpace(ts.Name)
		if name == "" {
			continue
		}
		lower := strings.ToLower(name)
		if _, dup := reg.ticketByLower[lower]; dup {
			continue
		}

		id := strings.TrimSpace(ts.ID)
		internalName := strings.TrimSpace(ts.InternalName)
		code := strings.TrimSpace(ts.Code)
		if code == "" && id != "" && len(id) <= 12 && !strings.ContainsAny(id, ": \t\r\n") {
			code = id
		}
		if code == "" || len(code) > 12 || strings.ContainsAny(code, ": \t\r\n") {
			for {
				candidate := fmt.Sprintf("t%d", autoTicketIdx)
				autoTicketIdx++
				if _, exists := usedTicketCodes[candidate]; !exists {
					code = candidate
					usedTicketCodes[code] = struct{}{}
					break
				}
			}
		} else {
			usedTicketCodes[code] = struct{}{}
		}

		emoji := strings.TrimSpace(ts.Emoji)
		noEmoji := ts.NoEmoji
		if noEmoji {
			emoji = ""
		} else if emoji == "" {
			emoji = DefaultStatusEmoji
		}

		selectable := true
		if ts.Selectable != nil {
			selectable = *ts.Selectable
		}
		selCopy := selectable

		normalized := TicketStatus{
			ID:           id,
			Code:         code,
			Name:         name,
			InternalName: internalName,
			Emoji:        emoji,
			NoEmoji:      noEmoji,
			Terminal:     ts.Terminal,
			Selectable:   &selCopy,
		}
		reg.tickets = append(reg.tickets, normalized)
		reg.ticketByLower[lower] = normalized
		if internalName != "" {
			intLower := strings.ToLower(internalName)
			if _, exists := reg.ticketByInternal[intLower]; !exists {
				reg.ticketByInternal[intLower] = normalized
			}
		}
		if normalized.Terminal {
			reg.excludedOpen = append(reg.excludedOpen, name)
		}
		if selectable {
			opt := StatusOption{
				Code:         code,
				ID:           id,
				Name:         name,
				InternalName: internalName,
				Emoji:        emoji,
				NoEmoji:      noEmoji,
				Terminal:     normalized.Terminal,
			}
			reg.ticketOptions = append(reg.ticketOptions, opt)
			reg.ticketByCode[code] = opt
		}
	}

	usedTaskCodes := make(map[string]struct{}, len(tasks.Options))
	for _, opt := range tasks.Options {
		code := strings.TrimSpace(opt.Code)
		if code == "" {
			code = strings.TrimSpace(opt.ID)
		}
		if code != "" && len(code) <= 12 && !strings.ContainsAny(code, ": \t\r\n") {
			usedTaskCodes[code] = struct{}{}
		}
	}

	autoTaskIdx := 0
	for _, opt := range tasks.Options {
		name := strings.TrimSpace(opt.Name)
		if name == "" {
			continue
		}
		lower := strings.ToLower(name)
		if _, dup := reg.taskByLower[lower]; dup {
			continue
		}

		id := strings.TrimSpace(opt.ID)
		code := strings.TrimSpace(opt.Code)
		if code == "" && id != "" && len(id) <= 12 && !strings.ContainsAny(id, ": \t\r\n") {
			code = id
		}
		if code == "" || len(code) > 12 || strings.ContainsAny(code, ": \t\r\n") {
			for {
				candidate := fmt.Sprintf("s%d", autoTaskIdx)
				autoTaskIdx++
				if _, exists := usedTaskCodes[candidate]; !exists {
					code = candidate
					usedTaskCodes[code] = struct{}{}
					break
				}
			}
		} else {
			if _, dupCode := reg.taskByCode[code]; dupCode {
				for {
					candidate := fmt.Sprintf("s%d", autoTaskIdx)
					autoTaskIdx++
					if _, exists := usedTaskCodes[candidate]; !exists {
						code = candidate
						usedTaskCodes[code] = struct{}{}
						break
					}
				}
			} else {
				usedTaskCodes[code] = struct{}{}
			}
		}

		emoji := strings.TrimSpace(opt.Emoji)
		noEmoji := opt.NoEmoji
		if noEmoji {
			emoji = ""
		} else if emoji == "" {
			if ts, ok := reg.ticketByLower[lower]; ok {
				emoji = ts.Emoji
				noEmoji = ts.NoEmoji
			} else {
				emoji = DefaultStatusEmoji
			}
		}
		normalized := TaskStatusOption{
			Code:         code,
			ID:           id,
			Name:         name,
			InternalName: strings.TrimSpace(opt.InternalName),
			Emoji:        emoji,
			NoEmoji:      noEmoji,
			Terminal:     opt.Terminal,
		}
		reg.taskOptions = append(reg.taskOptions, normalized)
		reg.taskByLower[lower] = normalized
		reg.taskByCode[code] = normalized
	}

	return reg
}

// ExcludedOpenTicketStatuses returns ticket status names marked as terminal,
// which are excluded from open-ticket list filters.
func (r *StatusRegistry) ExcludedOpenTicketStatuses() []string {
	if r == nil || len(r.excludedOpen) == 0 {
		return nil
	}
	out := make([]string, len(r.excludedOpen))
	copy(out, r.excludedOpen)
	return out
}

// FindTicketStatus looks up a configured/synced ticket status by localized name or internal_name.
func (r *StatusRegistry) FindTicketStatus(nameOrInternal string) (TicketStatus, bool) {
	if r == nil {
		return TicketStatus{}, false
	}
	key := strings.ToLower(strings.TrimSpace(nameOrInternal))
	if key == "" {
		return TicketStatus{}, false
	}
	if ts, ok := r.ticketByLower[key]; ok {
		return ts, true
	}
	if ts, ok := r.ticketByInternal[key]; ok {
		return ts, true
	}
	return TicketStatus{}, false
}

// TicketOptions returns the ordered list of selectable ticket status options (for v2 status pickers).
func (r *StatusRegistry) TicketOptions() []StatusOption {
	if r == nil || len(r.ticketOptions) == 0 {
		return nil
	}
	out := make([]StatusOption, len(r.ticketOptions))
	copy(out, r.ticketOptions)
	return out
}

// ResolveTicketCode resolves a compact callback status code to its configured Ticket StatusOption.
func (r *StatusRegistry) ResolveTicketCode(code string) (StatusOption, bool) {
	if r == nil {
		return StatusOption{}, false
	}
	opt, ok := r.ticketByCode[strings.TrimSpace(code)]
	return opt, ok
}

// TicketEmoji returns the configured emoji for a ticket status name, falling back to internal_name, task statuses, or DefaultStatusEmoji.
func (r *StatusRegistry) TicketEmoji(statusName string) string {
	if r == nil {
		return DefaultStatusEmoji
	}
	key := strings.ToLower(strings.TrimSpace(statusName))
	if key == "" {
		return DefaultStatusEmoji
	}
	if ts, ok := r.ticketByLower[key]; ok {
		return ts.Emoji
	}
	if ts, ok := r.ticketByInternal[key]; ok {
		return ts.Emoji
	}
	if opt, ok := r.taskByLower[key]; ok {
		return opt.Emoji
	}
	return DefaultStatusEmoji
}

// TaskEmoji returns the configured emoji for a task status name, falling back to ticket statuses or DefaultStatusEmoji.
func (r *StatusRegistry) TaskEmoji(statusName string) string {
	if r == nil {
		return DefaultStatusEmoji
	}
	key := strings.ToLower(strings.TrimSpace(statusName))
	if key == "" {
		return DefaultStatusEmoji
	}
	if opt, ok := r.taskByLower[key]; ok {
		return opt.Emoji
	}
	if ts, ok := r.ticketByLower[key]; ok {
		return ts.Emoji
	}
	if ts, ok := r.ticketByInternal[key]; ok {
		return ts.Emoji
	}
	return DefaultStatusEmoji
}

// TaskInitialStatus returns the status name assigned to newly created tasks.
func (r *StatusRegistry) TaskInitialStatus() string {
	if r == nil {
		return ""
	}
	return r.taskInitial
}

// TaskCompletedStatus returns the status name used when marking a task as done.
func (r *StatusRegistry) TaskCompletedStatus() string {
	if r == nil {
		return ""
	}
	return r.taskCompleted
}

// TaskOptions returns the ordered list of selectable task status options.
func (r *StatusRegistry) TaskOptions() []TaskStatusOption {
	if r == nil || len(r.taskOptions) == 0 {
		return nil
	}
	out := make([]TaskStatusOption, len(r.taskOptions))
	copy(out, r.taskOptions)
	return out
}

// ResolveTaskCode resolves a compact callback status code to its configured TaskStatusOption.
func (r *StatusRegistry) ResolveTaskCode(code string) (TaskStatusOption, bool) {
	if r == nil {
		return TaskStatusOption{}, false
	}
	opt, ok := r.taskByCode[strings.TrimSpace(code)]
	return opt, ok
}

// IsTaskTerminal reports whether statusName represents a terminal/completed task status.
func (r *StatusRegistry) IsTaskTerminal(statusName string) bool {
	if r == nil {
		return false
	}
	trimmed := strings.TrimSpace(statusName)
	if trimmed == "" {
		return false
	}
	if r.taskCompleted != "" && strings.EqualFold(trimmed, r.taskCompleted) {
		return true
	}
	if opt, ok := r.taskByLower[strings.ToLower(trimmed)]; ok {
		return opt.Terminal
	}
	return false
}
