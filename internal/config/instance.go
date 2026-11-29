package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/s2gamb/bot-go/internal/format"
	"github.com/s2gamb/bot-go/internal/sdp"
)

const maxStatusCodeBytes = 12

var defaultTaskLifecycleInternals = []string{
	"open",
	"in progress",
	"onhold",
	"resolved",
	"closed",
	"cancelled",
}

// InstanceConfig holds SupportCenter / ServiceDesk Plus instance-specific workflow,
// template, feature, flow, and screen layout configuration loaded from config.json.
// TicketStatuses and TaskStatuses are optional overrides on top of /api/v3/statuses sync.
type InstanceConfig struct {
	TicketStatuses []TicketStatusConfig      `json:"ticket_statuses,omitempty"`
	TaskStatuses   TaskStatusesConfig        `json:"task_statuses,omitempty"`
	Templates      map[string]TemplateConfig `json:"templates,omitempty"`
	Features       FeaturesConfig            `json:"features,omitempty"`
	Flows          FlowsConfig               `json:"flows,omitempty"`
	Layouts        LayoutsConfig             `json:"layouts,omitempty"`

	ui *UIConfig
}

// TicketStatusConfig defines an optional ticket status override or standalone entry in config.json.
type TicketStatusConfig struct {
	ID           string  `json:"id,omitempty"`
	Code         string  `json:"code,omitempty"`
	Name         string  `json:"name,omitempty"`
	InternalName string  `json:"internal_name,omitempty"`
	Emoji        *string `json:"emoji,omitempty"`
	Terminal     *bool   `json:"terminal,omitempty"`
	Selectable   *bool   `json:"selectable,omitempty"`
}

// TaskStatusesConfig defines optional task lifecycle status names and selectable options in config.json.
type TaskStatusesConfig struct {
	Initial   string                   `json:"initial,omitempty"`
	Completed string                   `json:"completed,omitempty"`
	Options   []TaskStatusOptionConfig `json:"options,omitempty"`
}

// TaskStatusOptionConfig defines a selectable task status option in config.json.
type TaskStatusOptionConfig struct {
	Code     string  `json:"code,omitempty"`
	Name     string  `json:"name"`
	Emoji    *string `json:"emoji,omitempty"`
	Terminal *bool   `json:"terminal,omitempty"`
}

// TemplateConfig defines template-specific detail view fields and optional layout override in config.json.
type TemplateConfig struct {
	Name               string                `json:"name,omitempty"`
	Fields             []TemplateFieldConfig `json:"fields,omitempty"`
	TicketDetailLayout [][]string            `json:"ticket_detail_layout,omitempty"`
}

// TemplateFieldConfig defines a request field to display on the ticket detail view
// when a ticket matches a specific template ID.
type TemplateFieldConfig struct {
	Field string `json:"field"`
	Label string `json:"label,omitempty"`
}

// LoadInstanceConfig reads, parses, and validates an InstanceConfig JSON file from path.
func LoadInstanceConfig(path string) (*InstanceConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %q: %w", path, err)
	}
	cfg, err := ParseInstanceConfig(data)
	if err != nil {
		return nil, fmt.Errorf("parse %q: %w", path, err)
	}
	return cfg, nil
}

// ParseInstanceConfig decodes and validates InstanceConfig JSON bytes.
func ParseInstanceConfig(data []byte) (*InstanceConfig, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	var raw InstanceConfig
	if err := dec.Decode(&raw); err != nil {
		return nil, err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected trailing JSON content after root object")
	}

	out := &InstanceConfig{}

	// 1. Validate and normalize optional ticket_statuses overrides/entries
	seenTicketIDs := make(map[string]struct{}, len(raw.TicketStatuses))
	seenTicketCodes := make(map[string]struct{}, len(raw.TicketStatuses))
	seenTicketNames := make(map[string]struct{}, len(raw.TicketStatuses))
	out.TicketStatuses = make([]TicketStatusConfig, 0, len(raw.TicketStatuses))

	for i, ts := range raw.TicketStatuses {
		id := strings.TrimSpace(ts.ID)
		code := strings.TrimSpace(ts.Code)
		name := strings.TrimSpace(ts.Name)
		internalName := strings.TrimSpace(ts.InternalName)
		emoji := cloneTrimmedStringPtr(ts.Emoji)

		if id == "" && name == "" && internalName == "" {
			return nil, fmt.Errorf("ticket_statuses[%d]: at least one of id, name, or internal_name is required", i)
		}
		if id != "" {
			if _, dup := seenTicketIDs[id]; dup {
				return nil, fmt.Errorf("ticket_statuses[%d]: duplicate status id %q", i, id)
			}
			seenTicketIDs[id] = struct{}{}
		}
		if code != "" {
			if strings.ContainsAny(code, ": \t\r\n") || len(code) > maxStatusCodeBytes {
				return nil, fmt.Errorf("ticket_statuses[%d]: invalid code %q (must be 1-%d bytes without ':' or whitespace)", i, code, maxStatusCodeBytes)
			}
			if _, dup := seenTicketCodes[code]; dup {
				return nil, fmt.Errorf("ticket_statuses[%d]: duplicate status code %q", i, code)
			}
			seenTicketCodes[code] = struct{}{}
		}
		if name != "" {
			lower := strings.ToLower(name)
			if _, dup := seenTicketNames[lower]; dup {
				return nil, fmt.Errorf("ticket_statuses[%d]: duplicate status name %q", i, name)
			}
			seenTicketNames[lower] = struct{}{}
		}

		out.TicketStatuses = append(out.TicketStatuses, TicketStatusConfig{
			ID:           id,
			Code:         code,
			Name:         name,
			InternalName: internalName,
			Emoji:        emoji,
			Terminal:     cloneBoolPtr(ts.Terminal),
			Selectable:   cloneBoolPtr(ts.Selectable),
		})
	}

	// 2. Validate and normalize optional task_statuses
	initial := strings.TrimSpace(raw.TaskStatuses.Initial)
	completed := strings.TrimSpace(raw.TaskStatuses.Completed)

	if raw.TaskStatuses.Options != nil && len(raw.TaskStatuses.Options) == 0 {
		return nil, errors.New("task_statuses.options must contain at least one status when specified")
	}

	seenTaskNames := make(map[string]struct{}, len(raw.TaskStatuses.Options))
	seenTaskCodes := make(map[string]struct{}, len(raw.TaskStatuses.Options))
	var options []TaskStatusOptionConfig
	if len(raw.TaskStatuses.Options) > 0 {
		options = make([]TaskStatusOptionConfig, 0, len(raw.TaskStatuses.Options))
	}

	// Reserve explicit codes first so auto-generated codes never collide with explicit ones.
	for i, opt := range raw.TaskStatuses.Options {
		code := strings.TrimSpace(opt.Code)
		if code == "" {
			continue
		}
		if strings.ContainsAny(code, ": \t\r\n") || len(code) > maxStatusCodeBytes {
			return nil, fmt.Errorf("task_statuses.options[%d]: invalid code %q (must be 1-%d bytes without ':' or whitespace)", i, code, maxStatusCodeBytes)
		}
		if _, dup := seenTaskCodes[code]; dup {
			return nil, fmt.Errorf("task_statuses.options[%d]: duplicate code %q", i, code)
		}
		seenTaskCodes[code] = struct{}{}
	}

	autoIdx := 0
	for i, opt := range raw.TaskStatuses.Options {
		name := strings.TrimSpace(opt.Name)
		if name == "" {
			return nil, fmt.Errorf("task_statuses.options[%d]: name is required", i)
		}
		lower := strings.ToLower(name)
		if _, dup := seenTaskNames[lower]; dup {
			return nil, fmt.Errorf("task_statuses.options[%d]: duplicate status name %q", i, name)
		}
		seenTaskNames[lower] = struct{}{}

		code := strings.TrimSpace(opt.Code)
		if code == "" {
			for {
				candidate := fmt.Sprintf("s%d", autoIdx)
				autoIdx++
				if _, exists := seenTaskCodes[candidate]; !exists {
					code = candidate
					seenTaskCodes[code] = struct{}{}
					break
				}
			}
		}

		options = append(options, TaskStatusOptionConfig{
			Code:     code,
			Name:     name,
			Emoji:    cloneTrimmedStringPtr(opt.Emoji),
			Terminal: cloneBoolPtr(opt.Terminal),
		})
	}

	out.TaskStatuses = TaskStatusesConfig{
		Initial:   initial,
		Completed: completed,
		Options:   options,
	}

	// 3. Validate and normalize templates
	if len(raw.Templates) > 0 {
		out.Templates = make(map[string]TemplateConfig, len(raw.Templates))
		for rawTID, tmpl := range raw.Templates {
			tid := strings.TrimSpace(rawTID)
			if tid == "" {
				return nil, errors.New("templates: template ID key must not be empty")
			}
			if _, dup := out.Templates[tid]; dup {
				return nil, fmt.Errorf("templates: duplicate template ID key %q", tid)
			}
			fields := make([]TemplateFieldConfig, 0, len(tmpl.Fields))
			for i, f := range tmpl.Fields {
				field := strings.TrimSpace(f.Field)
				if field == "" {
					return nil, fmt.Errorf("templates[%q].fields[%d]: field is required", tid, i)
				}
				label := strings.TrimSpace(f.Label)
				if label == "" {
					label = field
				}
				fields = append(fields, TemplateFieldConfig{
					Field: field,
					Label: label,
				})
			}
			out.Templates[tid] = TemplateConfig{
				Name:               strings.TrimSpace(tmpl.Name),
				Fields:             fields,
				TicketDetailLayout: cloneGrid(tmpl.TicketDetailLayout),
			}
		}
	}

	// 4. Validate and build UI configuration (features, flows, layouts, per-template layouts)
	uiCfg, err := validateAndBuildUIConfig(raw.Features, raw.Flows, raw.Layouts, out.Templates)
	if err != nil {
		return nil, err
	}
	out.Features = raw.Features
	out.Flows = raw.Flows
	out.Layouts = raw.Layouts
	out.ui = uiCfg

	return out, nil
}

// UIConfig returns the validated UI, feature, flow, and screen layout configuration.
func (ic *InstanceConfig) UIConfig() *UIConfig {
	if ic == nil || ic.ui == nil {
		return DefaultUIConfig()
	}
	return ic.ui
}

// StatusRegistry builds an sdp.StatusRegistry using only the entries in config.json (no synced statuses).
func (ic *InstanceConfig) StatusRegistry() *sdp.StatusRegistry {
	return ic.BuildStatusRegistry(nil)
}

// BuildStatusRegistry merges synced /api/v3/statuses records with optional config.json
// ticket_statuses and task_statuses overrides to produce a complete sdp.StatusRegistry.
func (ic *InstanceConfig) BuildStatusRegistry(synced []sdp.SyncedStatus) *sdp.StatusRegistry {
	merged := make([]sdp.TicketStatus, 0, len(synced))
	for _, s := range synced {
		id := strings.TrimSpace(s.ID)
		name := strings.TrimSpace(s.Name)
		if name == "" {
			continue
		}
		internalName := strings.TrimSpace(s.InternalName)
		inferredEmoji := sdp.InferStatusEmoji(internalName, s.Color, s.InProgress, s.StopTimer)
		merged = append(merged, sdp.TicketStatus{
			ID:           id,
			Code:         id,
			Name:         name,
			InternalName: internalName,
			Emoji:        inferredEmoji,
			NoEmoji:      inferredEmoji == "",
			Terminal:     !s.InProgress,
		})
	}

	var cfgTickets []TicketStatusConfig
	var cfgTasks TaskStatusesConfig
	if ic != nil {
		cfgTickets = ic.TicketStatuses
		cfgTasks = ic.TaskStatuses
	}

	for _, ov := range cfgTickets {
		idx := findMatchingTicketStatus(merged, ov)
		if idx >= 0 {
			if ov.ID != "" && merged[idx].ID == "" {
				merged[idx].ID = ov.ID
			}
			if ov.Code != "" {
				merged[idx].Code = ov.Code
			}
			if ov.Name != "" && (ov.ID != "" || ov.InternalName != "") {
				merged[idx].Name = ov.Name
			}
			if ov.InternalName != "" {
				merged[idx].InternalName = ov.InternalName
			}
			if ov.Emoji != nil {
				merged[idx].Emoji = *ov.Emoji
				merged[idx].NoEmoji = *ov.Emoji == ""
			}
			if ov.Terminal != nil {
				merged[idx].Terminal = *ov.Terminal
			}
			if ov.Selectable != nil {
				merged[idx].Selectable = cloneBoolPtr(ov.Selectable)
			}
			continue
		}

		name := ov.Name
		if name == "" {
			name = ov.InternalName
		}
		if name == "" {
			continue
		}
		term := false
		if ov.Terminal != nil {
			term = *ov.Terminal
		}
		var emoji string
		var noEmoji bool
		if ov.Emoji != nil {
			emoji = *ov.Emoji
			noEmoji = emoji == ""
		} else if ov.InternalName != "" {
			emoji = sdp.InferStatusEmoji(ov.InternalName, "", !term, false)
			noEmoji = emoji == ""
		} else {
			emoji = sdp.DefaultStatusEmoji
		}
		code := ov.Code
		if code == "" {
			code = ov.ID
		}
		merged = append(merged, sdp.TicketStatus{
			ID:           ov.ID,
			Code:         code,
			Name:         name,
			InternalName: ov.InternalName,
			Emoji:        emoji,
			NoEmoji:      noEmoji,
			Terminal:     term,
			Selectable:   cloneBoolPtr(ov.Selectable),
		})
	}

	byLowerName := make(map[string]sdp.TicketStatus, len(merged))
	byLowerInternal := make(map[string]sdp.TicketStatus, len(merged))
	for _, m := range merged {
		lower := strings.ToLower(m.Name)
		if _, exists := byLowerName[lower]; !exists {
			byLowerName[lower] = m
		}
		if m.InternalName != "" {
			intLower := strings.ToLower(m.InternalName)
			if _, exists := byLowerInternal[intLower]; !exists {
				byLowerInternal[intLower] = m
			}
		}
	}

	resolveTaskStatusName := func(raw string) string {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return ""
		}
		lower := strings.ToLower(trimmed)
		if m, ok := byLowerName[lower]; ok {
			return m.Name
		}
		if m, ok := byLowerInternal[lower]; ok {
			return m.Name
		}
		return trimmed
	}

	initial := resolveTaskStatusName(cfgTasks.Initial)
	if initial == "" {
		if m, ok := byLowerInternal["open"]; ok {
			initial = m.Name
		} else if m, ok := byLowerInternal["new"]; ok {
			initial = m.Name
		} else {
			for _, m := range merged {
				if !m.Terminal {
					initial = m.Name
					break
				}
			}
		}
	}

	completed := resolveTaskStatusName(cfgTasks.Completed)
	if completed == "" {
		if m, ok := byLowerInternal["resolved"]; ok {
			completed = m.Name
		} else if m, ok := byLowerInternal["completed"]; ok {
			completed = m.Name
		} else {
			for _, m := range merged {
				if m.Terminal && !strings.EqualFold(m.InternalName, "cancelled") && !strings.EqualFold(m.InternalName, "canceled") {
					completed = m.Name
					break
				}
			}
		}
	}

	var opts []sdp.TaskStatusOption
	if len(cfgTasks.Options) > 0 {
		opts = make([]sdp.TaskStatusOption, 0, len(cfgTasks.Options))
		for _, opt := range cfgTasks.Options {
			resolvedName := resolveTaskStatusName(opt.Name)
			lower := strings.ToLower(resolvedName)
			matched, hasMatch := byLowerName[lower]

			var emoji string
			var noEmoji bool
			if opt.Emoji != nil {
				emoji = *opt.Emoji
				noEmoji = emoji == ""
			} else if hasMatch {
				emoji = matched.Emoji
				noEmoji = matched.NoEmoji
			} else {
				emoji = sdp.DefaultStatusEmoji
			}

			term := false
			if opt.Terminal != nil {
				term = *opt.Terminal
			} else if hasMatch {
				term = matched.Terminal
			} else if completed != "" && strings.EqualFold(resolvedName, completed) {
				term = true
			}

			var id, internalName string
			if hasMatch {
				id = matched.ID
				internalName = matched.InternalName
			}

			opts = append(opts, sdp.TaskStatusOption{
				Code:         opt.Code,
				ID:           id,
				Name:         resolvedName,
				InternalName: internalName,
				Emoji:        emoji,
				NoEmoji:      noEmoji,
				Terminal:     term,
			})
		}
	} else if len(merged) > 0 {
		for _, internalKey := range defaultTaskLifecycleInternals {
			m, ok := byLowerInternal[internalKey]
			if !ok {
				continue
			}
			if m.Selectable != nil && !*m.Selectable {
				continue
			}
			opts = append(opts, sdp.TaskStatusOption{
				Code:         m.Code,
				ID:           m.ID,
				Name:         m.Name,
				InternalName: m.InternalName,
				Emoji:        m.Emoji,
				NoEmoji:      m.NoEmoji,
				Terminal:     m.Terminal,
			})
		}
		if len(opts) == 0 {
			for _, m := range merged {
				if m.Selectable != nil && !*m.Selectable {
					continue
				}
				opts = append(opts, sdp.TaskStatusOption{
					Code:         m.Code,
					ID:           m.ID,
					Name:         m.Name,
					InternalName: m.InternalName,
					Emoji:        m.Emoji,
					NoEmoji:      m.NoEmoji,
					Terminal:     m.Terminal,
				})
			}
		}
	}

	return sdp.NewStatusRegistry(merged, sdp.TaskStatusConfig{
		Initial:   initial,
		Completed: completed,
		Options:   opts,
	})
}

func findMatchingTicketStatus(list []sdp.TicketStatus, ov TicketStatusConfig) int {
	if ov.ID != "" {
		for i, m := range list {
			if m.ID == ov.ID {
				return i
			}
		}
	}
	if ov.InternalName != "" {
		for i, m := range list {
			if m.InternalName != "" && strings.EqualFold(m.InternalName, ov.InternalName) {
				return i
			}
		}
	}
	if ov.Name != "" {
		for i, m := range list {
			if strings.EqualFold(m.Name, ov.Name) || (m.InternalName != "" && strings.EqualFold(m.InternalName, ov.Name)) {
				return i
			}
		}
	}
	return -1
}

// TemplateFields builds the detail-view template field map from the parsed InstanceConfig.
func (ic *InstanceConfig) TemplateFields() map[string][]format.TemplateField {
	if ic == nil || len(ic.Templates) == 0 {
		return nil
	}
	out := make(map[string][]format.TemplateField, len(ic.Templates))
	for tid, tmpl := range ic.Templates {
		if len(tmpl.Fields) == 0 {
			continue
		}
		fields := make([]format.TemplateField, 0, len(tmpl.Fields))
		for _, f := range tmpl.Fields {
			fields = append(fields, format.TemplateField{
				Field: f.Field,
				Label: f.Label,
			})
		}
		out[tid] = fields
	}
	return out
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneTrimmedStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := strings.TrimSpace(*p)
	return &v
}
