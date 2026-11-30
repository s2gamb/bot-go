package config

import (
	"encoding/base64"
	"encoding/hex"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/s2gamb/bot-go/internal/sdp"
)

const sampleConfigJSON = `{
  "$schema": "./config.schema.json",
  "statuses": {
    "tickets": [
      { "name": "Open", "emoji": "🟢" },
      { "name": "In Progress", "emoji": "🔧" },
      { "name": "Closed", "emoji": "⚫", "terminal": true },
      { "name": "Cancelled", "emoji": "❌", "terminal": true }
    ],
    "tasks": {
      "initial": "Open",
      "completed": "Completed",
      "options": [
        { "code": "op", "name": "Open", "emoji": "🟢" },
        { "name": "In Progress" },
        { "code": "cm", "name": "Completed", "emoji": "✅", "terminal": true },
        { "code": "cl", "name": "Closed" }
      ]
    }
  },
  "templates": {
    "301": {
      "name": "Order Request",
      "fields": [
        { "field": "udf_sline_2102", "label": "Contract" },
        { "field": "udf_sline_2103" }
      ],
      "layout": [
        ["tasks"]
      ]
    }
  }
}`

func writeTempConfigJSON(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp config.json: %v", err)
	}
	return p
}

func TestRepositoryConfigJSON_IsValid(t *testing.T) {
	ic, err := LoadInstanceConfig(filepath.Join("..", "..", "config.json"))
	if err != nil {
		t.Fatalf("shipped config.json failed validation: %v", err)
	}
	if ic.Schema != "./config.schema.json" {
		t.Fatalf("expected shipped config.json $schema './config.schema.json', got %q", ic.Schema)
	}
	if ic.UIConfig() == nil || len(ic.UIConfig().AllowedFilters()) == 0 {
		t.Fatal("expected valid UIConfig in shipped config.json")
	}

	wantTicketDetail := [][]string{{ActionAssignMe, ActionEdit}, {ActionTasks}, {ActionConversation}, {ActionFiles}, {ActionResolution}}
	wantDetail := [][]string{{ActionMarkDone}, {ActionFiles}, {ActionEdit}, {ActionDelete}}
	wantEdit := [][]string{{ActionOwner}, {ActionStatus}, {ActionDescription}}
	wantFileList := [][]string{{ActionDownloadAll}}
	wantConvList := [][]string{{ActionAddNote}, {ActionReply}}
	wantConvDetail := [][]string{{ActionFiles}, {ActionReply}}
	for name, ui := range map[string]*UIConfig{
		"DefaultUIConfig": DefaultUIConfig(),
		"config.json":     ic.UIConfig(),
	} {
		if !ui.Features.FilesEnabled || !ui.ModuleEnabled(ModuleFiles) {
			t.Fatalf("%s expected FilesEnabled=true by default", name)
		}
		if !ui.Flows.ConversationConfirmReply {
			t.Fatalf("%s expected ConversationConfirmReply=true by default", name)
		}
		if ui.Features.ConversationCacheTTL != 0 || ui.ModuleCacheTTL(ModuleConversation) != 0 {
			t.Fatalf("%s expected ConversationCacheTTL=0 (uncached by default), got %v", name, ui.Features.ConversationCacheTTL)
		}
		if got := ui.ScreenGrid(ScreenTicketDetail); !reflect.DeepEqual(got, wantTicketDetail) {
			t.Fatalf("%s ScreenTicketDetail: got %+v, want %+v", name, got, wantTicketDetail)
		}
		if got := ui.ScreenGrid(ScreenTaskDetail); !reflect.DeepEqual(got, wantDetail) {
			t.Fatalf("%s ScreenTaskDetail: got %+v, want %+v", name, got, wantDetail)
		}
		if got := ui.ScreenGrid(ScreenTaskEdit); !reflect.DeepEqual(got, wantEdit) {
			t.Fatalf("%s ScreenTaskEdit: got %+v, want %+v", name, got, wantEdit)
		}
		if got := ui.ScreenGrid(ScreenFileList); !reflect.DeepEqual(got, wantFileList) {
			t.Fatalf("%s ScreenFileList: got %+v, want %+v", name, got, wantFileList)
		}
		if got := ui.ScreenGrid(ScreenConversationList); !reflect.DeepEqual(got, wantConvList) {
			t.Fatalf("%s ScreenConversationList: got %+v, want %+v", name, got, wantConvList)
		}
		if got := ui.ScreenGrid(ScreenConversationDetail); !reflect.DeepEqual(got, wantConvDetail) {
			t.Fatalf("%s ScreenConversationDetail: got %+v, want %+v", name, got, wantConvDetail)
		}
	}
	if ic.UIConfig().Flows.ConversationReplyIDDelimiter != "^@" {
		t.Fatalf("expected shipped config.json ConversationReplyIDDelimiter '^@', got %q", ic.UIConfig().Flows.ConversationReplyIDDelimiter)
	}
}

func TestZeroConfigWithSyncedStatuses_And_Overrides(t *testing.T) {
	synced := []sdp.SyncedStatus{
		{ID: "1", Name: "Закрыта", InternalName: "Closed", Color: "#006600", InProgress: false, Prominent: true},
		{ID: "2", Name: "Открыта", InternalName: "Open", Color: "#ff6633", InProgress: true, Prominent: true},
		{ID: "3", Name: "Запланирована", InternalName: "Onhold", Color: "#0066cc", InProgress: true, StopTimer: true, Prominent: true},
		{ID: "4", Name: "Выполнена", InternalName: "Resolved", Color: "#00ff66", InProgress: false, StopTimer: true, Prominent: true},
		{ID: "5", Name: "Назначена", InternalName: "Assigned", Color: "#ffff00", InProgress: true, Prominent: true},
		{ID: "6", Name: "В работе", InternalName: "In Progress", Color: "#ffffcc", InProgress: true, Prominent: true},
		{ID: "301", Name: "Запрос разработчикам", InternalName: "Запрос разработчикам", Color: "#9999ff", InProgress: true, StopTimer: true},
		{ID: "901", Name: "Отменена", InternalName: "Cancelled", InProgress: false, Prominent: true},
	}

	// 1. Completely empty {} config.json works out-of-the-box with synced /api/v3/statuses
	emptyCfg, err := ParseInstanceConfig([]byte(`{}`))
	if err != nil {
		t.Fatalf("expected {} config.json to be valid, got: %v", err)
	}
	reg := emptyCfg.BuildStatusRegistry(synced)

	excluded := reg.ExcludedOpenTicketStatuses()
	if len(excluded) != 3 || excluded[0] != "Закрыта" || excluded[1] != "Выполнена" || excluded[2] != "Отменена" {
		t.Fatalf("expected 3 auto-detected terminal statuses from !in_progress, got %+v", excluded)
	}
	if reg.TaskInitialStatus() != "Открыта" {
		t.Fatalf("expected TaskInitialStatus 'Открыта' from internal_name Open, got %q", reg.TaskInitialStatus())
	}
	if reg.TaskCompletedStatus() != "Выполнена" {
		t.Fatalf("expected TaskCompletedStatus 'Выполнена' from internal_name Resolved, got %q", reg.TaskCompletedStatus())
	}
	if got := reg.TicketEmoji("Открыта"); got != "🔴" {
		t.Fatalf("expected 🔴 for Открыта, got %q", got)
	}
	if got := reg.TicketEmoji("Назначена"); got != "🟠" {
		t.Fatalf("expected 🟠 for Назначена, got %q", got)
	}
	if got := reg.TicketEmoji("В работе"); got != "🔥" {
		t.Fatalf("expected 🔥 for В работе, got %q", got)
	}
	if got := reg.TicketEmoji("Запланирована"); got != "" {
		t.Fatalf("expected empty emoji for Запланирована (Onhold), got %q", got)
	}
	if got := reg.TaskEmoji("Запланирована"); got != "" {
		t.Fatalf("expected empty task emoji for Запланирована (Onhold), got %q", got)
	}
	if got := reg.TicketEmoji("Выполнена"); got != "⚪" {
		t.Fatalf("expected ⚪ for Выполнена (Resolved), got %q", got)
	}
	if got := reg.TaskEmoji("Выполнена"); got != "⚪" {
		t.Fatalf("expected ⚪ task emoji for Выполнена (Resolved), got %q", got)
	}
	if got := reg.TicketEmoji("Запрос разработчикам"); got != "⏳" {
		t.Fatalf("expected ⏳ for stop_timer custom status, got %q", got)
	}
	taskOpts := reg.TaskOptions()
	if len(taskOpts) != 6 || taskOpts[0].Name != "Открыта" || taskOpts[1].Name != "В работе" {
		t.Fatalf("unexpected auto-derived task options: %+v", taskOpts)
	}
	if opt6, ok := reg.ResolveTaskCode("6"); !ok || opt6.Name != "В работе" {
		t.Fatalf("expected synced status ID '6' to work as task status code, got %+v (ok=%v)", opt6, ok)
	}
	if opt3, ok := reg.ResolveTaskCode("3"); !ok || opt3.Name != "Запланирована" || opt3.Emoji != "" || !opt3.NoEmoji {
		t.Fatalf("expected synced status ID '3' (Запланирована) to have NoEmoji=true and empty emoji, got %+v (ok=%v)", opt3, ok)
	}
	if opt4, ok := reg.ResolveTaskCode("4"); !ok || opt4.Name != "Выполнена" || opt4.Emoji != "⚪" || opt4.NoEmoji {
		t.Fatalf("expected synced status ID '4' (Выполнена) to have emoji ⚪ and NoEmoji=false, got %+v (ok=%v)", opt4, ok)
	}

	// 2. Partial override in config.json customizes emoji by ID (including explicit "" to disable emoji) without wiping terminal flag
	ovCfg, err := ParseInstanceConfig([]byte(`{
		"statuses": {
			"tickets": [
				{"id": "2", "emoji": ""},
				{"id": "301", "emoji": "💻"},
				{"id": "4", "emoji": "🎉"}
			]
		}
	}`))
	if err != nil {
		t.Fatalf("ParseInstanceConfig override failed: %v", err)
	}
	ovReg := ovCfg.BuildStatusRegistry(synced)
	if got := ovReg.TicketEmoji("Открыта"); got != "" {
		t.Fatalf("expected overridden empty emoji for id 2, got %q", got)
	}
	if got := ovReg.TicketEmoji("Запрос разработчикам"); got != "💻" {
		t.Fatalf("expected overridden emoji 💻 for id 301, got %q", got)
	}
	if got := ovReg.TicketEmoji("Выполнена"); got != "🎉" {
		t.Fatalf("expected overridden emoji 🎉 for id 4, got %q", got)
	}
	if len(ovReg.ExcludedOpenTicketStatuses()) != 3 {
		t.Fatalf("expected terminal flag on id 4 to be preserved, got %+v", ovReg.ExcludedOpenTicketStatuses())
	}
}

func TestUIConfig_CoreModulesLabels(t *testing.T) {
	ic, err := ParseInstanceConfig([]byte(`{
		"$schema": "./config.schema.json",
		"core": {
			"ticket_list": {
				"filters": ["grp", "my"],
				"default_filter": "grp",
				"bucket_pages": 6,
				"cache_ttl_seconds": 45
			}
		},
		"modules": {
			"tasks": {
				"capabilities": {
					"delete": false
				},
				"flows": {
					"mark_done_require_description": false,
					"delete_confirm": false,
					"after_create": "task_list"
				},
				"layouts": {
					"task_detail": [
						["mark_done", "status"],
						["owner", "description"]
					]
				}
			},
			"files": {
				"enabled": false
			},
			"conversation": {
				"cache_ttl_seconds": 60,
				"flows": {
					"default_visibility": "public"
				}
			}
		},
		"labels": {
			"tasks": "📋 Задачи",
			"task_detail.mark_done": "✅ Готово",
			"filter.grp": "Мои группы"
		}
	}`))
	if err != nil {
		t.Fatalf("ParseInstanceConfig failed: %v", err)
	}

	ui := ic.UIConfig()
	if ui.DefaultFilter() != sdp.FilterMyGroups || ui.IsFilterEnabled(sdp.FilterUnassigned) {
		t.Fatalf("unexpected filter config: default=%q allowed=%+v", ui.DefaultFilter(), ui.AllowedFilters())
	}
	if ui.NormalizeFilter(sdp.FilterUnassigned) != sdp.FilterMyGroups {
		t.Fatalf("expected disabled filter to normalize to default 'grp', got %q", ui.NormalizeFilter(sdp.FilterUnassigned))
	}
	if ui.Features.TasksDelete || !ui.Features.TasksCreate {
		t.Fatalf("unexpected tasks feature flags: %+v", ui.Features)
	}
	if ui.ModuleCapability(ModuleTasks, "delete") || !ui.ModuleCapability(ModuleTasks, "create") {
		t.Fatalf("unexpected ModuleCapability results for tasks")
	}
	if ui.Features.FilesEnabled || ui.ModuleEnabled(ModuleFiles) {
		t.Fatalf("expected FilesEnabled=false when overridden, got true")
	}
	if ui.Features.ConversationCacheTTL != 60*time.Second || ui.ModuleCacheTTL(ModuleConversation) != 60*time.Second {
		t.Fatalf("expected conversation cache_ttl_seconds=60s, got %v", ui.Features.ConversationCacheTTL)
	}
	if ui.Flows.TaskMarkDoneRequireDescription || ui.Flows.TaskDeleteConfirm || ui.Flows.TaskAfterCreate != AfterCreateTaskList {
		t.Fatalf("unexpected tasks flow flags: %+v", ui.Flows)
	}
	if ui.Flows.ConversationDefaultVisibility != NoteVisibilityPublic {
		t.Fatalf("expected public note visibility, got %q", ui.Flows.ConversationDefaultVisibility)
	}
	if ui.HasScreenAction(ScreenTaskDetail, ActionEdit) || !ui.HasScreenAction(ScreenTaskDetail, ActionStatus) {
		t.Fatalf("unexpected flattened task_detail grid: %+v", ui.ScreenGrid(ScreenTaskDetail))
	}
	if got := ui.Label(ScreenTicketDetail, ActionTasks, "Tasks"); got != "📋 Задачи" {
		t.Fatalf("expected global action label override, got %q", got)
	}
	if got := ui.Label(ScreenTaskDetail, ActionMarkDone, "Mark as Done"); got != "✅ Готово" {
		t.Fatalf("expected screen-scoped label override, got %q", got)
	}
	if got := ui.FilterLabel(sdp.FilterMyGroups); got != "Мои группы" {
		t.Fatalf("expected custom filter label, got %q", got)
	}
	if ui.ListBucketPages() != 6 || ui.ListCacheTTL() != 45*time.Second {
		t.Fatalf("expected bucket_pages=6 and cache_ttl_seconds=45s, got pages=%d ttl=%v", ui.ListBucketPages(), ui.ListCacheTTL())
	}

	defUI := DefaultUIConfig()
	if defUI.ListBucketPages() != DefaultListBucketPages || defUI.ListCacheTTL() != DefaultListCacheTTLSeconds*time.Second {
		t.Fatalf("unexpected default bucket cache settings: pages=%d ttl=%v", defUI.ListBucketPages(), defUI.ListCacheTTL())
	}

	disabledIC, err := ParseInstanceConfig([]byte(`{"core":{"ticket_list":{"cache_ttl_seconds":0}}}`))
	if err != nil {
		t.Fatalf("expected cache_ttl_seconds=0 to be valid: %v", err)
	}
	if disabledIC.UIConfig().ListCacheTTL() != 0 {
		t.Fatalf("expected ListCacheTTL=0 when disabled, got %v", disabledIC.UIConfig().ListCacheTTL())
	}
}

func TestLoadFromEnv_DefaultsAndValidKeys(t *testing.T) {
	cfgPath := writeTempConfigJSON(t, sampleConfigJSON)
	hexKey := hex.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	env := map[string]string{
		"TELEGRAM_BOT_TOKEN":   "123:ABC",
		"SDP_BASE_URL":         "https://sdp.local/",
		"SDP_SERVICE_TOKEN":    "svc-token",
		"SDP_TELEGRAM_FIELD":   "udf_sline_tg_id",
		"TOKEN_ENCRYPTION_KEY": hexKey,
		"CONFIG_PATH":          cfgPath,
	}

	cfg, err := LoadFromEnv(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.SDPBaseURL != "https://sdp.local" {
		t.Errorf("expected trailing slash trimmed, got %q", cfg.SDPBaseURL)
	}
	if cfg.DBPath != "./data/bot.db" {
		t.Errorf("expected default DBPath, got %q", cfg.DBPath)
	}
	if cfg.ConfigPath != cfgPath {
		t.Errorf("expected ConfigPath %q, got %q", cfgPath, cfg.ConfigPath)
	}
	if cfg.RequestsPerPage != 8 {
		t.Errorf("expected default RequestsPerPage 8, got %d", cfg.RequestsPerPage)
	}
	if cfg.BotMode != BotModePolling {
		t.Errorf("expected default BotModePolling, got %q", cfg.BotMode)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("expected LevelInfo, got %v", cfg.LogLevel)
	}

	reg := cfg.Instance.StatusRegistry()
	optIP, ok := reg.ResolveTaskCode("s0")
	if !ok || optIP.Name != "In Progress" || optIP.Emoji != "🔧" {
		t.Fatalf("expected auto-code s0 and inherited emoji for In Progress, got %+v (ok=%v)", optIP, ok)
	}
	if got := reg.TaskEmoji("Closed"); got != "⚫" {
		t.Fatalf("expected Closed task status to inherit ⚫ from statuses.tickets, got %q", got)
	}
	if !reg.IsTaskTerminal("Closed") {
		t.Fatal("expected Closed task status to inherit Terminal=true from statuses.tickets")
	}

	fields301 := cfg.Instance.TemplateFields()["301"]
	if len(fields301) != 2 || fields301[0].Label != "Contract" || fields301[1].Label != "udf_sline_2103" {
		t.Fatalf("unexpected template 301 fields: %+v", fields301)
	}
	tmplGrid := cfg.Instance.UIConfig().TicketDetailGrid("301")
	if len(tmplGrid) != 1 || len(tmplGrid[0]) != 1 || tmplGrid[0][0] != ActionTasks {
		t.Fatalf("unexpected template 301 layout: %+v", tmplGrid)
	}

	// Test base64 key + webhook mode
	env["TOKEN_ENCRYPTION_KEY"] = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	env["BOT_MODE"] = "webhook"
	env["WEBHOOK_URL"] = "https://bot.example.com/webhook"
	env["REQUESTS_PER_PAGE"] = "15"
	env["SDP_INSECURE_TLS"] = "true"
	env["LOG_LEVEL"] = "debug"

	cfg2, err := LoadFromEnv(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("unexpected error with base64/webhook: %v", err)
	}
	if cfg2.BotMode != BotModeWebhook || cfg2.RequestsPerPage != 15 || !cfg2.SDPInsecureTLS || cfg2.LogLevel != slog.LevelDebug {
		t.Errorf("unexpected parsed config: %+v", cfg2)
	}
}

func TestLoadFromEnv_ValidationErrors(t *testing.T) {
	cfgPath := writeTempConfigJSON(t, sampleConfigJSON)
	base := map[string]string{
		"TELEGRAM_BOT_TOKEN":   "123:ABC",
		"SDP_BASE_URL":         "https://sdp.local",
		"SDP_SERVICE_TOKEN":    "svc-token",
		"SDP_TELEGRAM_FIELD":   "udf_sline_tg_id",
		"TOKEN_ENCRYPTION_KEY": "0123456789abcdef0123456789abcdef",
		"CONFIG_PATH":          cfgPath,
	}

	cases := []struct {
		name     string
		override map[string]string
	}{
		{"missing bot token", map[string]string{"TELEGRAM_BOT_TOKEN": ""}},
		{"missing base url", map[string]string{"SDP_BASE_URL": ""}},
		{"missing service token", map[string]string{"SDP_SERVICE_TOKEN": ""}},
		{"missing tg field", map[string]string{"SDP_TELEGRAM_FIELD": ""}},
		{"bad encryption key", map[string]string{"TOKEN_ENCRYPTION_KEY": "too-short"}},
		{"bad requests per page", map[string]string{"REQUESTS_PER_PAGE": "0"}},
		{"bad bot mode", map[string]string{"BOT_MODE": "invalid"}},
		{"webhook without url", map[string]string{"BOT_MODE": "webhook"}},
		{"missing config file", map[string]string{"CONFIG_PATH": filepath.Join(t.TempDir(), "nonexistent.json")}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadFromEnv(func(k string) string {
				if v, ok := tc.override[k]; ok {
					return v
				}
				return base[k]
			})
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestParseInstanceConfig_ValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		json string
	}{
		{"invalid json", `{`},
		{"trailing json", `{} {"extra":true}`},
		{"unknown root field", `{"unknown":1}`},
		{"legacy features rejected", `{"features":{"tasks":{"enabled":true}}}`},
		{"empty ticket status identifier", `{"statuses":{"tickets":[{"name":" "}]}}`},
		{"duplicate ticket status", `{"statuses":{"tickets":[{"name":"Open"},{"name":"open"}]}}`},
		{"duplicate ticket id", `{"statuses":{"tickets":[{"id":"1"},{"id":"1"}]}}`},
		{"invalid ticket code", `{"statuses":{"tickets":[{"id":"1","code":"bad:code"}]}}`},
		{"explicit empty task options", `{"statuses":{"tasks":{"options":[]}}}`},
		{"task code with colon", `{"statuses":{"tasks":{"options":[{"code":"a:b","name":"Open"}]}}}`},
		{"duplicate task code", `{"statuses":{"tasks":{"options":[{"code":"op","name":"Open"},{"code":"op","name":"Done"}]}}}`},
		{"duplicate task name", `{"statuses":{"tasks":{"options":[{"name":"Open"},{"name":"OPEN"}]}}}`},
		{"empty template id", `{"templates":{" ":{"fields":[{"field":"udf_1"}]}}}`},
		{"empty template field", `{"templates":{"301":{"fields":[{"field":" "}]}}}`},
		{"invalid template layout action", `{"templates":{"301":{"layout":[["unknown_btn"]]}}}`},
		{"unknown filter", `{"core":{"ticket_list":{"filters":["bogus"]}}}`},
		{"duplicate filter", `{"core":{"ticket_list":{"filters":["my","my"]}}}`},
		{"default filter not enabled", `{"core":{"ticket_list":{"filters":["my"],"default_filter":"un"}}}`},
		{"bucket_pages zero", `{"core":{"ticket_list":{"bucket_pages":0}}}`},
		{"bucket_pages too large", `{"core":{"ticket_list":{"bucket_pages":101}}}`},
		{"negative core cache_ttl_seconds", `{"core":{"ticket_list":{"cache_ttl_seconds":-1}}}`},
		{"core cache_ttl_seconds too large", `{"core":{"ticket_list":{"cache_ttl_seconds":3601}}}`},
		{"unknown module", `{"modules":{"bogus_mod":{"enabled":true}}}`},
		{"unknown module envelope field", `{"modules":{"tasks":{"extra_key":true}}}`},
		{"negative module cache_ttl_seconds", `{"modules":{"conversation":{"cache_ttl_seconds":-1}}}`},
		{"module cache_ttl_seconds too large", `{"modules":{"conversation":{"cache_ttl_seconds":3601}}}`},
		{"unknown module capability", `{"modules":{"tasks":{"capabilities":{"bogus_cap":true}}}}`},
		{"unknown flow key on module", `{"modules":{"tasks":{"flows":{"bogus_flow":true}}}}`},
		{"flow key on module without flows", `{"modules":{"files":{"flows":{"bogus_flow":true}}}}`},
		{"invalid after_create flow", `{"modules":{"tasks":{"flows":{"after_create":"nowhere"}}}}`},
		{"invalid note visibility", `{"modules":{"conversation":{"flows":{"default_visibility":"secret"}}}}`},
		{"cross-module screen ownership violation", `{"modules":{"tasks":{"layouts":{"conversation_list":[["add_note"]]}}}}`},
		{"unknown screen in module layouts", `{"modules":{"tasks":{"layouts":{"nonexistent_screen":[["add"]]}}}}`},
		{"unknown screen action", `{"modules":{"tasks":{"layouts":{"task_detail":[["nonexistent"]]}}}}`},
		{"duplicate screen action", `{"modules":{"tasks":{"layouts":{"task_detail":[["edit","edit"]]}}}}`},
		{"empty label value", `{"labels":{"tasks":"   "}}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseInstanceConfig([]byte(tc.json)); err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
		})
	}
}

func TestRegisterModuleConfigSpec_PlugAndPlayModule(t *testing.T) {
	RegisterModuleConfigSpec(ModuleConfigSpec{
		Name:         "worklogs_test",
		Capabilities: []string{"add_worklog", "export"},
		Screens: []ScreenSpec{
			{
				Screen:         "worklog_list_test",
				AllowedActions: []string{"add_worklog", "export"},
				DefaultGrid:    [][]string{{"add_worklog"}},
				ParentActions: map[string][]string{
					ScreenTicketDetail: {"worklogs_test"},
				},
			},
		},
	})

	// 1. DefaultUIConfig automatically picks up the registered module defaults.
	defUI := DefaultUIConfig()
	if !defUI.ModuleEnabled("worklogs_test") || defUI.ModuleCacheTTL("worklogs_test") != 0 || !defUI.ModuleCapability("worklogs_test", "export") {
		t.Fatalf("expected custom module defaults enabled=true ttl=0 export=true")
	}
	if defGrid := defUI.ScreenGrid("worklog_list_test"); !reflect.DeepEqual(defGrid, [][]string{{"add_worklog"}}) {
		t.Fatalf("expected DefaultGrid [[add_worklog]], got %+v", defGrid)
	}

	// 2. config.json can configure modules.worklogs_test and place its parent action on core.ticket_detail.layout.
	ic, err := ParseInstanceConfig([]byte(`{
		"core": {
			"ticket_detail": {
				"layout": [
					["tasks"],
					["worklogs_test"]
				]
			}
		},
		"modules": {
			"worklogs_test": {
				"enabled": true,
				"cache_ttl_seconds": 30,
				"capabilities": {
					"export": false
				},
				"layouts": {
					"worklog_list_test": [
						["add_worklog", "export"]
					]
				}
			}
		}
	}`))
	if err != nil {
		t.Fatalf("expected custom ModuleConfigSpec config to validate cleanly, got: %v", err)
	}
	ui := ic.UIConfig()
	if ui.ModuleCacheTTL("worklogs_test") != 30*time.Second || ui.ModuleCapability("worklogs_test", "export") || !ui.ModuleCapability("worklogs_test", "add_worklog") {
		t.Fatalf("unexpected custom module resolved state: ttl=%v export=%v add=%v",
			ui.ModuleCacheTTL("worklogs_test"),
			ui.ModuleCapability("worklogs_test", "export"),
			ui.ModuleCapability("worklogs_test", "add_worklog"),
		)
	}
	if got := ui.ScreenGrid("worklog_list_test"); !reflect.DeepEqual(got, [][]string{{"add_worklog", "export"}}) {
		t.Fatalf("unexpected overridden module grid: %+v", got)
	}

	// 3. Screen ownership and capability strictness still apply to custom modules.
	if _, err := ParseInstanceConfig([]byte(`{"modules":{"worklogs_test":{"layouts":{"task_list":[["add"]]}}}}`)); err == nil {
		t.Fatal("expected error when custom module configures a screen owned by tasks")
	}
	if _, err := ParseInstanceConfig([]byte(`{"modules":{"worklogs_test":{"layouts":{"worklog_list_test":[["bogus_action"]]}}}}`)); err == nil {
		t.Fatal("expected error for unregistered action ID on custom screen")
	}
	if _, err := ParseInstanceConfig([]byte(`{"modules":{"worklogs_test":{"capabilities":{"bogus_cap":true}}}}`)); err == nil {
		t.Fatal("expected error for unregistered capability on custom module")
	}
}
