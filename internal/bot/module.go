package bot

import (
	"database/sql"
	"log/slog"

	"github.com/s2gamb/bot-go/internal/config"
	"github.com/s2gamb/bot-go/internal/sdp"
	"github.com/s2gamb/bot-go/internal/store"
)

// ModuleDeps bundles shared infrastructure passed to ModuleFactory functions at startup.
type ModuleDeps struct {
	DB       *sql.DB
	SDP      *sdp.Service
	RepStore *store.SupportRepStore
	PerPage  int
	Logger   *slog.Logger
}

// Module is implemented by any pluggable bot feature module.
// A Module implements DetailActionProvider and/or ListActionProvider, and may optionally
// implement TextInputProvider, UIConfigurable, ModuleGate, and UserCacheClearer.
type Module interface {
	ID() string
}

// ModuleFactory constructs a pluggable Module from shared ModuleDeps.
type ModuleFactory func(deps ModuleDeps) Module

// UIConfigurable is implemented by modules/providers that consume *config.UIConfig.
// Router.SetUIConfig and Router.RegisterModules propagate UIConfig automatically.
type UIConfigurable interface {
	SetUIConfig(ui *config.UIConfig)
}

// ModuleGate is implemented by modules/providers that gate their availability via *config.UIConfig.
type ModuleGate interface {
	Enabled(ui *config.UIConfig) bool
}

// DefaultModules returns the built-in feature modules registered by cmd/bot.
// Adding or removing a built-in module is a single entry in this slice.
func DefaultModules() []ModuleFactory {
	return []ModuleFactory{
		TasksModule,
		AttachmentsModule,
		ConversationsModule,
		CreateTicketModule,
	}
}
