package config

import (
	"fmt"
	"strings"
	"time"

	"github.com/s2gamb/bot-go/internal/sdp"
)

// Default ticket list bucket caching parameters.
const (
	DefaultListBucketPages     = 8
	DefaultListCacheTTLSeconds = 90
	maxListBucketPages         = 100
	maxListCacheTTLSeconds     = 3600
)

// Canonical screen identifiers used in config.json "layouts".
const (
	ScreenTicketList       = "ticket_list"
	ScreenTicketDetail     = "ticket_detail"
	ScreenTicketEdit       = "ticket_edit" // v2
	ScreenTaskList         = "task_list"
	ScreenTaskDetail       = "task_detail"
	ScreenTaskEdit         = "task_edit"
	ScreenAttachmentList   = "attachment_list"
	ScreenNoteList         = "note_list"
	ScreenNoteDetail       = "note_detail"
	ScreenResolutionDetail = "resolution_detail" // v2
)

// Canonical action identifiers used in config.json "layouts".
const (
	ActionAddTicket   = "add_ticket"
	ActionAssignMe    = "assign_me"
	ActionEdit        = "edit"
	ActionStatus      = "status"
	ActionTechnician  = "technician"
	ActionTasks       = "tasks"
	ActionAttachments = "attachments"
	ActionDownloadAll = "download_all"
	ActionNotes       = "notes"
	ActionResolution  = "resolution"
	ActionAdd         = "add"
	ActionMarkDone    = "mark_done"
	ActionOwner       = "owner"
	ActionDescription = "description"
	ActionDelete      = "delete"
	ActionAddNote     = "add_note"
	ActionReply       = "reply"
	ActionResolve     = "resolve"

	// Shared footer / navigation label keys
	LabelKeyFilter  = "filter"
	LabelKeyRefresh = "refresh"
	LabelKeyBack    = "back"
	LabelKeyCancel  = "cancel"
	LabelKeyClose   = "close"
)

// Canonical workflow option values in config.json "flows".
const (
	AfterCreateTaskDetail = "task_detail"
	AfterCreateTaskList   = "task_list"

	NoteVisibilityPrivate = "private"
	NoteVisibilityPublic  = "public"
)

var allowedScreenActions = map[string]map[string]struct{}{
	ScreenTicketList: {
		ActionAddTicket: {},
	},
	ScreenTicketDetail: {
		ActionAssignMe:    {},
		ActionEdit:        {},
		ActionStatus:      {},
		ActionTechnician:  {},
		ActionTasks:       {},
		ActionAttachments: {},
		ActionNotes:       {},
		ActionResolution:  {},
	},
	ScreenTicketEdit: {
		ActionStatus:     {},
		ActionTechnician: {},
	},
	ScreenTaskList: {
		ActionAdd: {},
	},
	ScreenTaskDetail: {
		ActionMarkDone:    {},
		ActionAttachments: {},
		ActionEdit:        {},
		ActionStatus:      {},
		ActionOwner:       {},
		ActionDescription: {},
		ActionDelete:      {},
	},
	ScreenTaskEdit: {
		ActionOwner:       {},
		ActionStatus:      {},
		ActionDescription: {},
		ActionDelete:      {},
	},
	ScreenAttachmentList: {
		ActionDownloadAll: {},
	},
	ScreenNoteList: {
		ActionAddNote: {},
		ActionReply:   {},
	},
	ScreenNoteDetail: {
		ActionAttachments: {},
		ActionReply:       {},
	},
	ScreenResolutionDetail: {
		ActionAttachments: {},
		ActionEdit:        {},
		ActionResolve:     {},
	},
}

// FeaturesConfig holds optional JSON feature flags per module in config.json.
type FeaturesConfig struct {
	TicketList   *TicketListFeaturesConfig   `json:"ticket_list,omitempty"`
	TicketCreate *TicketCreateFeaturesConfig `json:"ticket_create,omitempty"`
	TicketEdit   *TicketEditFeaturesConfig   `json:"ticket_edit,omitempty"`
	Tasks        *TasksFeaturesConfig        `json:"tasks,omitempty"`
	Attachments  *AttachmentsFeaturesConfig  `json:"attachments,omitempty"`
	Notes        *NotesFeaturesConfig        `json:"notes,omitempty"`
	Resolution   *ResolutionFeaturesConfig   `json:"resolution,omitempty"`
}

// TicketListFeaturesConfig configures enabled list filters, the default filter, and bucket session caching.
type TicketListFeaturesConfig struct {
	Filters         []string `json:"filters,omitempty"`
	DefaultFilter   string   `json:"default_filter,omitempty"`
	BucketPages     *int     `json:"bucket_pages,omitempty"`
	CacheTTLSeconds *int     `json:"cache_ttl_seconds,omitempty"`
}

// TicketCreateFeaturesConfig configures the v2 Create Ticket module.
type TicketCreateFeaturesConfig struct {
	Enabled *bool `json:"enabled,omitempty"`
}

// TicketEditFeaturesConfig configures the v2 Ticket Quick Actions & Edit module.
type TicketEditFeaturesConfig struct {
	Enabled        *bool `json:"enabled,omitempty"`
	AssignMe       *bool `json:"assign_me,omitempty"`
	EditStatus     *bool `json:"edit_status,omitempty"`
	EditTechnician *bool `json:"edit_technician,omitempty"`
}

// TasksFeaturesConfig configures granular capabilities of the Tasks module.
type TasksFeaturesConfig struct {
	Enabled         *bool `json:"enabled,omitempty"`
	Create          *bool `json:"create,omitempty"`
	MarkDone        *bool `json:"mark_done,omitempty"`
	EditStatus      *bool `json:"edit_status,omitempty"`
	EditOwner       *bool `json:"edit_owner,omitempty"`
	EditDescription *bool `json:"edit_description,omitempty"`
	Delete          *bool `json:"delete,omitempty"`
}

// AttachmentsFeaturesConfig configures attachment and inline image downloads across screens.
type AttachmentsFeaturesConfig struct {
	Enabled *bool `json:"enabled,omitempty"`
}

// NotesFeaturesConfig configures the v2 Notes & Conversations module.
type NotesFeaturesConfig struct {
	Enabled *bool `json:"enabled,omitempty"`
	AddNote *bool `json:"add_note,omitempty"`
	Reply   *bool `json:"reply,omitempty"`
}

// ResolutionFeaturesConfig configures the v2 Resolution module.
type ResolutionFeaturesConfig struct {
	Enabled *bool `json:"enabled,omitempty"`
	Edit    *bool `json:"edit,omitempty"`
}

// FlowsConfig holds optional workflow behavior rules in config.json.
type FlowsConfig struct {
	Tasks      *TaskFlowsConfig       `json:"tasks,omitempty"`
	TicketEdit *TicketEditFlowsConfig `json:"ticket_edit,omitempty"`
	Notes      *NotesFlowsConfig      `json:"notes,omitempty"`
	Resolution *ResolutionFlowsConfig `json:"resolution,omitempty"`
}

// TaskFlowsConfig configures multi-step behavior in the Tasks module.
type TaskFlowsConfig struct {
	MarkDoneRequireDescription *bool  `json:"mark_done_require_description,omitempty"`
	DeleteConfirm              *bool  `json:"delete_confirm,omitempty"`
	AfterCreate                string `json:"after_create,omitempty"`
}

// TicketEditFlowsConfig configures multi-step behavior in the v2 Ticket Edit module.
type TicketEditFlowsConfig struct {
	AssignMeConfirm *bool `json:"assign_me_confirm,omitempty"`
	AllowUnassign   *bool `json:"allow_unassign,omitempty"`
}

// NotesFlowsConfig configures behavior in the Notes & Conversations module.
type NotesFlowsConfig struct {
	DefaultVisibility string `json:"default_visibility,omitempty"`
	ConfirmReply      *bool  `json:"confirm_reply,omitempty"`
	ReplyIDDelimiter  string `json:"reply_id_delimiter,omitempty"`
}

// ResolutionFlowsConfig configures resolve behavior in the v2 Resolution module.
type ResolutionFlowsConfig struct {
	TransitionStatus string `json:"transition_status,omitempty"`
	ConfirmResolve   *bool  `json:"confirm_resolve,omitempty"`
}

// LayoutsConfig holds per-screen 2D action button grids and optional label overrides in config.json.
type LayoutsConfig struct {
	TicketList       [][]string        `json:"ticket_list,omitempty"`
	TicketDetail     [][]string        `json:"ticket_detail,omitempty"`
	TicketEdit       [][]string        `json:"ticket_edit,omitempty"`
	TaskList         [][]string        `json:"task_list,omitempty"`
	TaskDetail       [][]string        `json:"task_detail,omitempty"`
	TaskEdit         [][]string        `json:"task_edit,omitempty"`
	AttachmentList   [][]string        `json:"attachment_list,omitempty"`
	NoteList         [][]string        `json:"note_list,omitempty"`
	NoteDetail       [][]string        `json:"note_detail,omitempty"`
	ResolutionDetail [][]string        `json:"resolution_detail,omitempty"`
	Labels           map[string]string `json:"labels,omitempty"`
}

// ResolvedFeatures holds concrete boolean feature flags and list parameters with defaults applied.
type ResolvedFeatures struct {
	Filters         []sdp.FilterKind
	DefaultFilter   sdp.FilterKind
	ListBucketPages int
	ListCacheTTL    time.Duration

	TicketCreateEnabled bool

	TicketEditEnabled bool
	TicketAssignMe    bool
	TicketEditStatus  bool
	TicketEditTech    bool

	TasksEnabled         bool
	TasksCreate          bool
	TasksMarkDone        bool
	TasksEditStatus      bool
	TasksEditOwner       bool
	TasksEditDescription bool
	TasksDelete          bool

	AttachmentsEnabled bool

	NotesEnabled bool
	NotesAddNote bool
	NotesReply   bool

	ResolutionEnabled bool
	ResolutionEdit    bool
}

// ResolvedFlows holds concrete workflow rules with defaults applied.
type ResolvedFlows struct {
	TaskMarkDoneRequireDescription bool
	TaskDeleteConfirm              bool
	TaskAfterCreate                string

	TicketAssignMeConfirm bool
	TicketAllowUnassign   bool

	NotesDefaultVisibility string
	NotesConfirmReply      bool
	NotesReplyIDDelimiter  string

	ResolutionTransitionStatus string
	ResolutionConfirmResolve   bool
}

// UIConfig is the validated, ready-to-use UI, feature, layout, and flow configuration.
type UIConfig struct {
	Features        ResolvedFeatures
	Flows           ResolvedFlows
	grids           map[string][][]string
	templateLayouts map[string][][]string
	labels          map[string]string
}

var defaultUISingleton = buildDefaultUIConfig()

// DefaultUIConfig returns a fresh UIConfig populated with canonical built-in defaults.
func DefaultUIConfig() *UIConfig {
	return buildDefaultUIConfig()
}

func buildDefaultUIConfig() *UIConfig {
	return &UIConfig{
		Features: ResolvedFeatures{
			Filters: []sdp.FilterKind{
				sdp.FilterMyOpen,
				sdp.FilterUnassigned,
				sdp.FilterMyGroups,
			},
			DefaultFilter:   sdp.FilterMyOpen,
			ListBucketPages: DefaultListBucketPages,
			ListCacheTTL:    DefaultListCacheTTLSeconds * time.Second,

			TicketCreateEnabled: true,

			TicketEditEnabled: true,
			TicketAssignMe:    true,
			TicketEditStatus:  true,
			TicketEditTech:    true,

			TasksEnabled:         true,
			TasksCreate:          true,
			TasksMarkDone:        true,
			TasksEditStatus:      true,
			TasksEditOwner:       true,
			TasksEditDescription: true,
			TasksDelete:          true,

			AttachmentsEnabled: true,

			NotesEnabled: true,
			NotesAddNote: true,
			NotesReply:   true,

			ResolutionEnabled: true,
			ResolutionEdit:    true,
		},
		Flows: ResolvedFlows{
			TaskMarkDoneRequireDescription: true,
			TaskDeleteConfirm:              true,
			TaskAfterCreate:                AfterCreateTaskDetail,
			TicketAssignMeConfirm:          false,
			TicketAllowUnassign:            true,
			NotesDefaultVisibility:         NoteVisibilityPrivate,
			NotesConfirmReply:              true,
			NotesReplyIDDelimiter:          "##",
			ResolutionTransitionStatus:     "",
			ResolutionConfirmResolve:       true,
		},
		grids: map[string][][]string{
			ScreenTicketList:       {{ActionAddTicket}},
			ScreenTicketDetail:     {{ActionAssignMe, ActionEdit}, {ActionTasks, ActionNotes}, {ActionAttachments, ActionResolution}},
			ScreenTicketEdit:       {{ActionStatus, ActionTechnician}},
			ScreenTaskList:         {{ActionAdd}},
			ScreenTaskDetail:       {{ActionMarkDone}, {ActionAttachments}, {ActionEdit}, {ActionDelete}},
			ScreenTaskEdit:         {{ActionOwner}, {ActionStatus}, {ActionDescription}},
			ScreenAttachmentList:   {{ActionDownloadAll}},
			ScreenNoteList:         {{ActionAddNote, ActionReply}},
			ScreenNoteDetail:       {{ActionAttachments}, {ActionReply}},
			ScreenResolutionDetail: {{ActionAttachments}, {ActionEdit, ActionResolve}},
		},
		templateLayouts: make(map[string][][]string),
		labels:          make(map[string]string),
	}
}

func (ui *UIConfig) effective() *UIConfig {
	if ui == nil {
		return defaultUISingleton
	}
	return ui
}

// AllowedFilters returns the ordered list of enabled ticket list filters.
func (ui *UIConfig) AllowedFilters() []sdp.FilterKind {
	e := ui.effective()
	out := make([]sdp.FilterKind, len(e.Features.Filters))
	copy(out, e.Features.Filters)
	return out
}

// DefaultFilter returns the configured default ticket list filter.
func (ui *UIConfig) DefaultFilter() sdp.FilterKind {
	return ui.effective().Features.DefaultFilter
}

// ListBucketPages returns the configured number of UI pages to fetch per SDP bucket.
func (ui *UIConfig) ListBucketPages() int {
	return ui.effective().Features.ListBucketPages
}

// ListCacheTTL returns the fixed TTL for per-user ticket list bucket sessions (0 disables caching).
func (ui *UIConfig) ListCacheTTL() time.Duration {
	return ui.effective().Features.ListCacheTTL
}

// IsFilterEnabled reports whether f is enabled in features.ticket_list.filters.
func (ui *UIConfig) IsFilterEnabled(f sdp.FilterKind) bool {
	e := ui.effective()
	for _, allowed := range e.Features.Filters {
		if allowed == f {
			return true
		}
	}
	return false
}

// NormalizeFilter returns f if enabled, otherwise falls back to DefaultFilter().
func (ui *UIConfig) NormalizeFilter(f sdp.FilterKind) sdp.FilterKind {
	parsed := sdp.ParseFilterKind(string(f))
	if ui.IsFilterEnabled(parsed) {
		return parsed
	}
	return ui.DefaultFilter()
}

// ScreenGrid returns a deep copy of the configured 2D action grid for screen.
func (ui *UIConfig) ScreenGrid(screen string) [][]string {
	e := ui.effective()
	grid, ok := e.grids[screen]
	if !ok {
		return nil
	}
	return cloneGrid(grid)
}

// TicketDetailGrid returns the per-template ticket_detail_layout if configured for templateID,
// falling back to layouts.ticket_detail.
func (ui *UIConfig) TicketDetailGrid(templateID string) [][]string {
	e := ui.effective()
	tid := strings.TrimSpace(templateID)
	if tid != "" && len(e.templateLayouts) > 0 {
		if grid, ok := e.templateLayouts[tid]; ok {
			return cloneGrid(grid)
		}
	}
	return e.ScreenGrid(ScreenTicketDetail)
}

// HasScreenAction reports whether action appears anywhere in screen's configured action grid.
func (ui *UIConfig) HasScreenAction(screen, action string) bool {
	e := ui.effective()
	for _, row := range e.grids[screen] {
		for _, id := range row {
			if id == action {
				return true
			}
		}
	}
	return false
}

// Label resolves an optional custom button label override for screen and action,
// checking "<screen>.<action>" first, then "<action>", and finally returning defaultLabel.
func (ui *UIConfig) Label(screen, action, defaultLabel string) string {
	e := ui.effective()
	if len(e.labels) == 0 {
		return defaultLabel
	}
	if screen != "" && action != "" {
		if v, ok := e.labels[screen+"."+action]; ok && v != "" {
			return v
		}
	}
	if action != "" {
		if v, ok := e.labels[action]; ok && v != "" {
			return v
		}
	}
	return defaultLabel
}

// FilterLabel returns the display label for filter f, checking "filter.<code>" in layouts.labels first.
func (ui *UIConfig) FilterLabel(f sdp.FilterKind) string {
	e := ui.effective()
	if len(e.labels) > 0 {
		if v, ok := e.labels["filter."+string(f)]; ok && v != "" {
			return v
		}
	}
	return f.Label()
}

func validateAndBuildUIConfig(
	features FeaturesConfig,
	flows FlowsConfig,
	layouts LayoutsConfig,
	templates map[string]TemplateConfig,
) (*UIConfig, error) {
	ui := buildDefaultUIConfig()

	// 1. Validate & apply features
	if features.TicketList != nil {
		if len(features.TicketList.Filters) > 0 {
			seen := make(map[sdp.FilterKind]struct{}, len(features.TicketList.Filters))
			parsedFilters := make([]sdp.FilterKind, 0, len(features.TicketList.Filters))
			for i, rawF := range features.TicketList.Filters {
				f, ok := parseStrictFilterKind(rawF)
				if !ok {
					return nil, fmt.Errorf("features.ticket_list.filters[%d]: unknown filter %q (allowed: my, un, grp)", i, rawF)
				}
				if _, dup := seen[f]; dup {
					return nil, fmt.Errorf("features.ticket_list.filters[%d]: duplicate filter %q", i, rawF)
				}
				seen[f] = struct{}{}
				parsedFilters = append(parsedFilters, f)
			}
			ui.Features.Filters = parsedFilters
			ui.Features.DefaultFilter = parsedFilters[0]
		}
		if rawDef := strings.TrimSpace(features.TicketList.DefaultFilter); rawDef != "" {
			defF, ok := parseStrictFilterKind(rawDef)
			if !ok {
				return nil, fmt.Errorf("features.ticket_list.default_filter: unknown filter %q (allowed: my, un, grp)", rawDef)
			}
			if !ui.IsFilterEnabled(defF) {
				return nil, fmt.Errorf("features.ticket_list.default_filter: %q is not in enabled filters", rawDef)
			}
			ui.Features.DefaultFilter = defF
		}
		if features.TicketList.BucketPages != nil {
			bp := *features.TicketList.BucketPages
			if bp < 1 || bp > maxListBucketPages {
				return nil, fmt.Errorf("features.ticket_list.bucket_pages: must be between 1 and %d, got %d", maxListBucketPages, bp)
			}
			ui.Features.ListBucketPages = bp
		}
		if features.TicketList.CacheTTLSeconds != nil {
			ttlSec := *features.TicketList.CacheTTLSeconds
			if ttlSec < 0 || ttlSec > maxListCacheTTLSeconds {
				return nil, fmt.Errorf("features.ticket_list.cache_ttl_seconds: must be between 0 and %d, got %d", maxListCacheTTLSeconds, ttlSec)
			}
			ui.Features.ListCacheTTL = time.Duration(ttlSec) * time.Second
		}
	}

	if features.TicketCreate != nil {
		ui.Features.TicketCreateEnabled = boolOrDefault(features.TicketCreate.Enabled, ui.Features.TicketCreateEnabled)
	}
	if features.TicketEdit != nil {
		ui.Features.TicketEditEnabled = boolOrDefault(features.TicketEdit.Enabled, ui.Features.TicketEditEnabled)
		ui.Features.TicketAssignMe = boolOrDefault(features.TicketEdit.AssignMe, ui.Features.TicketAssignMe)
		ui.Features.TicketEditStatus = boolOrDefault(features.TicketEdit.EditStatus, ui.Features.TicketEditStatus)
		ui.Features.TicketEditTech = boolOrDefault(features.TicketEdit.EditTechnician, ui.Features.TicketEditTech)
	}
	if features.Tasks != nil {
		ui.Features.TasksEnabled = boolOrDefault(features.Tasks.Enabled, ui.Features.TasksEnabled)
		ui.Features.TasksCreate = boolOrDefault(features.Tasks.Create, ui.Features.TasksCreate)
		ui.Features.TasksMarkDone = boolOrDefault(features.Tasks.MarkDone, ui.Features.TasksMarkDone)
		ui.Features.TasksEditStatus = boolOrDefault(features.Tasks.EditStatus, ui.Features.TasksEditStatus)
		ui.Features.TasksEditOwner = boolOrDefault(features.Tasks.EditOwner, ui.Features.TasksEditOwner)
		ui.Features.TasksEditDescription = boolOrDefault(features.Tasks.EditDescription, ui.Features.TasksEditDescription)
		ui.Features.TasksDelete = boolOrDefault(features.Tasks.Delete, ui.Features.TasksDelete)
	}
	if features.Attachments != nil {
		ui.Features.AttachmentsEnabled = boolOrDefault(features.Attachments.Enabled, ui.Features.AttachmentsEnabled)
	}
	if features.Notes != nil {
		ui.Features.NotesEnabled = boolOrDefault(features.Notes.Enabled, ui.Features.NotesEnabled)
		ui.Features.NotesAddNote = boolOrDefault(features.Notes.AddNote, ui.Features.NotesAddNote)
		ui.Features.NotesReply = boolOrDefault(features.Notes.Reply, ui.Features.NotesReply)
	}
	if features.Resolution != nil {
		ui.Features.ResolutionEnabled = boolOrDefault(features.Resolution.Enabled, ui.Features.ResolutionEnabled)
		ui.Features.ResolutionEdit = boolOrDefault(features.Resolution.Edit, ui.Features.ResolutionEdit)
	}

	// 2. Validate & apply flows
	if flows.Tasks != nil {
		ui.Flows.TaskMarkDoneRequireDescription = boolOrDefault(
			flows.Tasks.MarkDoneRequireDescription,
			ui.Flows.TaskMarkDoneRequireDescription,
		)
		ui.Flows.TaskDeleteConfirm = boolOrDefault(flows.Tasks.DeleteConfirm, ui.Flows.TaskDeleteConfirm)
		if ac := strings.TrimSpace(flows.Tasks.AfterCreate); ac != "" {
			switch ac {
			case AfterCreateTaskDetail, AfterCreateTaskList:
				ui.Flows.TaskAfterCreate = ac
			default:
				return nil, fmt.Errorf("flows.tasks.after_create: invalid value %q (allowed: %q, %q)", ac, AfterCreateTaskDetail, AfterCreateTaskList)
			}
		}
	}
	if flows.TicketEdit != nil {
		ui.Flows.TicketAssignMeConfirm = boolOrDefault(flows.TicketEdit.AssignMeConfirm, ui.Flows.TicketAssignMeConfirm)
		ui.Flows.TicketAllowUnassign = boolOrDefault(flows.TicketEdit.AllowUnassign, ui.Flows.TicketAllowUnassign)
	}
	if flows.Notes != nil {
		if vis := strings.TrimSpace(flows.Notes.DefaultVisibility); vis != "" {
			switch vis {
			case NoteVisibilityPrivate, NoteVisibilityPublic:
				ui.Flows.NotesDefaultVisibility = vis
			default:
				return nil, fmt.Errorf("flows.notes.default_visibility: invalid value %q (allowed: %q, %q)", vis, NoteVisibilityPrivate, NoteVisibilityPublic)
			}
		}
		ui.Flows.NotesConfirmReply = boolOrDefault(flows.Notes.ConfirmReply, ui.Flows.NotesConfirmReply)
		if delim := strings.TrimSpace(flows.Notes.ReplyIDDelimiter); delim != "" {
			ui.Flows.NotesReplyIDDelimiter = delim
		}
	}
	if flows.Resolution != nil {
		ui.Flows.ResolutionTransitionStatus = strings.TrimSpace(flows.Resolution.TransitionStatus)
		ui.Flows.ResolutionConfirmResolve = boolOrDefault(flows.Resolution.ConfirmResolve, ui.Flows.ResolutionConfirmResolve)
	}

	// 3. Validate & apply screen layouts
	screenOverrides := []struct {
		screen string
		grid   [][]string
	}{
		{ScreenTicketList, layouts.TicketList},
		{ScreenTicketDetail, layouts.TicketDetail},
		{ScreenTicketEdit, layouts.TicketEdit},
		{ScreenTaskList, layouts.TaskList},
		{ScreenTaskDetail, layouts.TaskDetail},
		{ScreenTaskEdit, layouts.TaskEdit},
		{ScreenAttachmentList, layouts.AttachmentList},
		{ScreenNoteList, layouts.NoteList},
		{ScreenNoteDetail, layouts.NoteDetail},
		{ScreenResolutionDetail, layouts.ResolutionDetail},
	}
	for _, ov := range screenOverrides {
		if ov.grid == nil {
			continue
		}
		cleaned, err := validateScreenGrid("layouts."+ov.screen, ov.screen, ov.grid)
		if err != nil {
			return nil, err
		}
		ui.grids[ov.screen] = cleaned
	}

	for tid, tmpl := range templates {
		if tmpl.TicketDetailLayout == nil {
			continue
		}
		cleaned, err := validateScreenGrid(
			fmt.Sprintf("templates[%q].ticket_detail_layout", tid),
			ScreenTicketDetail,
			tmpl.TicketDetailLayout,
		)
		if err != nil {
			return nil, err
		}
		ui.templateLayouts[tid] = cleaned
	}

	if len(layouts.Labels) > 0 {
		for rawKey, rawVal := range layouts.Labels {
			k := strings.TrimSpace(rawKey)
			v := strings.TrimSpace(rawVal)
			if k == "" {
				return nil, fmt.Errorf("layouts.labels: label key must not be empty")
			}
			if v == "" {
				return nil, fmt.Errorf("layouts.labels[%q]: label value must not be empty", k)
			}
			ui.labels[k] = v
		}
	}

	return ui, nil
}

func validateScreenGrid(path, screen string, raw [][]string) ([][]string, error) {
	allowed := allowedScreenActions[screen]
	seen := make(map[string]struct{})
	out := make([][]string, 0, len(raw))

	for rIdx, row := range raw {
		cleanRow := make([]string, 0, len(row))
		for cIdx, rawID := range row {
			id := strings.TrimSpace(rawID)
			if id == "" {
				return nil, fmt.Errorf("%s[%d][%d]: action ID must not be empty", path, rIdx, cIdx)
			}
			if _, ok := allowed[id]; !ok {
				return nil, fmt.Errorf("%s[%d][%d]: unknown action %q for screen %q", path, rIdx, cIdx, id, screen)
			}
			if _, dup := seen[id]; dup {
				return nil, fmt.Errorf("%s[%d][%d]: duplicate action %q", path, rIdx, cIdx, id)
			}
			seen[id] = struct{}{}
			cleanRow = append(cleanRow, id)
		}
		if len(cleanRow) > 0 {
			out = append(out, cleanRow)
		}
	}
	return out, nil
}

func parseStrictFilterKind(raw string) (sdp.FilterKind, bool) {
	switch sdp.FilterKind(strings.TrimSpace(raw)) {
	case sdp.FilterMyOpen:
		return sdp.FilterMyOpen, true
	case sdp.FilterUnassigned:
		return sdp.FilterUnassigned, true
	case sdp.FilterMyGroups:
		return sdp.FilterMyGroups, true
	default:
		return "", false
	}
}

func boolOrDefault(ptr *bool, def bool) bool {
	if ptr == nil {
		return def
	}
	return *ptr
}

func cloneGrid(grid [][]string) [][]string {
	if grid == nil {
		return nil
	}
	out := make([][]string, len(grid))
	for i, row := range grid {
		cp := make([]string, len(row))
		copy(cp, row)
		out[i] = cp
	}
	return out
}
