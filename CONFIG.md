# `bot-go` Configuration Standard (`config.json` v1)

This document is the normative specification for `config.json`. It defines the root document structure, the universal plug-and-play module contract, validation rules, caching defaults, and the checklist for authoring new modules.

An accompanying Draft 2020-12 JSON Schema is shipped at [`config.schema.json`](./config.schema.json). Add `"$schema": "./config.schema.json"` to `config.json` for editor validation and autocomplete.

---

## 1. Design Principles

1. **Zero-Config Valid**: Every root key is optional. `{}` is a valid configuration that runs with canonical built-in defaults.
2. **Fail-Fast Strictness**: Unknown keys at **any** nesting depth, unknown module names, unknown capability keys, out-of-range cache TTLs, invalid enum values, or screen layouts placed under the wrong module cause startup to fail immediately with an exact JSON path error.
3. **Host vs. Module Separation**: Built-in host screens (`ticket_list`, `ticket_detail`) live under `"core"`. Every pluggable feature module lives in a single self-contained block under `"modules.<name>"`.
4. **Cache Policy**: By default, **only `core.ticket_list` caches (`90s`)**. Every pluggable module defaults to `cache_ttl_seconds: 0` (live SupportCenter Plus API reads).
5. **Canonical Snake-Case Identifiers**: Module names, parent action IDs, and owned screen prefixes share one root (`tasks` → `task_list` / `task_detail` / `task_edit`; `conversation` → `conversation_list` / `conversation_detail`; `files` → `file_list`).

---

## 2. Root Document Anatomy

| Root Key | Type | Required | Purpose |
| :--- | :---: | :---: | :--- |
| `$schema` | `string` | No | JSON Schema path or URI (`"./config.schema.json"`). |
| `statuses` | `object` | No | Optional `tickets` (`[]TicketStatusConfig`) and `tasks` (`TaskStatusesConfig`) overrides layered on top of `/api/v3/statuses`. |
| `templates` | `map<id, object>` | No | Per-SDP-template custom `fields` and optional `layout` override for `ticket_detail`. |
| `core` | `object` | No | Built-in host screens: `ticket_list` and `ticket_detail`. |
| `modules` | `map<name, ModuleEnvelope>` | No | Self-contained configuration per pluggable module. |
| `labels` | `map<key, string>` | No | UI label overrides (`"<screen>.<action>"`, `"<action>"`, `"filter.<code>"`). |

---

## 3. Core Host Screens (`core`)

### `core.ticket_list`
| Field | Type | Default | Constraints |
| :--- | :---: | :---: | :--- |
| `filters` | `string[]` | `["my", "un", "grp"]` | Unique values from `my`, `un`, `grp`. |
| `default_filter` | `string` | First item in `filters` (`"my"`) | Must be present in `filters`. |
| `bucket_pages` | `int` | `8` | `1..100` UI pages fetched per SDP bucket. |
| `cache_ttl_seconds` | `int` | `90` | `0..3600` seconds (`0` disables caching). |
| `layout` | `string[][]` | `[["add_ticket"]]` | Allowed actions: `add_ticket`. |

### `core.ticket_detail`
| Field | Type | Default |
| :--- | :---: | :--- |
| `layout` | `string[][]` | `[["assign_me", "edit"], ["tasks"], ["conversation"], ["files"], ["resolution"]]` |

Allowed actions on `ticket_detail`: `assign_me`, `edit`, `status`, `technician`, `tasks`, `conversation`, `files`, `resolution`, plus any parent action contributed by a custom registered module.

---

## 4. The Universal `ModuleEnvelope` Contract (`modules.<name>`)

Every entry under `"modules.<name>"` **must** conform to the exact same 5-field envelope:

```json
{
  "enabled": true,
  "cache_ttl_seconds": 0,
  "capabilities": { "<cap_key>": true },
  "flows": { "<flow_key>": "<value>" },
  "layouts": {
    "<owned_screen_key>": [
      ["<action_id>"]
    ]
  }
}
```

### Normative Rules
1. **Only these 5 fields** are permitted inside `modules.<name>`.
2. **`enabled`** (`bool`, default `true`): Master toggle for the module. When `false`, the module is hidden from parent screens and its callbacks return an alert.
3. **`cache_ttl_seconds`** (`int`, `0..3600`, default `0`): Optional per-module cache TTL. `0` disables caching.
4. **`capabilities`** (`map<string, bool>`): Granular boolean toggles declared in the module's `ModuleConfigSpec.Capabilities`. All declared capabilities default to `true`; unknown capability keys are rejected.
5. **`flows`** (`object`): Module-specific workflow rules decoded strictly (`DisallowUnknownFields`) by `ModuleConfigSpec.DecodeFlows`.
6. **`layouts`** (`map<screen, string[][]>`): 2D action button grids strictly scoped to screens **owned by `<name>`**. Referencing a screen owned by another module (e.g. `conversation_list` inside `modules.tasks.layouts`) is a validation error.

---

## 5. Built-In Modules Reference

| Module ID | Capabilities (default `true`) | Flows (with defaults) | Owned Screens & Allowed Actions |
| :--- | :--- | :--- | :--- |
| `ticket_create` | *(none)* | *(none)* | *(none; contributes `add_ticket` to `ticket_list`)* |
| `ticket_edit` | `assign_me`, `edit_status`, `edit_technician` | `assign_me_confirm` (`false`), `allow_unassign` (`true`) | `ticket_edit`: `status`, `technician` |
| `tasks` | `create`, `mark_done`, `edit_status`, `edit_owner`, `edit_description`, `delete` | `mark_done_require_description` (`true`), `delete_confirm` (`true`), `after_create` (`"task_detail"` \| `"task_list"`) | `task_list`: `add`<br>`task_detail`: `mark_done`, `files`, `edit`, `status`, `owner`, `description`, `delete`<br>`task_edit`: `owner`, `status`, `description`, `delete` |
| `conversation` | `add_note`, `reply` | `default_visibility` (`"private"` \| `"public"`), `confirm_reply` (`true`), `reply_id_delimiter` (`"##"`) | `conversation_list`: `add_note`, `reply`<br>`conversation_detail`: `files`, `reply` |
| `files` | *(none)* | *(none)* | `file_list`: `download_all` *(contributes `files` to `ticket_detail`, `task_detail`, `conversation_detail`, `resolution_detail`)* |
| `resolution` | `edit` | `transition_status` (`""`), `confirm_resolve` (`true`) | `resolution_detail`: `files`, `edit`, `resolve` |

---

## 6. Templates (`templates.<id>`) & Labels (`labels`)

- **`templates.<id>`**:
  - `name` (`string`, optional): Informational label.
  - `fields` (`[]object`, optional): `[{ "field": "<udf_key>", "label": "<display_label>" }]` shown on Ticket Detail.
  - `layout` (`string[][]`, optional): Overrides `core.ticket_detail.layout` for tickets using template `<id>`.
- **`labels`**:
  - Resolution precedence for action buttons: `"<screen>.<action>"` → `"<action>"` → built-in default.
  - Shared navigation keys: `filter`, `refresh`, `back`, `cancel`, `close`.
  - Ticket list filter labels: `"filter.my"`, `"filter.un"`, `"filter.grp"`.

---

## 7. Authoring a New Pluggable Module (Checklist)

To add a new module (e.g. `worklogs`) without modifying `internal/config`:

1. **Register its config spec in `init()`**:
   ```go
   func init() {
       config.RegisterModuleConfigSpec(config.ModuleConfigSpec{
           Name:         "worklogs",
           Capabilities: []string{"add", "delete"},
           Screens: []config.ScreenSpec{
               {
                   Screen:         "worklog_list",
                   AllowedActions: []string{"add"},
                   DefaultGrid:    [][]string{{"add"}},
                   ParentActions:  map[string][]string{config.ScreenTicketDetail: {"worklogs"}},
               },
           },
       })
   }
   ```
2. **Read config generically via `UIConfig`**:
   - `ui.ModuleEnabled("worklogs")`
   - `ui.ModuleCacheTTL("worklogs")`
   - `ui.ModuleCapability("worklogs", "add")`
   - `ui.ScreenGrid("worklog_list")`
3. **Implement `bot.Module` (+ `ModuleGate`, `UIConfigurable`, `DetailActionProvider` / `ListActionProvider` / `TextInputProvider`)** and append its factory to `DefaultModules()` in `internal/bot/module.go`.
4. **Update `config.schema.json`** (optional, for typed IDE autocomplete beyond the generic `ModuleEnvelope` fallback).
