package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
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

// Canonical pluggable module identifiers used under config.json "modules".
const (
	ModuleTicketCreate = "ticket_create"
	ModuleTicketEdit   = "ticket_edit"
	ModuleTasks        = "tasks"
	ModuleConversation = "conversation"
	ModuleFiles        = "files"
	ModuleResolution   = "resolution"
)

// Canonical screen identifiers used in config.json "core" and "modules.<name>.layouts".
const (
	ScreenTicketList         = "ticket_list"
	ScreenTicketDetail       = "ticket_detail"
	ScreenTicketEdit         = "ticket_edit" // v2
	ScreenTaskList           = "task_list"
	ScreenTaskDetail         = "task_detail"
	ScreenTaskEdit           = "task_edit"
	ScreenFileList           = "file_list"
	ScreenConversationList   = "conversation_list"
	ScreenConversationDetail = "conversation_detail"
	ScreenResolutionDetail   = "resolution_detail" // v2
)

// Canonical action identifiers used in config.json layouts.
const (
	ActionAddTicket    = "add_ticket"
	ActionAssignMe     = "assign_me"
	ActionEdit         = "edit"
	ActionStatus       = "status"
	ActionTechnician   = "technician"
	ActionTasks        = "tasks"
	ActionFiles        = "files"
	ActionDownloadAll  = "download_all"
	ActionConversation = "conversation"
	ActionResolution   = "resolution"
	ActionAdd          = "add"
	ActionMarkDone     = "mark_done"
	ActionOwner        = "owner"
	ActionDescription  = "description"
	ActionDelete       = "delete"
	ActionAddNote      = "add_note"
	ActionReply        = "reply"
	ActionResolve      = "resolve"

	// Shared footer / navigation label keys
	LabelKeyFilter  = "filter"
	LabelKeyRefresh = "refresh"
	LabelKeyBack    = "back"
	LabelKeyCancel  = "cancel"
	LabelKeyClose   = "close"
)

// Canonical workflow option values in config.json "modules.<name>.flows".
const (
	AfterCreateTaskDetail = "task_detail"
	AfterCreateTaskList   = "task_list"

	NoteVisibilityPrivate = "private"
	NoteVisibilityPublic  = "public"
)

// CoreConfig holds configuration for the built-in host screens ("core.ticket_list", "core.ticket_detail").
type CoreConfig struct {
	TicketList   *CoreTicketListConfig   `json:"ticket_list,omitempty"`
	TicketDetail *CoreTicketDetailConfig `json:"ticket_detail,omitempty"`
}

// CoreTicketListConfig configures enabled list filters, default filter, bucket caching, and Zone 3 layout.
type CoreTicketListConfig struct {
	Filters         []string   `json:"filters,omitempty"`
	DefaultFilter   string     `json:"default_filter,omitempty"`
	BucketPages     *int       `json:"bucket_pages,omitempty"`
	CacheTTLSeconds *int       `json:"cache_ttl_seconds,omitempty"`
	Layout          [][]string `json:"layout,omitempty"`
}

// CoreTicketDetailConfig configures the Zone 3 action grid for the Ticket Detail host screen.
type CoreTicketDetailConfig struct {
	Layout [][]string `json:"layout,omitempty"`
}

// ModuleEnvelopeConfig is the uniform 5-field configuration envelope enforced for every entry
// under config.json "modules.<name>".
type ModuleEnvelopeConfig struct {
	Enabled         *bool                 `json:"enabled,omitempty"`
	CacheTTLSeconds *int                  `json:"cache_ttl_seconds,omitempty"`
	Capabilities    map[string]bool       `json:"capabilities,omitempty"`
	Flows           json.RawMessage       `json:"flows,omitempty"`
	Layouts         map[string][][]string `json:"layouts,omitempty"`
}

// TaskFlowsConfig configures multi-step behavior in modules.tasks.flows.
type TaskFlowsConfig struct {
	MarkDoneRequireDescription *bool  `json:"mark_done_require_description,omitempty"`
	DeleteConfirm              *bool  `json:"delete_confirm,omitempty"`
	AfterCreate                string `json:"after_create,omitempty"`
}

// TicketEditFlowsConfig configures multi-step behavior in modules.ticket_edit.flows.
type TicketEditFlowsConfig struct {
	AssignMeConfirm *bool `json:"assign_me_confirm,omitempty"`
	AllowUnassign   *bool `json:"allow_unassign,omitempty"`
}

// ConversationFlowsConfig configures behavior in modules.conversation.flows.
type ConversationFlowsConfig struct {
	DefaultVisibility string `json:"default_visibility,omitempty"`
	ConfirmReply      *bool  `json:"confirm_reply,omitempty"`
	ReplyIDDelimiter  string `json:"reply_id_delimiter,omitempty"`
}

// ResolutionFlowsConfig configures resolve behavior in modules.resolution.flows.
type ResolutionFlowsConfig struct {
	TransitionStatus string `json:"transition_status,omitempty"`
	ConfirmResolve   *bool  `json:"confirm_resolve,omitempty"`
}

// ResolvedModule holds the resolved runtime settings for a single registered module.
type ResolvedModule struct {
	Enabled      bool
	CacheTTL     time.Duration
	Capabilities map[string]bool
}

// ResolvedFeatures holds concrete boolean feature flags and list/cache parameters with defaults applied.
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

	FilesEnabled bool

	ConversationEnabled  bool
	ConversationAddNote  bool
	ConversationReply    bool
	ConversationCacheTTL time.Duration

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

	ConversationDefaultVisibility string
	ConversationConfirmReply      bool
	ConversationReplyIDDelimiter  string

	ResolutionTransitionStatus string
	ResolutionConfirmResolve   bool
}

// UIConfig is the validated, ready-to-use UI, core, module, layout, and flow configuration.
type UIConfig struct {
	Features        ResolvedFeatures
	Flows           ResolvedFlows
	modules         map[string]*ResolvedModule
	grids           map[string][][]string
	templateLayouts map[string][][]string
	labels          map[string]string
}

var (
	defaultUIMu        sync.RWMutex
	defaultUISingleton *UIConfig
)

func refreshDefaultUISingleton() {
	built := buildDefaultUIConfig()
	defaultUIMu.Lock()
	defaultUISingleton = built
	defaultUIMu.Unlock()
}

// DefaultUIConfig returns a fresh UIConfig populated with canonical built-in and module defaults.
func DefaultUIConfig() *UIConfig {
	return buildDefaultUIConfig()
}

func buildDefaultUIConfig() *UIConfig {
	specs := snapshotModuleSpecs()
	mods := make(map[string]*ResolvedModule, len(specs))
	for name, spec := range specs {
		caps := make(map[string]bool, len(spec.capabilities))
		for c := range spec.capabilities {
			caps[c] = true
		}
		mods[name] = &ResolvedModule{
			Enabled:      true,
			CacheTTL:     0,
			Capabilities: caps,
		}
	}

	ui := &UIConfig{
		Features: ResolvedFeatures{
			Filters: []sdp.FilterKind{
				sdp.FilterMyOpen,
				sdp.FilterUnassigned,
				sdp.FilterMyGroups,
			},
			DefaultFilter:   sdp.FilterMyOpen,
			ListBucketPages: DefaultListBucketPages,
			ListCacheTTL:    DefaultListCacheTTLSeconds * time.Second,
		},
		Flows: ResolvedFlows{
			TaskMarkDoneRequireDescription: true,
			TaskDeleteConfirm:              true,
			TaskAfterCreate:                AfterCreateTaskDetail,
			TicketAssignMeConfirm:          false,
			TicketAllowUnassign:            true,
			ConversationDefaultVisibility:  NoteVisibilityPrivate,
			ConversationConfirmReply:       true,
			ConversationReplyIDDelimiter:   "##",
			ResolutionTransitionStatus:     "",
			ResolutionConfirmResolve:       true,
		},
		modules:         mods,
		grids:           snapshotDefaultGrids(),
		templateLayouts: make(map[string][][]string),
		labels:          make(map[string]string),
	}
	ui.syncTypedFeaturesFromModules()
	return ui
}

func (ui *UIConfig) syncTypedFeaturesFromModules() {
	modEnabled := func(name string) bool {
		if m, ok := ui.modules[name]; ok && m != nil {
			return m.Enabled
		}
		return false
	}
	modCap := func(name, capKey string) bool {
		if m, ok := ui.modules[name]; ok && m != nil {
			return m.Capabilities[capKey]
		}
		return false
	}
	modTTL := func(name string) time.Duration {
		if m, ok := ui.modules[name]; ok && m != nil {
			return m.CacheTTL
		}
		return 0
	}

	ui.Features.TicketCreateEnabled = modEnabled(ModuleTicketCreate)

	ui.Features.TicketEditEnabled = modEnabled(ModuleTicketEdit)
	ui.Features.TicketAssignMe = modCap(ModuleTicketEdit, "assign_me")
	ui.Features.TicketEditStatus = modCap(ModuleTicketEdit, "edit_status")
	ui.Features.TicketEditTech = modCap(ModuleTicketEdit, "edit_technician")

	ui.Features.TasksEnabled = modEnabled(ModuleTasks)
	ui.Features.TasksCreate = modCap(ModuleTasks, "create")
	ui.Features.TasksMarkDone = modCap(ModuleTasks, "mark_done")
	ui.Features.TasksEditStatus = modCap(ModuleTasks, "edit_status")
	ui.Features.TasksEditOwner = modCap(ModuleTasks, "edit_owner")
	ui.Features.TasksEditDescription = modCap(ModuleTasks, "edit_description")
	ui.Features.TasksDelete = modCap(ModuleTasks, "delete")

	ui.Features.FilesEnabled = modEnabled(ModuleFiles)

	ui.Features.ConversationEnabled = modEnabled(ModuleConversation)
	ui.Features.ConversationAddNote = modCap(ModuleConversation, "add_note")
	ui.Features.ConversationReply = modCap(ModuleConversation, "reply")
	ui.Features.ConversationCacheTTL = modTTL(ModuleConversation)

	ui.Features.ResolutionEnabled = modEnabled(ModuleResolution)
	ui.Features.ResolutionEdit = modCap(ModuleResolution, "edit")
}

func (ui *UIConfig) effective() *UIConfig {
	if ui == nil {
		defaultUIMu.RLock()
		def := defaultUISingleton
		defaultUIMu.RUnlock()
		if def == nil {
			refreshDefaultUISingleton()
			defaultUIMu.RLock()
			def = defaultUISingleton
			defaultUIMu.RUnlock()
		}
		return def
	}
	return ui
}

// ModuleEnabled reports whether the registered module name is enabled.
func (ui *UIConfig) ModuleEnabled(name string) bool {
	e := ui.effective()
	if m, ok := e.modules[strings.TrimSpace(name)]; ok && m != nil {
		return m.Enabled
	}
	return false
}

// ModuleCacheTTL returns the configured cache TTL for the registered module name (0 = disabled).
func (ui *UIConfig) ModuleCacheTTL(name string) time.Duration {
	e := ui.effective()
	if m, ok := e.modules[strings.TrimSpace(name)]; ok && m != nil {
		return m.CacheTTL
	}
	return 0
}

// ModuleCapability reports whether capability cap is enabled on the registered module name.
func (ui *UIConfig) ModuleCapability(name, cap string) bool {
	e := ui.effective()
	if m, ok := e.modules[strings.TrimSpace(name)]; ok && m != nil {
		return m.Capabilities[strings.TrimSpace(cap)]
	}
	return false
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

// IsFilterEnabled reports whether f is enabled in core.ticket_list.filters.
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

// TicketDetailGrid returns the per-template layout if configured for templateID,
// falling back to core.ticket_detail.layout.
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

// FilterLabel returns the display label for filter f, checking "filter.<code>" in labels first.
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
	core CoreConfig,
	modules map[string]ModuleEnvelopeConfig,
	labels map[string]string,
	templates map[string]TemplateConfig,
) (*UIConfig, error) {
	ui := buildDefaultUIConfig()
	specs := snapshotModuleSpecs()

	// 1. Validate & apply core host screens
	if core.TicketList != nil {
		if len(core.TicketList.Filters) > 0 {
			seen := make(map[sdp.FilterKind]struct{}, len(core.TicketList.Filters))
			parsedFilters := make([]sdp.FilterKind, 0, len(core.TicketList.Filters))
			for i, rawF := range core.TicketList.Filters {
				f, ok := parseStrictFilterKind(rawF)
				if !ok {
					return nil, fmt.Errorf("core.ticket_list.filters[%d]: unknown filter %q (allowed: my, un, grp)", i, rawF)
				}
				if _, dup := seen[f]; dup {
					return nil, fmt.Errorf("core.ticket_list.filters[%d]: duplicate filter %q", i, rawF)
				}
				seen[f] = struct{}{}
				parsedFilters = append(parsedFilters, f)
			}
			ui.Features.Filters = parsedFilters
			ui.Features.DefaultFilter = parsedFilters[0]
		}
		if rawDef := strings.TrimSpace(core.TicketList.DefaultFilter); rawDef != "" {
			defF, ok := parseStrictFilterKind(rawDef)
			if !ok {
				return nil, fmt.Errorf("core.ticket_list.default_filter: unknown filter %q (allowed: my, un, grp)", rawDef)
			}
			if !ui.IsFilterEnabled(defF) {
				return nil, fmt.Errorf("core.ticket_list.default_filter: %q is not in enabled filters", rawDef)
			}
			ui.Features.DefaultFilter = defF
		}
		if core.TicketList.BucketPages != nil {
			bp := *core.TicketList.BucketPages
			if bp < 1 || bp > maxListBucketPages {
				return nil, fmt.Errorf("core.ticket_list.bucket_pages: must be between 1 and %d, got %d", maxListBucketPages, bp)
			}
			ui.Features.ListBucketPages = bp
		}
		if core.TicketList.CacheTTLSeconds != nil {
			ttlSec := *core.TicketList.CacheTTLSeconds
			if ttlSec < 0 || ttlSec > maxListCacheTTLSeconds {
				return nil, fmt.Errorf("core.ticket_list.cache_ttl_seconds: must be between 0 and %d, got %d", maxListCacheTTLSeconds, ttlSec)
			}
			ui.Features.ListCacheTTL = time.Duration(ttlSec) * time.Second
		}
		if core.TicketList.Layout != nil {
			cleaned, err := validateScreenGrid("core.ticket_list.layout", ScreenTicketList, core.TicketList.Layout)
			if err != nil {
				return nil, err
			}
			ui.grids[ScreenTicketList] = cleaned
		}
	}

	if core.TicketDetail != nil && core.TicketDetail.Layout != nil {
		cleaned, err := validateScreenGrid("core.ticket_detail.layout", ScreenTicketDetail, core.TicketDetail.Layout)
		if err != nil {
			return nil, err
		}
		ui.grids[ScreenTicketDetail] = cleaned
	}

	// 2. Validate & apply pluggable module envelopes in deterministic key order
	if len(modules) > 0 {
		modNames := make([]string, 0, len(modules))
		for name := range modules {
			modNames = append(modNames, name)
		}
		sort.Strings(modNames)

		for _, modName := range modNames {
			env := modules[modName]
			spec, ok := specs[modName]
			if !ok {
				return nil, fmt.Errorf("modules.%s: unknown module %q (registered: %s)", modName, modName, strings.Join(registeredModuleNames(), ", "))
			}

			resolved := ui.modules[modName]
			if resolved == nil {
				resolved = &ResolvedModule{
					Enabled:      true,
					Capabilities: make(map[string]bool),
				}
				ui.modules[modName] = resolved
			}

			if env.Enabled != nil {
				resolved.Enabled = *env.Enabled
			}

			if env.CacheTTLSeconds != nil {
				ttlSec := *env.CacheTTLSeconds
				if ttlSec < 0 || ttlSec > maxListCacheTTLSeconds {
					return nil, fmt.Errorf("modules.%s.cache_ttl_seconds: must be between 0 and %d, got %d", modName, maxListCacheTTLSeconds, ttlSec)
				}
				resolved.CacheTTL = time.Duration(ttlSec) * time.Second
			}

			if len(env.Capabilities) > 0 {
				capKeys := make([]string, 0, len(env.Capabilities))
				for k := range env.Capabilities {
					capKeys = append(capKeys, k)
				}
				sort.Strings(capKeys)
				for _, capKey := range capKeys {
					if _, allowed := spec.capabilities[capKey]; !allowed {
						return nil, fmt.Errorf("modules.%s.capabilities: unknown capability %q for module %q", modName, capKey, modName)
					}
					resolved.Capabilities[capKey] = env.Capabilities[capKey]
				}
			}

			if trimmedFlows := bytes.TrimSpace(env.Flows); len(trimmedFlows) > 0 && !bytes.Equal(trimmedFlows, []byte("null")) {
				if spec.decodeFlows != nil {
					if err := spec.decodeFlows(trimmedFlows, &ui.Flows); err != nil {
						return nil, err
					}
				} else {
					var empty struct{}
					if err := decodeStrictJSON(trimmedFlows, &empty); err != nil {
						return nil, fmt.Errorf("modules.%s.flows: %w", modName, err)
					}
				}
			}

			if len(env.Layouts) > 0 {
				screenKeys := make([]string, 0, len(env.Layouts))
				for s := range env.Layouts {
					screenKeys = append(screenKeys, s)
				}
				sort.Strings(screenKeys)
				for _, screen := range screenKeys {
					if _, owned := spec.ownedScreens[screen]; !owned {
						return nil, fmt.Errorf("modules.%s.layouts: screen %q is not owned by module %q", modName, screen, modName)
					}
					grid := env.Layouts[screen]
					if grid == nil {
						continue
					}
					cleaned, err := validateScreenGrid(
						fmt.Sprintf("modules.%s.layouts.%s", modName, screen),
						screen,
						grid,
					)
					if err != nil {
						return nil, err
					}
					ui.grids[screen] = cleaned
				}
			}
		}
	}

	ui.syncTypedFeaturesFromModules()

	// 3. Validate & apply per-template ticket_detail layout overrides
	if len(templates) > 0 {
		tids := make([]string, 0, len(templates))
		for tid := range templates {
			tids = append(tids, tid)
		}
		sort.Strings(tids)
		for _, tid := range tids {
			tmpl := templates[tid]
			if tmpl.Layout == nil {
				continue
			}
			cleaned, err := validateScreenGrid(
				fmt.Sprintf("templates[%q].layout", tid),
				ScreenTicketDetail,
				tmpl.Layout,
			)
			if err != nil {
				return nil, err
			}
			ui.templateLayouts[tid] = cleaned
		}
	}

	// 4. Validate & apply root labels
	if len(labels) > 0 {
		labelKeys := make([]string, 0, len(labels))
		for k := range labels {
			labelKeys = append(labelKeys, k)
		}
		sort.Strings(labelKeys)
		for _, rawKey := range labelKeys {
			k := strings.TrimSpace(rawKey)
			v := strings.TrimSpace(labels[rawKey])
			if k == "" {
				return nil, fmt.Errorf("labels: label key must not be empty")
			}
			if v == "" {
				return nil, fmt.Errorf("labels[%q]: label value must not be empty", k)
			}
			ui.labels[k] = v
		}
	}

	return ui, nil
}

func validateScreenGrid(path, screen string, raw [][]string) ([][]string, error) {
	allowed, screenExists := snapshotAllowedActions(screen)
	if !screenExists {
		return nil, fmt.Errorf("%s: unknown screen %q", path, screen)
	}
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
