package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

// ScreenSpec declares a screen's layout key, allowed action IDs, default 2D button grid,
// and any action IDs it contributes to parent screens (such as "ticket_detail" or "ticket_list").
type ScreenSpec struct {
	Screen         string
	AllowedActions []string
	DefaultGrid    [][]string
	ParentActions  map[string][]string
}

// ModuleConfigSpec declares a pluggable module's configuration contract under "modules.<Name>":
// its allowed boolean capabilities, the screens it owns (and parent actions it contributes),
// and an optional flow decoder for "modules.<Name>.flows".
type ModuleConfigSpec struct {
	Name         string
	Capabilities []string
	Screens      []ScreenSpec
	DecodeFlows  func(raw json.RawMessage, flows *ResolvedFlows) error
}

type registeredModuleSpec struct {
	name         string
	capabilities map[string]struct{}
	ownedScreens map[string]struct{}
	decodeFlows  func(raw json.RawMessage, flows *ResolvedFlows) error
}

var (
	screenRegistryMu sync.RWMutex
	screenAllowed    = make(map[string]map[string]struct{})
	screenDefaults   = make(map[string][][]string)
	screenOrder      []string

	moduleSpecs = make(map[string]*registeredModuleSpec)
	moduleOrder []string
)

func init() {
	// 1. Seed core host screens ("core.ticket_list" and "core.ticket_detail").
	coreSpecs := []ScreenSpec{
		{
			Screen:         ScreenTicketList,
			AllowedActions: []string{ActionAddTicket},
			DefaultGrid:    [][]string{{ActionAddTicket}},
		},
		{
			Screen: ScreenTicketDetail,
			AllowedActions: []string{
				ActionAssignMe,
				ActionEdit,
				ActionStatus,
				ActionTechnician,
				ActionTasks,
				ActionFiles,
				ActionConversation,
				ActionResolution,
			},
			DefaultGrid: [][]string{
				{ActionAssignMe, ActionEdit},
				{ActionTasks},
				{ActionConversation},
				{ActionFiles},
				{ActionResolution},
			},
		},
	}
	for _, spec := range coreSpecs {
		registerScreenSpecLocked(spec)
	}

	// 2. Seed built-in pluggable module specs so standalone config parsing and tests work
	// even when internal/bot is not imported; modules may also call RegisterModuleConfigSpec
	// idempotently or register brand-new modules from external packages.
	builtinModules := []ModuleConfigSpec{
		{
			Name: ModuleTicketCreate,
			Screens: []ScreenSpec{
				{
					ParentActions: map[string][]string{
						ScreenTicketList: {ActionAddTicket},
					},
				},
			},
		},
		{
			Name: ModuleTicketEdit,
			Capabilities: []string{
				"assign_me",
				"edit_status",
				"edit_technician",
			},
			Screens: []ScreenSpec{
				{
					Screen:         ScreenTicketEdit,
					AllowedActions: []string{ActionStatus, ActionTechnician},
					DefaultGrid:    [][]string{{ActionStatus, ActionTechnician}},
					ParentActions: map[string][]string{
						ScreenTicketDetail: {ActionAssignMe, ActionEdit, ActionStatus, ActionTechnician},
					},
				},
			},
			DecodeFlows: decodeTicketEditFlows,
		},
		{
			Name: ModuleTasks,
			Capabilities: []string{
				"create",
				"mark_done",
				"edit_status",
				"edit_owner",
				"edit_description",
				"delete",
			},
			Screens: []ScreenSpec{
				{
					Screen:         ScreenTaskList,
					AllowedActions: []string{ActionAdd},
					DefaultGrid:    [][]string{{ActionAdd}},
					ParentActions:  map[string][]string{ScreenTicketDetail: {ActionTasks}},
				},
				{
					Screen: ScreenTaskDetail,
					AllowedActions: []string{
						ActionMarkDone,
						ActionFiles,
						ActionEdit,
						ActionStatus,
						ActionOwner,
						ActionDescription,
						ActionDelete,
					},
					DefaultGrid: [][]string{
						{ActionMarkDone},
						{ActionFiles},
						{ActionEdit},
						{ActionDelete},
					},
				},
				{
					Screen:         ScreenTaskEdit,
					AllowedActions: []string{ActionOwner, ActionStatus, ActionDescription, ActionDelete},
					DefaultGrid:    [][]string{{ActionOwner}, {ActionStatus}, {ActionDescription}},
				},
			},
			DecodeFlows: decodeTaskFlows,
		},
		{
			Name: ModuleConversation,
			Capabilities: []string{
				"add_note",
				"reply",
			},
			Screens: []ScreenSpec{
				{
					Screen:         ScreenConversationList,
					AllowedActions: []string{ActionAddNote, ActionReply},
					DefaultGrid:    [][]string{{ActionAddNote}, {ActionReply}},
					ParentActions:  map[string][]string{ScreenTicketDetail: {ActionConversation}},
				},
				{
					Screen:         ScreenConversationDetail,
					AllowedActions: []string{ActionFiles, ActionReply},
					DefaultGrid:    [][]string{{ActionFiles}, {ActionReply}},
				},
			},
			DecodeFlows: decodeConversationFlows,
		},
		{
			Name: ModuleFiles,
			Screens: []ScreenSpec{
				{
					Screen:         ScreenFileList,
					AllowedActions: []string{ActionDownloadAll},
					DefaultGrid:    [][]string{{ActionDownloadAll}},
					ParentActions: map[string][]string{
						ScreenTicketDetail:       {ActionFiles},
						ScreenTaskDetail:         {ActionFiles},
						ScreenConversationDetail: {ActionFiles},
						ScreenResolutionDetail:   {ActionFiles},
					},
				},
			},
		},
		{
			Name: ModuleResolution,
			Capabilities: []string{
				"edit",
			},
			Screens: []ScreenSpec{
				{
					Screen:         ScreenResolutionDetail,
					AllowedActions: []string{ActionFiles, ActionEdit, ActionResolve},
					DefaultGrid:    [][]string{{ActionFiles}, {ActionEdit, ActionResolve}},
					ParentActions:  map[string][]string{ScreenTicketDetail: {ActionResolution}},
				},
			},
			DecodeFlows: decodeResolutionFlows,
		},
	}

	for _, mod := range builtinModules {
		registerModuleConfigSpecLocked(mod)
	}
}

// RegisterScreenSpec registers (or merges) a screen specification and any parent screen
// actions it contributes into the global configuration schema. Safe for concurrent calls and init().
func RegisterScreenSpec(spec ScreenSpec) {
	screenRegistryMu.Lock()
	registerScreenSpecLocked(spec)
	screenRegistryMu.Unlock()

	refreshDefaultUISingleton()
}

// RegisterModuleConfigSpec registers (or merges) a pluggable module's configuration contract
// under "modules.<Name>", including its capabilities, owned screens, parent screen actions,
// and optional flow decoder. Safe for concurrent calls and init().
func RegisterModuleConfigSpec(spec ModuleConfigSpec) {
	screenRegistryMu.Lock()
	registerModuleConfigSpecLocked(spec)
	screenRegistryMu.Unlock()

	refreshDefaultUISingleton()
}

func registerModuleConfigSpecLocked(spec ModuleConfigSpec) {
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		return
	}

	entry, exists := moduleSpecs[name]
	if !exists {
		entry = &registeredModuleSpec{
			name:         name,
			capabilities: make(map[string]struct{}),
			ownedScreens: make(map[string]struct{}),
		}
		moduleSpecs[name] = entry
		moduleOrder = append(moduleOrder, name)
	}

	for _, capKey := range spec.Capabilities {
		c := strings.TrimSpace(capKey)
		if c != "" {
			entry.capabilities[c] = struct{}{}
		}
	}

	for _, s := range spec.Screens {
		registerScreenSpecLocked(s)
		screen := strings.TrimSpace(s.Screen)
		if screen != "" {
			entry.ownedScreens[screen] = struct{}{}
		}
	}

	if spec.DecodeFlows != nil {
		entry.decodeFlows = spec.DecodeFlows
	}
}

func registerScreenSpecLocked(spec ScreenSpec) {
	screen := strings.TrimSpace(spec.Screen)
	if screen != "" {
		ensureScreenLocked(screen)
		for _, act := range spec.AllowedActions {
			a := strings.TrimSpace(act)
			if a != "" {
				screenAllowed[screen][a] = struct{}{}
			}
		}
		if spec.DefaultGrid != nil {
			screenDefaults[screen] = cloneGrid(spec.DefaultGrid)
		}
	}

	for parent, actions := range spec.ParentActions {
		p := strings.TrimSpace(parent)
		if p == "" {
			continue
		}
		ensureScreenLocked(p)
		for _, act := range actions {
			a := strings.TrimSpace(act)
			if a != "" {
				screenAllowed[p][a] = struct{}{}
			}
		}
	}
}

func ensureScreenLocked(screen string) {
	if _, exists := screenAllowed[screen]; !exists {
		screenAllowed[screen] = make(map[string]struct{})
		screenOrder = append(screenOrder, screen)
	}
}

func snapshotAllowedActions(screen string) (map[string]struct{}, bool) {
	screenRegistryMu.RLock()
	defer screenRegistryMu.RUnlock()

	src, ok := screenAllowed[screen]
	if !ok {
		return nil, false
	}
	cp := make(map[string]struct{}, len(src))
	for k := range src {
		cp[k] = struct{}{}
	}
	return cp, true
}

func snapshotDefaultGrids() map[string][][]string {
	screenRegistryMu.RLock()
	defer screenRegistryMu.RUnlock()

	out := make(map[string][][]string, len(screenDefaults))
	for screen, grid := range screenDefaults {
		out[screen] = cloneGrid(grid)
	}
	return out
}

func snapshotModuleSpecs() map[string]*registeredModuleSpec {
	screenRegistryMu.RLock()
	defer screenRegistryMu.RUnlock()

	out := make(map[string]*registeredModuleSpec, len(moduleSpecs))
	for name, src := range moduleSpecs {
		caps := make(map[string]struct{}, len(src.capabilities))
		for k := range src.capabilities {
			caps[k] = struct{}{}
		}
		owned := make(map[string]struct{}, len(src.ownedScreens))
		for k := range src.ownedScreens {
			owned[k] = struct{}{}
		}
		out[name] = &registeredModuleSpec{
			name:         src.name,
			capabilities: caps,
			ownedScreens: owned,
			decodeFlows:  src.decodeFlows,
		}
	}
	return out
}

func registeredModuleNames() []string {
	screenRegistryMu.RLock()
	defer screenRegistryMu.RUnlock()

	cp := make([]string, len(moduleOrder))
	copy(cp, moduleOrder)
	sort.Strings(cp)
	return cp
}

// decodeStrictJSON decodes a json.RawMessage into dst with DisallowUnknownFields.
func decodeStrictJSON(raw json.RawMessage, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON content")
	}
	return nil
}

func decodeTicketEditFlows(raw json.RawMessage, flows *ResolvedFlows) error {
	var cfg TicketEditFlowsConfig
	if err := decodeStrictJSON(raw, &cfg); err != nil {
		return fmt.Errorf("modules.%s.flows: %w", ModuleTicketEdit, err)
	}
	flows.TicketAssignMeConfirm = boolOrDefault(cfg.AssignMeConfirm, flows.TicketAssignMeConfirm)
	flows.TicketAllowUnassign = boolOrDefault(cfg.AllowUnassign, flows.TicketAllowUnassign)
	return nil
}

func decodeTaskFlows(raw json.RawMessage, flows *ResolvedFlows) error {
	var cfg TaskFlowsConfig
	if err := decodeStrictJSON(raw, &cfg); err != nil {
		return fmt.Errorf("modules.%s.flows: %w", ModuleTasks, err)
	}
	flows.TaskMarkDoneRequireDescription = boolOrDefault(cfg.MarkDoneRequireDescription, flows.TaskMarkDoneRequireDescription)
	flows.TaskDeleteConfirm = boolOrDefault(cfg.DeleteConfirm, flows.TaskDeleteConfirm)
	if ac := strings.TrimSpace(cfg.AfterCreate); ac != "" {
		switch ac {
		case AfterCreateTaskDetail, AfterCreateTaskList:
			flows.TaskAfterCreate = ac
		default:
			return fmt.Errorf("modules.%s.flows.after_create: invalid value %q (allowed: %q, %q)", ModuleTasks, ac, AfterCreateTaskDetail, AfterCreateTaskList)
		}
	}
	return nil
}

func decodeConversationFlows(raw json.RawMessage, flows *ResolvedFlows) error {
	var cfg ConversationFlowsConfig
	if err := decodeStrictJSON(raw, &cfg); err != nil {
		return fmt.Errorf("modules.%s.flows: %w", ModuleConversation, err)
	}
	if vis := strings.TrimSpace(cfg.DefaultVisibility); vis != "" {
		switch vis {
		case NoteVisibilityPrivate, NoteVisibilityPublic:
			flows.ConversationDefaultVisibility = vis
		default:
			return fmt.Errorf("modules.%s.flows.default_visibility: invalid value %q (allowed: %q, %q)", ModuleConversation, vis, NoteVisibilityPrivate, NoteVisibilityPublic)
		}
	}
	flows.ConversationConfirmReply = boolOrDefault(cfg.ConfirmReply, flows.ConversationConfirmReply)
	if delim := strings.TrimSpace(cfg.ReplyIDDelimiter); delim != "" {
		flows.ConversationReplyIDDelimiter = delim
	}
	return nil
}

func decodeResolutionFlows(raw json.RawMessage, flows *ResolvedFlows) error {
	var cfg ResolutionFlowsConfig
	if err := decodeStrictJSON(raw, &cfg); err != nil {
		return fmt.Errorf("modules.%s.flows: %w", ModuleResolution, err)
	}
	flows.ResolutionTransitionStatus = strings.TrimSpace(cfg.TransitionStatus)
	flows.ResolutionConfirmResolve = boolOrDefault(cfg.ConfirmResolve, flows.ResolutionConfirmResolve)
	return nil
}
