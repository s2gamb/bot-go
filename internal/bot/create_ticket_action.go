package bot

import (
	"context"
	"log/slog"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/s2gamb/bot-go/internal/config"
	"github.com/s2gamb/bot-go/internal/sdp"
)

const (
	createTicketActionID = ListRouteCreateTicket
)

var (
	_ Module             = (*CreateTicketProvider)(nil)
	_ ListActionProvider = (*CreateTicketProvider)(nil)
	_ TextInputProvider  = (*CreateTicketProvider)(nil)
	_ UIConfigurable     = (*CreateTicketProvider)(nil)
	_ ModuleGate         = (*CreateTicketProvider)(nil)
)

func init() {
	config.RegisterModuleConfigSpec(config.ModuleConfigSpec{
		Name: config.ModuleTicketCreate,
		Screens: []config.ScreenSpec{
			{
				ParentActions: map[string][]string{
					config.ScreenTicketList: {config.ActionAddTicket},
				},
			},
		},
	})
}

// CreateTicketModule constructs a CreateTicketProvider from shared ModuleDeps.
func CreateTicketModule(deps ModuleDeps) Module {
	return NewCreateTicketProvider(deps.SDP, deps.Logger)
}

// CreateTicketProvider implements ListActionProvider (and boilerplate TextInputProvider)
// for creating a new SupportCenter Plus ticket from the Ticket List screen.
type CreateTicketProvider struct {
	sdp    *sdp.Service
	logger *slog.Logger
	ui     *config.UIConfig
}

// NewCreateTicketProvider creates a new CreateTicketProvider.
func NewCreateTicketProvider(sdpSvc *sdp.Service, logger *slog.Logger) *CreateTicketProvider {
	if logger == nil {
		logger = slog.Default()
	}
	return &CreateTicketProvider{
		sdp:    sdpSvc,
		logger: logger,
		ui:     config.DefaultUIConfig(),
	}
}

// SetUIConfig attaches declarative feature, flow, and layout configuration to CreateTicketProvider.
func (p *CreateTicketProvider) SetUIConfig(ui *config.UIConfig) {
	if ui == nil {
		p.ui = config.DefaultUIConfig()
		return
	}
	p.ui = ui
}

func (p *CreateTicketProvider) uiConfig() *config.UIConfig {
	if p == nil || p.ui == nil {
		return config.DefaultUIConfig()
	}
	return p.ui
}

// ID returns the short callback identifier for this provider ("new").
func (p *CreateTicketProvider) ID() string {
	return createTicketActionID
}

// Enabled reports whether the Create Ticket module is enabled in ui.
func (p *CreateTicketProvider) Enabled(ui *config.UIConfig) bool {
	if ui == nil {
		return true
	}
	return ui.Features.TicketCreateEnabled
}

// ListButtons exposes the "add_ticket" button for Zone 3 of the Ticket List screen.
func (p *CreateTicketProvider) ListButtons(bc ListButtonContext) map[string]models.InlineKeyboardButton {
	if !p.uiConfig().Features.TicketCreateEnabled {
		return nil
	}
	return map[string]models.InlineKeyboardButton{
		config.ActionAddTicket: {
			Text:         "+ New Ticket",
			CallbackData: EncodeListActionCallback(p.ID(), bc.Filter, bc.Page, ""),
		},
	}
}

// Handle processes "c:new:<filter>:<page>[:<sub>]" callbacks from the Ticket List screen.
func (p *CreateTicketProvider) Handle(ctx context.Context, lac *ListActionContext) {
	if !p.uiConfig().Features.TicketCreateEnabled {
		_, _ = lac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: lac.Callback.ID,
			Text:            "This action is not enabled.",
			ShowAlert:       true,
		})
		return
	}

	if lac.Dialogs != nil && lac.Tech != nil {
		lac.Dialogs.Clear(lac.Tech.TelegramUserID)
	}

	_, _ = lac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: lac.Callback.ID,
	})

	switch lac.Sub {
	default:
		// TODO: Replace with multi-step ticket creation wizard (template/subject/description/requester).
		p.renderComingSoon(ctx, lac)
	}
}

func (p *CreateTicketProvider) renderComingSoon(ctx context.Context, lac *ListActionContext) {
	ui := p.uiConfig()
	text := "🚧 <b>New Ticket</b>\n\nComing soon!"
	kb := &models.InlineKeyboardMarkup{
		InlineKeyboard: [][]models.InlineKeyboardButton{
			{
				{
					Text:         ui.Label(config.ScreenTicketList, config.LabelKeyBack, "« Back to List"),
					CallbackData: EncodeListCallback(lac.Filter, lac.Page),
				},
			},
		},
	}
	EditOrSendMessage(ctx, lac.Bot, lac.ChatID, lac.MessageID, text, kb)
}

// HandleText handles follow-up text input during an active ticket creation dialog.
func (p *CreateTicketProvider) HandleText(ctx context.Context, tc *TextContext) {
	// TODO: Handle text input steps (e.g., subject, description) once the creation wizard is implemented.
	if tc.Dialogs != nil && tc.Tech != nil {
		tc.Dialogs.Clear(tc.Tech.TelegramUserID)
	}
}

// HandleCancel handles /cancel while a ticket creation dialog is active.
func (p *CreateTicketProvider) HandleCancel(ctx context.Context, tc *TextContext) {
	// TODO: Return cleanly to the Ticket List view when cancelling an active creation wizard.
	if tc.Dialogs != nil && tc.Tech != nil {
		tc.Dialogs.Clear(tc.Tech.TelegramUserID)
	}
}
