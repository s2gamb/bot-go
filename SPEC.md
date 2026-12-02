# Technical Specification: SupportCenter / ServiceDesk Plus Telegram Bot (`bot-go`)

## 1. Overview & Design Principles

`bot-go` is a Go-based Telegram bot for internal IT and Customer Support technicians to browse, inspect, and act on tickets and tasks in **ManageEngine SupportCenter Plus / ServiceDesk Plus (On-Premise)** via private 1-on-1 Telegram DMs.

### 1.1 Core Principles
- **Per-Technician Effective RBAC**: Every ticket/task read and write executes using the authenticated technician's own SupportCenter `authtoken`. SupportCenter Plus enforces the technician's exact role, account/site scope, and support-group permissions.
- **Zero-Config Instance Discovery**: On startup (and via the `sync-groups` CLI), the bot uses the service token to pre-sync support-group memberships (`/api/v3/support_groups`), active support reps (`/api/v3/technicians`), and request statuses (`/api/v3/statuses`) into SQLite—automatically deriving terminal status exclusions (`!in_progress`), status emojis (`internal_name` / `stop_timer` / `color`), compact status IDs, and default task lifecycle statuses for any instance language.
- **Single-Message Inline SPA UX**: Browsing, filtering, pickers, and sub-dialogs operate in place by editing the active bot message (`EditMessageText`), automatically cleaning up ephemeral user text inputs (`DeleteMessage`) and treating unchanged `Refresh` clicks as clean no-ops.
- **Plug-and-Play Declarative `config.json`**: A single optional-override `config.json` controls status/emoji overrides, per-template extra fields, granular feature flags (`features`), workflow rules (`flows`), 2D screen action grids (`layouts`), per-template layout overrides, and custom button/filter labels—allowing different bot deployments to vary menus and flows with zero code changes.

---

## 2. Technology Stack

- **Language**: Go `1.25.5` (`github.com/s2gamb/bot-go`)
- **Telegram Bot Framework**: `github.com/go-telegram/bot` (`v1.28.0+`)
- **SupportCenter Plus Client**: `github.com/s2gamb/bot-go/pkg/sdp`
- **Database**: Embedded SQLite via pure-Go `modernc.org/sqlite` (WAL mode, `CGO_ENABLED=0`)
- **Encryption**: AES-256-GCM for encrypting per-technician `authtoken` credentials at rest
- **HTML Sanitization**: `golang.org/x/net/html` converting SupportCenter HTML into safe Telegram HTML

---

## 3. Architecture & Package Layout

```text
bot-go/
├── cmd/
│   ├── bot/
│   │   └── main.go              # Entrypoint, startup reference sync, polling/webhook lifecycle
│   └── sync-groups/
│       └── main.go              # Standalone CLI syncing groups, support reps & statuses into SQLite
├── internal/
│   ├── config/
│   │   ├── config.go            # Environment variable configuration & validation
│   │   ├── instance.go          # Single-file config.json parser & synced StatusRegistry builder
│   │   ├── screens.go           # Self-registering ScreenSpec catalog & dynamic layouts JSON codec
│   │   └── ui.go                # Declarative features, flows, screen action grids & label overrides
│   ├── crypto/
│   │   └── aesgcm.go            # AES-256-GCM authenticated encryption for stored tokens
│   ├── store/
│   │   ├── sqlite.go            # SQLite connection, WAL pragmas, schema migrations
│   │   ├── technicians.go       # Linked technician records & encrypted personal tokens
│   │   ├── groups.go            # Synced technician <-> support group memberships
│   │   ├── support_reps.go      # Synced active support reps (alphabetical pagination)
│   │   └── statuses.go          # Synced /api/v3/statuses cache
│   ├── sdp/
│   │   ├── service.go           # Service-token sync methods + per-technician API operations
│   │   ├── downloads.go         # Bounded (<=50 MB) SSRF-safe attachment, URL & inline image downloads
│   │   ├── conversations.go     # Parallel start_index timeline merge, detail fetch, AddNote & Reply
│   │   ├── filters.go           # Ticket list filter presets -> sdp.ListOptions / SearchCriterion
│   │   └── statuses.go          # StatusRegistry, emoji inference, compact status picker codes
│   ├── bot/
│   │   ├── router.go            # DM-only & auth middleware, module registration & media close
│   │   ├── module.go            # Plug-and-play Module, ModuleFactory, UIConfigurable & ModuleGate
│   │   ├── menu.go              # Universal 4-zone grid compiler, paginator & EditOrSendMessage
│   │   ├── callback.go          # Compact stateless callback_data codecs (<= 64 bytes)
│   │   ├── dialog.go            # Ephemeral TTL-backed PendingDialog state for text inputs
│   │   ├── list_cache.go        # Per-technician, per-filter ticket bucket session cache
│   │   ├── timeline_cache.go    # Per-technician, per-ticket 60s merged timeline session cache
│   │   ├── media.go             # Shared MediaItem collector, 4-zone file picker & smart Telegram sender
│   │   ├── auth_handler.go      # /auth <token>, /logout, /help, identity verification
│   │   ├── list_handler.go      # /start, 4-zone Ticket List & Filter Picker dialog
│   │   ├── detail_handler.go    # Ticket Detail view + DetailActionProvider & ListActionProvider
│   │   ├── attachments_action.go# Ticket attachments & inline images provider ("a:att:...")
│   │   ├── conversations_action.go # Unified Notes & Conversations timeline, detail, AddNote & Reply ("a:nts:...")
│   │   ├── tasks_action.go      # Tasks module (list, detail, files, create, complete, edit, delete)
│   │   ├── status_picker.go     # Reusable inline status selector keyboard
│   │   └── tech_picker.go       # Reusable paginated support-rep selector keyboard
│   └── format/
│       ├── html.go              # SupportCenter HTML -> Telegram HTML sanitizer & [Image #N] extractor
│       ├── ticket.go            # Ticket button labels, template UDF extraction, file summary & detail
│       ├── notes.go             # Timeline labels, entry detail, note prompt & reply preview formatters
│       └── tasks.go             # Task button labels, list header, file summary & detail formatter
├── config.json                  # Instance overrides, template fields, features, flows & layouts
├── Dockerfile
├── docker-compose.yml
└── SPEC.md
```

---

## 4. Authentication, Authorization & Reference Sync

### 4.1 Two-Token Security Model
1. **Service Token (`SDP_SERVICE_TOKEN`)**:
   - Used **only** for background/startup metadata discovery and identity lookup:
     - `Technicians.FindByField` matching Telegram User ID against `SDP_TELEGRAM_FIELD`.
     - `SupportGroups.List` / `SupportGroups.Get` populating `technician_groups`.
     - `Technicians.List` populating active assignable `support_reps`.
     - `Statuses.List` (`/api/v3/statuses`) populating non-deleted `request_statuses`.
   - **Never** used to list, read, or mutate tickets/tasks on behalf of users.
2. **Technician Token (User-Provided)**:
   - Technicians run `/auth <authtoken>` in a private 1-on-1 DM.
   - The bot **immediately deletes** the `/auth` message from chat history, verifies the user's Telegram ID exists on exactly one technician profile in SupportCenter, validates the `authtoken` against `/api/v3/requests`, and stores the token encrypted with AES-256-GCM (`TOKEN_ENCRYPTION_KEY`) in SQLite.
   - Updates outside private DMs (`ChatTypePrivate`) are rejected. Any `401`/`403`/invalid-key response from SupportCenter prompts re-authentication via `/auth <new_token>`.

### 4.2 Commands
- `/start` — Opens the Ticket List screen on the configured `features.ticket_list.default_filter` (default: `my`, page 1).
- `/auth <token>` — Validates and stores the technician's personal SupportCenter API token (deletes the user's message).
- `/logout` — Clears active dialogs and deletes the technician's stored token from SQLite.
- `/cancel` — Aborts any active `PendingDialog` text-input prompt and returns to the originating screen.
- `/help` — Displays usage instructions.

### 4.3 SQLite Schema

```sql
CREATE TABLE IF NOT EXISTS technicians (
    telegram_user_id    INTEGER PRIMARY KEY,
    sdp_technician_id   TEXT NOT NULL,
    sdp_technician_name TEXT NOT NULL,
    encrypted_token     BLOB NOT NULL,
    nonce               BLOB NOT NULL,
    created_at          DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at          DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS technician_groups (
    sdp_technician_id  TEXT NOT NULL,
    support_group_id   TEXT NOT NULL,
    support_group_name TEXT NOT NULL DEFAULT '',
    updated_at         DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (sdp_technician_id, support_group_id)
);

CREATE TABLE IF NOT EXISTS support_reps (
    sdp_technician_id TEXT PRIMARY KEY,
    name              TEXT NOT NULL,
    login_name        TEXT NOT NULL,
    updated_at        DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS request_statuses (
    sdp_status_id TEXT PRIMARY KEY,
    name          TEXT NOT NULL,
    internal_name TEXT NOT NULL DEFAULT '',
    description   TEXT NOT NULL DEFAULT '',
    color         TEXT NOT NULL DEFAULT '',
    in_progress   INTEGER NOT NULL DEFAULT 1,
    stop_timer    INTEGER NOT NULL DEFAULT 0,
    prominent     INTEGER NOT NULL DEFAULT 0,
    updated_at    DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
```

On startup, `cmd/bot` refreshes `technician_groups`, `support_reps`, and `request_statuses` (logging a warning without failing boot if SDP is momentarily unreachable, falling back to cached SQLite rows).

---

## 5. Single-File `config.json` Specification

All sections in `config.json` are optional (`{}` is valid). Unknown JSON fields and trailing tokens are rejected at startup so typos fail fast.

### 5.1 Auto-Synced Statuses & Optional Overrides
From `request_statuses` (`/api/v3/statuses`), `InstanceConfig.BuildStatusRegistry` automatically configures:
- **Code**: `sdp_status_id` (e.g., `"1"`, `"2"`, `"301"`, `"901"`).
- **Terminal / Open-Filter Exclusion**: `!in_progress` (automatically excludes `Resolved`, `Closed`, and `Cancelled` from open ticket lists).
- **Emoji Inference**:
  1. `internal_name`: `Open` → `🔴`, `Assigned` → `🟠`, `In Progress` → `🔥`, `Onhold` → *(no emoji)*, `Resolved` → `⚪`, `Closed` → `⚫`, `Cancelled` → `❌`.
  2. Fallback: `!in_progress` → `⚫`, `stop_timer == true` → `⏳`, hex `color` hue bucket, or `⚪`.
- **Task Defaults**: When `task_statuses` is omitted, `initial` resolves to `internal_name == "Open"`, `completed` resolves to `internal_name == "Resolved"`, and `options` defaults to `[Open, In Progress, Onhold, Resolved, Closed, Cancelled]`.

Optional `ticket_statuses` entries in `config.json` match synced statuses by `id`, `internal_name`, or `name` to override `emoji` (set `"emoji": ""` to disable the emoji), `terminal`, `selectable`, or `code`.

### 5.2 Complete `config.json` Schema

```json
{
  "$schema": "./config.schema.json",
  "statuses": {
    "tickets": [
      { "id": "301", "emoji": "💻" },
      { "id": "601", "emoji": "🟡", "selectable": true }
    ],
    "tasks": {
      "initial": "Open",
      "completed": "Resolved",
      "options": [
        { "code": "op", "name": "Open", "emoji": "🟢" }
      ]
    }
  },
  "templates": {
    "301": {
      "name": "External Link Request",
      "fields": [
        { "field": "udf_sline_2102", "label": "Link" }
      ],
      "layout": [
        ["assign_me", "tasks"]
      ]
    }
  },
  "core": {
    "ticket_list": {
      "filters": ["my", "un", "grp"],
      "default_filter": "my",
      "bucket_pages": 8,
      "cache_ttl_seconds": 90,
      "layout": [["add_ticket"]]
    },
    "ticket_detail": {
      "layout": [
        ["assign_me", "edit"],
        ["tasks"],
        ["conversation"],
        ["files"],
        ["resolution"]
      ]
    }
  },
  "modules": {
    "ticket_create": { "enabled": true },
    "ticket_edit": {
      "enabled": true,
      "capabilities": {
        "assign_me": true,
        "edit_status": true,
        "edit_technician": true
      },
      "flows": {
        "assign_me_confirm": false,
        "allow_unassign": true
      },
      "layouts": {
        "ticket_edit": [["status", "technician"]]
      }
    },
    "tasks": {
      "enabled": true,
      "cache_ttl_seconds": 0,
      "capabilities": {
        "create": true,
        "mark_done": true,
        "edit_status": true,
        "edit_owner": true,
        "edit_description": true,
        "delete": true
      },
      "flows": {
        "mark_done_require_description": true,
        "delete_confirm": true,
        "after_create": "task_detail"
      },
      "layouts": {
        "task_list": [["add"]],
        "task_detail": [
          ["mark_done"],
          ["files"],
          ["edit"],
          ["delete"]
        ],
        "task_edit": [
          ["owner"],
          ["status"],
          ["description"]
        ]
      }
    },
    "conversation": {
      "enabled": true,
      "cache_ttl_seconds": 0,
      "capabilities": {
        "add_note": true,
        "reply": true
      },
      "flows": {
        "default_visibility": "private",
        "confirm_reply": true,
        "reply_id_delimiter": "^@"
      },
      "layouts": {
        "conversation_list": [["add_note"], ["reply"]],
        "conversation_detail": [["files"], ["reply"]]
      }
    },
    "files": {
      "enabled": true,
      "cache_ttl_seconds": 0,
      "layouts": {
        "file_list": [["download_all"]]
      }
    },
    "resolution": {
      "enabled": true,
      "cache_ttl_seconds": 0,
      "capabilities": {
        "edit": true
      },
      "flows": {
        "transition_status": "",
        "confirm_resolve": true
      },
      "layouts": {
        "resolution_detail": [["files"], ["edit", "resolve"]]
      }
    }
  },
  "labels": {
    "tasks": "Tasks",
    "task_detail.mark_done": "Complete",
    "filter.my": "My Open Tickets"
  }
}
```

> **Normative Standard**: See [CONFIG.md](./CONFIG.md) and [config.schema.json](./config.schema.json) for the full `config.json` v1 specification, 5-field `ModuleEnvelope` rules, and module authoring checklist.
> **Defense in Depth**: Disabling a module or capability under `modules.<name>` hides its button from `BuildActionGrid` **and** blocks direct/stale callback execution in the corresponding handler.

---

## 6. Universal 4-Zone Screen Anatomy & Callback Protocol

### 6.1 Universal 4-Zone Screen Layout
Every inline-keyboard screen renders top-to-bottom using the same four zones:

1. **Zone 1 — Content / Choice Rows**: Paginated items or selector options (1 button per row, padded/truncated to 128 runes).
2. **Zone 2 — Paginator Row**: `[ « Prev ]` | `[ Page N ]` (on `N > 1`, jumps to page 1 carrying `returnPage = N`; on page 1, a sequential click returns to `returnPage`, otherwise `noop`) | `[ Next » ]`.
3. **Zone 3 — Configurable Action Grid**: `layouts.<screen>` (`[][]string`) compiled via `BuildActionGrid`—resolving registered/enabled actions, applying `layouts.labels` (`"<screen>.<action>"` → `"<action>"` → default), and compacting empty rows automatically.
4. **Zone 4 — Standardized Navigation Footer**: Structural navigation invariants (`[ Filter: <Name> ▾ ] [ Refresh • ]` on `ticket_list`; `[ Refresh • ] [ « Back ... ]` on sub-screens; `[ Cancel ]` on prompts) ensuring no custom layout can create a dead-end screen.

### 6.2 Canonical Screen Matrix

| Screen Key | Route Prefix | Default Zone 3 Grid | Allowed Action IDs | Zone 4 Footer |
| :--- | :---: | :--- | :--- | :--- |
| `ticket_list` | `l:` / `fp:` / `c:` | `[["add_ticket"]]` | `add_ticket` | `[ Filter: <Name> ▾ ] [ Refresh • ]` |
| `ticket_detail` | `d:` / `a:` | `[["assign_me", "edit"], ["tasks"], ["conversation"], ["files"], ["resolution"]]` | `assign_me`, `edit`, `status`, `technician`, `tasks`, `conversation`, `files`, `resolution` | `[ Refresh • ] [ « Back to List ]` |
| `ticket_edit` *(v2)* | `a:edt:` | `[["status", "technician"]]` | `status`, `technician` | `[ « Back to Ticket ]` |
| `task_list` | `a:tsk:` | `[["add"]]` | `add` | `[ Refresh • ] [ « Back to Ticket ]` |
| `task_detail` | `a:tsk:` | `[["mark_done"], ["files"], ["edit"], ["delete"]]` | `mark_done`, `files`, `edit`, `status`, `owner`, `description`, `delete` | `[ Refresh • ] [ « Back to Tasks ]` + `[ « Back to Ticket ]` |
| `task_edit` | `a:tsk:` | `[["owner"], ["status"], ["description"]]` | `owner`, `status`, `description`, `delete` | `[ « Back to Task ]` |
| `file_list` | `a:att:` / `a:tsk:` / `a:nts:` | `[["download_all"]]` | `download_all` | `[ Refresh • ] [ « Back ... ]` |
| `conversation_list` | `a:nts:` | `[["add_note"], ["reply"]]` | `add_note`, `reply` | `[ Refresh • ] [ « Back to Ticket ]` |
| `conversation_detail` | `a:nts:` | `[["files"], ["reply"]]` | `files`, `reply` | `[ Refresh • ] [ « Back to Conversation ]` + `[ « Back to Ticket ]` |
| `resolution_detail` *(v2)* | `a:res:` | `[["files"], ["edit", "resolve"]]` | `files`, `edit`, `resolve` | `[ Refresh • ] [ « Back to Ticket ]` |

### 6.3 Stateless Callback Wire Protocol (`<= 64` Bytes)

| Prefix | Format | Purpose | Worst-Case Bytes |
| :---: | :--- | :--- | :---: |
| `noop` | `noop` | Non-interactive page indicator | 4 |
| `mc` | `mc` | Dismiss/delete a downloaded media message | 2 |
| `l:` | `l:<filter>:<page>[:<returnPage>\|r]` | Render Ticket List (`my`, `un`, `grp`; `:r` forces live refresh) | <= 16 |
| `fp:` | `fp:<filter>:<page>` | Open Filter Picker | <= 13 |
| `c:` | `c:<id>:<filter>:<page>[:<sub>]` | Root `ListActionProvider` (`c:new:...`) | <= 35 |
| `d:` | `d:<ticketID>:<filter>:<page>` | Open Ticket Detail | <= 22 |
| `a:` | `a:<id>:<ticketID>:<filter>:<page>[:<sub>]` | `DetailActionProvider` (`tsk`, `att`, `edt`, `nts`, `res`) | <= 58 |

---

## 7. Implemented Modules

### 7.1 Ticket List & Filter Picker (`l:`, `fp:`)
- **Filters**: `my` (*My Open Tickets*), `un` (*Unassigned Tickets*), `grp` (*All My Groups* via `technician_groups`), all excluding `StatusRegistry.ExcludedOpenTicketStatuses()`.
- **Bucket Session Caching**: Reads tickets in multi-page buckets (`bucket_pages * REQUESTS_PER_PAGE`, default `8 * 8 = 64`, clamped `<= 100` as an exact multiple of `REQUESTS_PER_PAGE`) and caches slim summaries (`ID`, `Subject`, `StatusName`) per `(telegramUserID, filter, bucketPage)` for a fixed `cache_ttl_seconds` (`90s` default; `0` disables caching). Clicking `Refresh •` (`l:<filter>:<page>:r`) clears that `(user, filter)` bucket set and refetches live; `/start`, `/auth`, `/logout`, SDP auth errors, and `InvalidateListCache` action hooks clear all cached buckets for the user.
- **4-Zone Rendering**:
  1. Ticket buttons (`#<ID> <StatusEmoji> <Subject>`).
  2. Paginator (`alwaysShow = false`, shown only when multiple pages exist).
  3. Zone 3 (`layouts.ticket_list`, default `[["add_ticket"]]`, auto-compacted until `CreateTicketProvider` is registered).
  4. Footer `[ Filter: <Name> ▾ ] [ Refresh • ]` (Filter button omitted automatically if only one filter is enabled in `features.ticket_list.filters`).

### 7.2 Ticket Detail (`d:`)
- Displays clickable web UI link (`WorkOrder.do?woMode=viewWO&woID=<ID>`), Status (with overdue indicator), Priority, Group, Technician, Requester (with VIP `⭐`), Created/Due timestamps, per-template extra UDF/standard fields (`templates[<template.id>].fields`, capped per-field and total to stay `<= 4096` runes), and sanitized HTML description (`Description` or `ShortDescription` fallback).
- Renders Zone 3 via `TicketDetailGrid(templateID)` across registered `DetailActionProvider`s, followed by `[ Refresh • ] [ « Back to List ]`.

### 7.3 Tasks Module (`a:tsk:`)
- **Sub-routes**: `""` / `p:<taskPage>` (list), `add` / `cancel` (create task dialog), `v:<taskID>:<taskPage>` (detail), `at:<taskID>:<taskPage>[:<attPage>]` / `fa:` / `fx:` / `fi:` / `fall:` (task attachments & inline images), `dn:<taskID>:<taskPage>` / `dnc:...` (mark done + optional description prompt), `ed:<taskID>:<taskPage>` (edit menu), `st:...` / `ss:<taskID>:<taskPage>:<code>` (status picker), `ot:<taskID>:<taskPage>:<repPage>` / `os:<taskID>:<taskPage>:<techID|0>` (owner picker), `ds:...` / `dsc:...` (edit description dialog), `dl:...` / `dlc:...` (delete task + optional confirm).
- **Flattened Layout Support**: Placing `status`, `owner`, `description`, or `delete` directly on `layouts.task_detail` (without `edit`) automatically routes sub-dialog `« Back` / `« Cancel` buttons directly back to `Task Detail`.

### 7.4 Attachments & Inline Images (`a:att:`, `mc`, `internal/bot/media.go`)
- **Dynamic Exposure**: `CollectMediaItems` merges explicit SDP `attachments[]` with unique downloadable `<img src="...">` tags extracted from HTML (`data:image/*` URIs, relative SupportCenter paths, and same-host SupportCenter URLs; external tracking URLs and `cid:` references are ignored). When at least one item exists, `📎 Files (N)` renders in Zone 3 on `ticket_detail` and `task_detail` (and is directly reusable for `note_list`/conversations and `resolution_detail`), while `<b>Files:</b> ...` and `[Image #N]` markers appear in the formatted detail text.
- **4-Zone Inline Picker (`ScreenAttachmentList`)**: Paginated per-item download buttons (`🖼`, `📕`, `📄`, `🗜`, `📎`), paginator row, `[ 📥 Download All (N) ]` (bounded to 10 items per batch to avoid Telegram flood limits), and contextual `« Back` navigation.
- **Bounded Per-Technician Downloads & Smart Delivery**: Downloads execute with the technician's personal `authtoken`, strictly scoped to `SDP_BASE_URL` and capped at `50 MB` (`io.LimitReader`). Raster images (`jpeg`/`png`/`webp` `<= 10 MB` with valid aspect ratio `<= 20:1`) use `SendPhoto` (automatically falling back to `SendDocument` if Telegram rejects image dimensions), while all other files `<= 50 MB` use `SendDocument`. Every delivered media message carries a stateless `[ 🗑 Close ]` (`mc`) button that calls `DeleteMessage` (gracefully stripping stale markup if the message is `> 48h` old) while leaving the active SPA message intact.

### 7.5 Conversation & Notes (`a:nts:`)
- **Exposed `ticket_detail` Button**: `notes` (`Conversation`, or `Conversation •` when `req.HasNotes` is true).
- **Unified Timeline (`ScreenNoteList`)**: Fetches `/notes` and `/conversations` in parallel via `start_index` pagination (up to 300 rows per source; uncached by default with `features.notes.cache_ttl_seconds: 0` so only `ticket_list` caches unless opted in), drops any duplicate `type="note"` conversations, and sorts newest-first with left-aligned type/attachment badges (`🔒`, `🌐`, `📧`, `📩`, `📨`, plus `📎` immediately after the badge when attachments exist). Actions `+ Add Note` and `Reply` render on separate rows without emojis, matching `Tasks`. `Refresh •` (`r:<page>`) clears any active timeline cache and refetches live.
- **Entry Detail (`ScreenNoteDetail`, `v:<k><id>:<page>`)**: Resolves full note HTML (`GetNote`) or email payload (`GetConversationContent(content_url)` / stateless `/notifications/{id}` fallback when cache is cold), displays author/time/To/CC/Files summary and `[Image #N]` markers, reuses the shared `Files (N)` attachment picker (`f:` / `fx:` / `fi:` / `fall:`) and `DeliverMediaItems` sender, and renders the unified 2-row footer (`[ Refresh • ] [ « Back to Conversation ]` + `[ « Back to Ticket ]`). Non-auth SDP errors preserve `[ « Back to Conversation ]` and `[ « Back to Ticket ]`.
- **Add Note (`add` / `vis`)**: Text dialog with an inline `🔒 Private ⇄ 🌐 Public` toggle (defaulting to `flows.notes.default_visibility`), deleting the technician's text message and posting `PlainTextToHTML` to `POST /notes`.
- **Reply to Requester (`rp` / `rp:<k><id>:<page>` / `snd` / `edt`)**: Emails the requester (plus the referenced email's CC list when replying to a specific conversation), formats subjects with `flows.notes.reply_id_delimiter` (e.g., `Re: [Request ID :^@<id>^@] : <subject>`), and displays a `[ ✅ Send ] [ ✏️ Edit ] [ « Cancel ]` confirmation preview when `flows.notes.confirm_reply` is `true`.

---

## 8. Plug-and-Play Module Architecture & Planned Modules

Feature modules are drop-in units wired through `bot.DefaultModules()` and `Router.RegisterModuleFactories(deps, factories...)` without central switches in `router.go`, `detail_handler.go`, or `ui.go`:

1. **Screen & Action Self-Registration (`config.RegisterScreenSpec`)**: In `init()`, a module declares its owned `Screen` keys, `AllowedActions`, `DefaultGrid`, and any `ParentActions` it contributes to `ticket_detail` or `ticket_list`. `LayoutsConfig` validates `config.json` dynamically against all registered `ScreenSpec`s while still rejecting unknown screen keys or action typos at startup.
2. **Capability Interfaces (`internal/bot/module.go`)**:
   - `Module` (`ID() string`) + `ModuleFactory` (`func(ModuleDeps) Module`).
   - `DetailActionProvider` and/or `ListActionProvider` for buttons and callback handling.
   - Optional `TextInputProvider` for multi-step text prompts and `/cancel`.
   - Optional `UIConfigurable` (`SetUIConfig(*config.UIConfig)`), automatically kept in sync whenever `Router.SetUIConfig` or `Router.RegisterModules` is called.
   - Optional `ModuleGate` (`Enabled(*config.UIConfig) bool`), enforced automatically on button rendering, callback dispatch, and text dialog routing.
   - Optional `UserCacheClearer` (`ClearUserCache(userID int64)`), automatically invoked on `/start`, `/auth`, `/logout`, and SDP auth errors.

### 8.1 Ticket Quick Actions & Edit (`ActionRouteTicketEdit = "edt"`)
- **Exposed `ticket_detail` Buttons**:
  - `assign_me`: Shown when `features.ticket_edit.assign_me` is `true` and `req.Technician.ID != tech.SDPTechnicianID`. Routes to `a:edt:<ticketID>:<filter>:<page>:me` (executes `Requests.Update` setting `technician.id = tech.SDPTechnicianID`, or renders confirmation `mec` when `flows.ticket_edit.assign_me_confirm == true`).
  - `edit`: Shown when `edit_status || edit_technician` is `true`. Opens `ScreenTicketEdit` (`a:edt:<ticketID>:<filter>:<page>`).
  - `status` / `technician`: Also exposed directly in `TicketButtons` so instances can place them directly onto `layouts.ticket_detail` without an intermediate `ticket_edit` screen.
- **Sub-routes**:
  - `st` / `ss:<code>`: Uses `BuildStatusPickerKeyboard` backed by `StatusRegistry.TicketOptions()` and `ResolveTicketCode(code)`.
  - `ot:<repPage>` / `os:<techID|0>`: Uses `BuildTechPickerKeyboard` backed by `SupportRepStore`, honoring `flows.ticket_edit.allow_unassign`.

### 8.2 Resolution (`ActionRouteResolution = "res"`)
- **Exposed `ticket_detail` Button**: `resolution` (`Resolution`).
- **Screen & Sub-routes (`ScreenResolutionDetail`)**:
  - `""`: Displays current sanitized ticket resolution (or empty state) with Zone 3 `[["edit", "resolve"]]` and Footer `[ Refresh • ] [ « Back to Ticket ]`.
  - `ed`: `TextInputProvider` dialog updating resolution content via the technician's `authtoken`.
  - `rv` / `rvc`: Transitions ticket status to `flows.resolution.transition_status` (defaulting to synced `internal_name == "Resolved"` when empty), gated by confirmation if `flows.resolution.confirm_resolve == true`.

### 8.4 Create Ticket (`ListRouteCreateTicket = "new"`)
- Implements `ListActionProvider` exposing `add_ticket` (`+ New Ticket`) into Zone 3 of `ScreenTicketList` (`c:new:<filter>:<page>`), driving a `TextInputProvider` wizard for creating a new request under the technician's `authtoken`.

---

## 9. Deployment & Environment Variables

| Variable | Required | Default | Description |
| :--- | :---: | :--- | :--- |
| `TELEGRAM_BOT_TOKEN` | Yes | — | Telegram Bot API token from `@BotFather` |
| `SDP_BASE_URL` | Yes | — | SupportCenter / ServiceDesk Plus base URL |
| `SDP_SERVICE_TOKEN` | Yes | — | Service `authtoken` used **only** for identity lookup & metadata sync |
| `SDP_TELEGRAM_FIELD` | Yes | — | Technician UDF key storing the user's Telegram ID |
| `TOKEN_ENCRYPTION_KEY` | Yes | — | 32-byte key (raw, 64-char hex, or base64) for AES-256-GCM |
| `DB_PATH` | No | `./data/bot.db` | SQLite database path (`/app/data/bot.db` in Docker) |
| `CONFIG_PATH` | No | `./config.json` | Instance workflow & UI config path (`/app/config.json` in Docker) |
| `REQUESTS_PER_PAGE` | No | `8` | Page size (`1–50`) for tickets, tasks, and pickers |
| `BOT_MODE` | No | `polling` | `polling` or `webhook` |
| `WEBHOOK_URL` | If webhook | — | Public HTTPS webhook URL registered with Telegram |
| `WEBHOOK_LISTEN_ADDR` | No | `:8443` | Local listen address in `webhook` mode |
| `WEBHOOK_SECRET` | No | — | Optional Telegram webhook secret token |
| `SDP_INSECURE_TLS` | No | `false` | Skip TLS certificate verification for self-signed on-prem certs |
| `LOG_LEVEL` | No | `info` | `debug`, `info`, `warn`, or `error` |

### Docker Customization
The default [config.json](file:///home/sg/go-projects/bot-go/config.json) is baked into `/app/config.json` inside the container image. To customize layouts, flows, features, or template fields for a specific instance without rebuilding the image, create `./config.json` on the host and uncomment `- ./config.json:/app/config.json:ro` in [docker-compose.yml](file:///home/sg/go-projects/bot-go/docker-compose.yml).
