package bot

import (
	"context"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/s2gamb/bot-go/internal/config"
	"github.com/s2gamb/bot-go/internal/sdp"
	"github.com/s2gamb/bot-go/internal/store"
	sdpapi "github.com/s2gamb/bot-go/pkg/sdp"
)

// Canonical compact callback route IDs (<= 3 chars to preserve the 64-byte Telegram callback budget).
const (
	ActionRouteTasks       = "tsk"
	ActionRouteAttachments = "att"
	ActionRouteTicketEdit  = "edt" // v2 Ticket Quick Actions & Edit
	ActionRouteNotes       = "nts" // v2 Notes & Conversations
	ActionRouteResolution  = "res" // v2 Resolution
	ListRouteCreateTicket  = "new" // v2 Create Ticket ("c:new:<filter>:<page>")
)

// ActionContext carries all request, auth, navigation, and Telegram message context
// passed to a DetailActionProvider when handling a callback.
type ActionContext struct {
	Bot                 *tgbot.Bot
	Callback            *models.CallbackQuery
	ChatID              int64
	MessageID           int
	Tech                *store.TechnicianRecord
	Token               string
	TicketID            string
	Filter              sdp.FilterKind
	Page                int
	Sub                 string
	Dialogs             *DialogManager
	InvalidateListCache func()
	HandleSDPErr        func(ctx context.Context, err error)
}

// ListActionContext carries auth, list navigation, and Telegram message context
// passed to a ListActionProvider (e.g., v2 Create Ticket) when handling a "c:" callback.
type ListActionContext struct {
	Bot                 *tgbot.Bot
	Callback            *models.CallbackQuery
	ChatID              int64
	MessageID           int
	Tech                *store.TechnicianRecord
	Token               string
	Filter              sdp.FilterKind
	Page                int
	Sub                 string
	Dialogs             *DialogManager
	InvalidateListCache func()
	HandleSDPErr        func(ctx context.Context, err error)
}

// TextContext carries context for a TextInputProvider handling a follow-up text message
// during an active PendingDialog.
type TextContext struct {
	Bot                 *tgbot.Bot
	Message             *models.Message
	Tech                *store.TechnicianRecord
	Token               string
	Dialog              *PendingDialog
	Dialogs             *DialogManager
	InvalidateListCache func()
	HandleSDPErr        func(ctx context.Context, err error)
}

// TicketButtonContext supplies request, authenticated technician, and list return state
// when building action buttons for the Ticket Detail screen.
type TicketButtonContext struct {
	Req    *sdpapi.DefaultRequest
	Tech   *store.TechnicianRecord
	Filter sdp.FilterKind
	Page   int
}

// ListButtonContext supplies authenticated technician and current list state
// when building Zone 3 action buttons for the Ticket List screen.
type ListButtonContext struct {
	Tech   *store.TechnicianRecord
	Filter sdp.FilterKind
	Page   int
}

// DetailActionProvider defines an extension point for pluggable sub-dialogs on the ticket detail view
// (Tasks, v2 Ticket Quick Actions & Edit, v2 Notes & Conversations, v2 Resolution).
type DetailActionProvider interface {
	// ID returns a short unique identifier used in callback_data ("a:<ID>:<ticketID>:<filter>:<page>[:<sub>]").
	ID() string
	// TicketButtons returns available Ticket Detail buttons keyed by canonical layout action ID.
	TicketButtons(bc TicketButtonContext) map[string]models.InlineKeyboardButton
	// Handle processes the callback when the technician interacts with the provider.
	Handle(ctx context.Context, ac *ActionContext)
}

// ListActionProvider defines an extension point for root Ticket List actions (e.g., v2 Create Ticket).
type ListActionProvider interface {
	// ID returns a short unique identifier used in callback_data ("c:<ID>:<filter>:<page>[:<sub>]").
	ID() string
	// ListButtons returns available Ticket List Zone 3 buttons keyed by canonical layout action ID.
	ListButtons(bc ListButtonContext) map[string]models.InlineKeyboardButton
	// Handle processes the callback when the technician interacts with the provider.
	Handle(ctx context.Context, lac *ListActionContext)
}

// TextInputProvider is an optional interface implemented by DetailActionProviders or ListActionProviders
// that accept follow-up text messages during an active PendingDialog.
type TextInputProvider interface {
	HandleText(ctx context.Context, tc *TextContext)
	// HandleCancel is called when the technician sends /cancel while a dialog for this provider is active.
	HandleCancel(ctx context.Context, tc *TextContext)
}

// UserCacheClearer is an optional interface implemented by providers holding per-user session caches
// so Router.InvalidateUserListCache clears them on /logout, /auth, /start, and SDP auth errors.
type UserCacheClearer interface {
	ClearUserCache(userID int64)
}

func (r *Router) handleDetailCallback(ctx context.Context, b *tgbot.Bot, update *models.Update) {
	if update.CallbackQuery == nil {
		return
	}
	sess, ok := sessionFromContext(ctx)
	if !ok {
		return
	}
	r.dialogs.Clear(sess.Record.TelegramUserID)

	ticketID, filter, page, valid := DecodeDetailCallback(update.CallbackQuery.Data)
	if !valid {
		_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: update.CallbackQuery.ID,
			Text:            "Invalid ticket request.",
		})
		return
	}

	ui := r.uiConfig()
	filter = ui.NormalizeFilter(filter)

	chatID, messageID, msgOK := extractCallbackChatAndMessageID(update.CallbackQuery.Message)
	if !msgOK {
		return
	}

	_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: update.CallbackQuery.ID,
	})

	req, err := r.sdp.GetRequest(ctx, sess.Token, ticketID)
	if err != nil {
		backKB := &models.InlineKeyboardMarkup{
			InlineKeyboard: [][]models.InlineKeyboardButton{
				{
					{
						Text:         ui.Label(config.ScreenTicketDetail, config.LabelKeyBack, "« Back to List"),
						CallbackData: EncodeListCallback(filter, page),
					},
				},
			},
		}
		r.handleSDPErrorWithKeyboard(ctx, b, chatID, messageID, sess.Record.TelegramUserID, err, backKB)
		return
	}

	text := r.formatter().TicketDetail(req, r.sdp.TicketWebURL(req.ID))

	// Zone 3: Configurable Ticket Detail action grid (supports per-template layout override)
	bc := TicketButtonContext{
		Req:    req,
		Tech:   sess.Record,
		Filter: filter,
		Page:   page,
	}
	catalog := make(map[string]ButtonResolver)
	for _, provider := range r.actionOrder {
		if provider == nil || !r.isProviderEnabled(provider) {
			continue
		}
		for key, btn := range provider.TicketButtons(bc) {
			btnCopy := btn
			catalog[key] = func() *models.InlineKeyboardButton {
				return &btnCopy
			}
		}
	}

	var templateID string
	if req != nil && req.Template != nil {
		templateID = req.Template.ID
	}
	rows := BuildActionGrid(ui, config.ScreenTicketDetail, ui.TicketDetailGrid(templateID), catalog)

	// Zone 4: Standardized bottom navigation footer
	rows = append(rows, []models.InlineKeyboardButton{
		{
			Text:         ui.Label(config.ScreenTicketDetail, config.LabelKeyRefresh, "Refresh •"),
			CallbackData: EncodeDetailCallback(req.ID, filter, page),
		},
		{
			Text:         ui.Label(config.ScreenTicketDetail, config.LabelKeyBack, "« Back to List"),
			CallbackData: EncodeListCallback(filter, page),
		},
	})

	EditOrSendMessage(ctx, b, chatID, messageID, text, &models.InlineKeyboardMarkup{InlineKeyboard: rows})
}

func (r *Router) handleDetailActionCallback(ctx context.Context, b *tgbot.Bot, update *models.Update) {
	if update.CallbackQuery == nil {
		return
	}
	sess, ok := sessionFromContext(ctx)
	if !ok {
		return
	}

	actionID, ticketID, filter, page, sub, valid := DecodeActionCallback(update.CallbackQuery.Data)
	if !valid {
		_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: update.CallbackQuery.ID,
		})
		return
	}

	provider, exists := r.actionProviders[actionID]
	if !exists || !r.isProviderEnabled(provider) {
		_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: update.CallbackQuery.ID,
			Text:            "This module is not enabled.",
			ShowAlert:       true,
		})
		return
	}

	filter = r.uiConfig().NormalizeFilter(filter)

	chatID, messageID, msgOK := extractCallbackChatAndMessageID(update.CallbackQuery.Message)
	if !msgOK {
		return
	}

	ac := &ActionContext{
		Bot:                 b,
		Callback:            update.CallbackQuery,
		ChatID:              chatID,
		MessageID:           messageID,
		Tech:                sess.Record,
		Token:               sess.Token,
		TicketID:            ticketID,
		Filter:              filter,
		Page:                page,
		Sub:                 sub,
		Dialogs:             r.dialogs,
		InvalidateListCache: func() { r.InvalidateUserListCache(sess.Record.TelegramUserID) },
		HandleSDPErr: func(errCtx context.Context, err error) {
			backKB := &models.InlineKeyboardMarkup{
				InlineKeyboard: [][]models.InlineKeyboardButton{
					{
						{
							Text:         "« Back to Ticket",
							CallbackData: EncodeDetailCallback(ticketID, filter, page),
						},
					},
				},
			}
			r.handleSDPErrorWithKeyboard(errCtx, b, chatID, messageID, sess.Record.TelegramUserID, err, backKB)
		},
	}

	provider.Handle(ctx, ac)
}

func (r *Router) handleListActionCallback(ctx context.Context, b *tgbot.Bot, update *models.Update) {
	if update.CallbackQuery == nil {
		return
	}
	sess, ok := sessionFromContext(ctx)
	if !ok {
		return
	}

	actionID, filter, page, sub, valid := DecodeListActionCallback(update.CallbackQuery.Data)
	if !valid {
		_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: update.CallbackQuery.ID,
		})
		return
	}

	provider, exists := r.listProviders[actionID]
	if !exists || !r.isProviderEnabled(provider) {
		_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: update.CallbackQuery.ID,
			Text:            "This action is not enabled.",
			ShowAlert:       true,
		})
		return
	}

	filter = r.uiConfig().NormalizeFilter(filter)

	chatID, messageID, msgOK := extractCallbackChatAndMessageID(update.CallbackQuery.Message)
	if !msgOK {
		return
	}

	lac := &ListActionContext{
		Bot:                 b,
		Callback:            update.CallbackQuery,
		ChatID:              chatID,
		MessageID:           messageID,
		Tech:                sess.Record,
		Token:               sess.Token,
		Filter:              filter,
		Page:                page,
		Sub:                 sub,
		Dialogs:             r.dialogs,
		InvalidateListCache: func() { r.InvalidateUserListCache(sess.Record.TelegramUserID) },
		HandleSDPErr: func(errCtx context.Context, err error) {
			backKB := &models.InlineKeyboardMarkup{
				InlineKeyboard: [][]models.InlineKeyboardButton{
					{
						{
							Text:         "« Back to List",
							CallbackData: EncodeListCallback(filter, page),
						},
					},
				},
			}
			r.handleSDPErrorWithKeyboard(errCtx, b, chatID, messageID, sess.Record.TelegramUserID, err, backKB)
		},
	}

	provider.Handle(ctx, lac)
}

func (r *Router) handleSDPError(ctx context.Context, b *tgbot.Bot, chatID int64, editMessageID int, userID int64, err error) {
	r.handleSDPErrorWithKeyboard(ctx, b, chatID, editMessageID, userID, err, nil)
}

func (r *Router) handleSDPErrorWithKeyboard(
	ctx context.Context,
	b *tgbot.Bot,
	chatID int64,
	editMessageID int,
	userID int64,
	err error,
	fallbackKB *models.InlineKeyboardMarkup,
) {
	r.logger.Error("SupportCenter API error", "telegram_user_id", userID, "err", err)

	msg := "⚠️ Failed to fetch data from SupportCenter Plus. Please try again."
	kb := fallbackKB
	if sdp.IsAuthError(err) {
		r.InvalidateUserListCache(userID)
		msg = "🔒 Your SupportCenter Plus API token was rejected or lacks permission.\n\nPlease re-authenticate with <code>/auth &lt;new_token&gt;</code>."
		kb = nil
	}

	EditOrSendMessage(ctx, b, chatID, editMessageID, msg, kb)
}
