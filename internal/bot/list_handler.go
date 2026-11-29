package bot

import (
	"context"
	"fmt"
	stdhtml "html"
	"strings"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/s2gamb/bot-go/internal/config"
	"github.com/s2gamb/bot-go/internal/format"
	"github.com/s2gamb/bot-go/internal/sdp"
)

func (r *Router) handleStartCommand(ctx context.Context, b *tgbot.Bot, update *models.Update) {
	if update.Message == nil {
		return
	}
	sess, ok := sessionFromContext(ctx)
	if !ok {
		return
	}
	r.dialogs.Clear(sess.Record.TelegramUserID)

	r.renderList(ctx, b, update.Message.Chat.ID, 0, sess, r.uiConfig().DefaultFilter(), 1, 0)
}

func (r *Router) handleListCallback(ctx context.Context, b *tgbot.Bot, update *models.Update) {
	if update.CallbackQuery == nil {
		return
	}
	sess, ok := sessionFromContext(ctx)
	if !ok {
		return
	}
	r.dialogs.Clear(sess.Record.TelegramUserID)

	filter, page, returnPage, valid := DecodeListCallbackWithReturn(update.CallbackQuery.Data)
	if !valid {
		_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: update.CallbackQuery.ID,
			Text:            "Invalid list request.",
		})
		return
	}

	filter = r.uiConfig().NormalizeFilter(filter)

	chatID, messageID, msgOK := extractCallbackChatAndMessageID(update.CallbackQuery.Message)
	if !msgOK {
		return
	}

	_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: update.CallbackQuery.ID,
	})

	r.renderList(ctx, b, chatID, messageID, sess, filter, page, returnPage)
}

func (r *Router) handleFilterPickerCallback(ctx context.Context, b *tgbot.Bot, update *models.Update) {
	if update.CallbackQuery == nil {
		return
	}
	if sess, ok := sessionFromContext(ctx); ok {
		r.dialogs.Clear(sess.Record.TelegramUserID)
	}
	currentFilter, page, valid := DecodeFilterPickerCallback(update.CallbackQuery.Data)
	if !valid {
		_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: update.CallbackQuery.ID,
		})
		return
	}

	ui := r.uiConfig()
	currentFilter = ui.NormalizeFilter(currentFilter)

	chatID, messageID, msgOK := extractCallbackChatAndMessageID(update.CallbackQuery.Message)
	if !msgOK {
		return
	}

	_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: update.CallbackQuery.ID,
	})

	var rows [][]models.InlineKeyboardButton
	for _, f := range ui.AllowedFilters() {
		label := ui.FilterLabel(f)
		if f == currentFilter {
			label = "✓ " + label
		}
		rows = append(rows, []models.InlineKeyboardButton{
			{
				Text:         label,
				CallbackData: EncodeListCallback(f, 1),
			},
		})
	}

	rows = append(rows, []models.InlineKeyboardButton{
		{
			Text:         ui.Label("", config.LabelKeyCancel, "« Cancel"),
			CallbackData: EncodeListCallback(currentFilter, page),
		},
	})

	text := fmt.Sprintf("🔍 <b>Select Ticket Filter</b>\n\nCurrent filter: <b>%s</b>", stdhtml.EscapeString(ui.FilterLabel(currentFilter)))
	EditOrSendMessage(ctx, b, chatID, messageID, text, &models.InlineKeyboardMarkup{InlineKeyboard: rows})
}

func (r *Router) renderList(
	ctx context.Context,
	b *tgbot.Bot,
	chatID int64,
	editMessageID int,
	sess *authSession,
	filter sdp.FilterKind,
	page int,
	returnPage int,
) {
	ui := r.uiConfig()
	filter = ui.NormalizeFilter(filter)

	var groupIDs []string
	if filter == sdp.FilterMyGroups {
		var err error
		groupIDs, err = r.store.GetGroupIDsByTechnician(ctx, sess.Record.SDPTechnicianID)
		if err != nil {
			r.logger.Warn("failed to load technician groups from sqlite",
				"sdp_technician_id", sess.Record.SDPTechnicianID,
				"err", err,
			)
		}
	}

	resp, err := r.sdp.ListRequests(ctx, sess.Token, filter, sess.Record.SDPTechnicianID, groupIDs, page, r.requestsPerPage)
	if err != nil {
		r.handleSDPError(ctx, b, chatID, editMessageID, sess.Record.TelegramUserID, err)
		return
	}

	var rows [][]models.InlineKeyboardButton

	// Zone 1: Content rows (1 inline button per request)
	f := r.formatter()
	for _, req := range resp.Requests {
		rows = append(rows, []models.InlineKeyboardButton{
			{
				Text:         f.TicketButtonLabel(req),
				CallbackData: EncodeDetailCallback(req.ID, filter, page),
			},
		})
	}

	// Zone 2: Standardized paginator row (shown only when multiple pages exist)
	if navRow := BuildPaginatorRowWithReturn(page, returnPage, resp.ListInfo.HasMoreRows, false, func(next int) string {
		return EncodeListCallback(filter, next)
	}, func(fromPage int) string {
		return EncodeListCallbackWithReturn(filter, 1, fromPage)
	}); len(navRow) > 0 {
		rows = append(rows, navRow)
	}

	// Zone 3: Configurable Ticket List action grid (e.g., ["add_ticket"] when a ListActionProvider is registered)
	if len(r.listActionOrder) > 0 {
		lbc := ListButtonContext{
			Tech:   sess.Record,
			Filter: filter,
			Page:   page,
		}
		listCatalog := make(map[string]ButtonResolver)
		for _, lp := range r.listActionOrder {
			if lp == nil || !r.isListModuleEnabled(lp.ID()) {
				continue
			}
			for key, btn := range lp.ListButtons(lbc) {
				btnCopy := btn
				listCatalog[key] = func() *models.InlineKeyboardButton {
					return &btnCopy
				}
			}
		}
		rows = append(rows, BuildActionGrid(ui, config.ScreenTicketList, ui.ScreenGrid(config.ScreenTicketList), listCatalog)...)
	}

	// Zone 4: Standardized bottom navigation/control footer ([ Filter: <Name> ▾ ] [ Refresh • ])
	var footerRow []models.InlineKeyboardButton
	if len(ui.AllowedFilters()) > 1 {
		filterName := ui.FilterLabel(filter)
		filterText := fmt.Sprintf("Filter: %s ▾", filterName)
		if custom := ui.Label(config.ScreenTicketList, config.LabelKeyFilter, ""); custom != "" {
			if strings.Contains(custom, "%s") {
				filterText = fmt.Sprintf(custom, filterName)
			} else {
				filterText = fmt.Sprintf("%s: %s ▾", custom, filterName)
			}
		}
		footerRow = append(footerRow, models.InlineKeyboardButton{
			Text:         filterText,
			CallbackData: EncodeFilterPickerCallback(filter, page),
		})
	}
	footerRow = append(footerRow, models.InlineKeyboardButton{
		Text:         ui.Label(config.ScreenTicketList, config.LabelKeyRefresh, "Refresh •"),
		CallbackData: EncodeListCallback(filter, page),
	})
	rows = append(rows, footerRow)

	text := format.FormatListHeader(ui.FilterLabel(filter), page, len(resp.Requests))
	EditOrSendMessage(ctx, b, chatID, editMessageID, text, &models.InlineKeyboardMarkup{InlineKeyboard: rows})
}
