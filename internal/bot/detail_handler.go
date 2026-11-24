package bot

import (
	"context"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/s2gamb/bot-go/internal/format"
	"github.com/s2gamb/bot-go/internal/sdp"
	"github.com/s2gamb/bot-go/internal/store"
	sdpapi "github.com/s2gamb/sdp-go"
)

// ActionContext carries all request, auth, navigation, and Telegram message context
// passed to a DetailActionProvider when handling a callback.
type ActionContext struct {
	Bot          *tgbot.Bot
	Callback     *models.CallbackQuery
	ChatID       int64
	MessageID    int
	Tech         *store.TechnicianRecord
	Token        string
	TicketID     string
	Filter       sdp.FilterKind
	Page         int
	Sub          string
	Dialogs      *DialogManager
	HandleSDPErr func(ctx context.Context, err error)
}

// TextContext carries context for a TextInputProvider handling a follow-up text message
// during an active PendingDialog.
type TextContext struct {
	Bot          *tgbot.Bot
	Message      *models.Message
	Tech         *store.TechnicianRecord
	Token        string
	Dialog       *PendingDialog
	Dialogs      *DialogManager
	HandleSDPErr func(ctx context.Context, err error)
}

// DetailActionProvider defines an extension point for pluggable sub-dialogs on the ticket detail view
// (e.g., Tasks, Notes & Conversations, Time Entries, Resolution, Image Viewing in v2).
type DetailActionProvider interface {
	// ID returns a short unique identifier used in callback_data ("a:<ID>:<ticketID>:<filter>:<page>[:<sub>]").
	ID() string
	// Button returns the inline button to display on the ticket detail view, or nil if not applicable.
	Button(req *sdpapi.DefaultRequest, filter sdp.FilterKind, page int) *models.InlineKeyboardButton
	// Handle processes the callback when the technician interacts with the provider.
	Handle(ctx context.Context, ac *ActionContext)
}

// TextInputProvider is an optional interface implemented by DetailActionProviders that
// accept follow-up text messages during an active PendingDialog.
type TextInputProvider interface {
	HandleText(ctx context.Context, tc *TextContext)
	// HandleCancel is called when the technician sends /cancel while a dialog for this provider is active.
	HandleCancel(ctx context.Context, tc *TextContext)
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

	chatID, messageID, msgOK := extractCallbackChatAndMessageID(update.CallbackQuery.Message)
	if !msgOK {
		return
	}

	_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: update.CallbackQuery.ID,
	})

	req, err := r.sdp.GetRequest(ctx, sess.Token, ticketID)
	if err != nil {
		r.handleSDPError(ctx, b, chatID, messageID, sess.Record.TelegramUserID, err)
		return
	}

	text := format.FormatTicketDetail(req, r.sdp.TicketWebURL(req.ID))

	var rows [][]models.InlineKeyboardButton

	// Pluggable v2 action providers (grouped up to 2 buttons per row)
	var actionRow []models.InlineKeyboardButton
	for _, provider := range r.actionOrder {
		if provider == nil {
			continue
		}
		btn := provider.Button(req, filter, page)
		if btn == nil {
			continue
		}
		actionRow = append(actionRow, *btn)
		if len(actionRow) == 2 {
			rows = append(rows, actionRow)
			actionRow = nil
		}
	}
	if len(actionRow) > 0 {
		rows = append(rows, actionRow)
	}

	// Bottom navigation row
	rows = append(rows, []models.InlineKeyboardButton{
		{
			Text:         "🔄 Refresh",
			CallbackData: EncodeDetailCallback(req.ID, filter, page),
		},
		{
			Text:         "« Back to List",
			CallbackData: EncodeListCallback(filter, page),
		},
	})

	_, _ = b.EditMessageText(ctx, &tgbot.EditMessageTextParams{
		ChatID:    chatID,
		MessageID: messageID,
		ParseMode: models.ParseModeHTML,
		Text:      text,
		LinkPreviewOptions: &models.LinkPreviewOptions{
			IsDisabled: tgbot.True(),
		},
		ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: rows},
	})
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
	if !exists {
		_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: update.CallbackQuery.ID,
			Text:            "This module is not enabled.",
			ShowAlert:       true,
		})
		return
	}

	chatID, messageID, msgOK := extractCallbackChatAndMessageID(update.CallbackQuery.Message)
	if !msgOK {
		return
	}

	ac := &ActionContext{
		Bot:       b,
		Callback:  update.CallbackQuery,
		ChatID:    chatID,
		MessageID: messageID,
		Tech:      sess.Record,
		Token:     sess.Token,
		TicketID:  ticketID,
		Filter:    filter,
		Page:      page,
		Sub:       sub,
		Dialogs:   r.dialogs,
		HandleSDPErr: func(errCtx context.Context, err error) {
			r.handleSDPError(errCtx, b, chatID, messageID, sess.Record.TelegramUserID, err)
		},
	}

	provider.Handle(ctx, ac)
}

func (r *Router) handleSDPError(ctx context.Context, b *tgbot.Bot, chatID int64, editMessageID int, userID int64, err error) {
	r.logger.Error("SupportCenter API error", "telegram_user_id", userID, "err", err)

	msg := "⚠️ Failed to fetch data from SupportCenter Plus. Please try again."
	if sdp.IsAuthError(err) {
		msg = "🔒 Your SupportCenter Plus API token was rejected or lacks permission.\n\nPlease re-authenticate with <code>/auth &lt;new_token&gt;</code>."
	}

	if editMessageID > 0 {
		_, _ = b.EditMessageText(ctx, &tgbot.EditMessageTextParams{
			ChatID:    chatID,
			MessageID: editMessageID,
			ParseMode: models.ParseModeHTML,
			Text:      msg,
		})
	} else {
		_, _ = b.SendMessage(ctx, &tgbot.SendMessageParams{
			ChatID:    chatID,
			ParseMode: models.ParseModeHTML,
			Text:      msg,
		})
	}
}
