package bot

import (
	"context"
	"fmt"
	"strings"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/s2gamb/bot-go/internal/config"
)

// ButtonResolver lazily builds an inline keyboard button for a canonical action ID,
// returning nil if the action is disabled or inapplicable to the current item state.
type ButtonResolver func() *models.InlineKeyboardButton

// BuildActionGrid compiles a 2D layout grid of action IDs against a screen's button catalog,
// applying configured label overrides, omitting nil/disabled buttons, and compacting empty rows.
func BuildActionGrid(
	ui *config.UIConfig,
	screen string,
	grid [][]string,
	catalog map[string]ButtonResolver,
) [][]models.InlineKeyboardButton {
	if len(grid) == 0 || len(catalog) == 0 {
		return nil
	}

	var rows [][]models.InlineKeyboardButton
	for _, rowIDs := range grid {
		var row []models.InlineKeyboardButton
		for _, actionID := range rowIDs {
			resolver, ok := catalog[actionID]
			if !ok || resolver == nil {
				continue
			}
			btn := resolver()
			if btn == nil {
				continue
			}
			cp := *btn
			cp.Text = resolveActionButtonLabel(ui, screen, actionID, cp.Text)
			row = append(row, cp)
		}
		if len(row) > 0 {
			rows = append(rows, row)
		}
	}
	return rows
}

// BuildPaginatorRow constructs the standardized Zone 2 pagination row:
// [ « Prev ] | [ Page N ] | [ Next » ].
// When alwaysShow is false, returns nil if only a single page exists (page <= 1 && !hasMore).
// On page > 1, clicking [ Page N ] jumps to page 1. On page 1, [ Page 1 ] is a noop.
func BuildPaginatorRow(page int, hasMore bool, alwaysShow bool, pageCB func(int) string) []models.InlineKeyboardButton {
	return BuildPaginatorRowWithReturn(page, 0, hasMore, alwaysShow, pageCB, nil)
}

// BuildPaginatorRowWithReturn constructs the standardized Zone 2 pagination row with
// jump-to-first and sequential return-to-previous-page support:
//   - On page > 1, clicking [ Page N ] invokes jumpFirstCB(page) (or pageCB(1) if jumpFirstCB is nil)
//     to jump immediately to page 1 while carrying N as the return page.
//   - On page 1, if returnPage > 1, a sequential click on [ Page 1 ] invokes pageCB(returnPage)
//     to return directly to that page; otherwise [ Page 1 ] is a noop.
func BuildPaginatorRowWithReturn(
	page int,
	returnPage int,
	hasMore bool,
	alwaysShow bool,
	pageCB func(int) string,
	jumpFirstCB func(fromPage int) string,
) []models.InlineKeyboardButton {
	if page < 1 {
		page = 1
	}
	if returnPage <= 1 {
		returnPage = 0
	}
	if !alwaysShow && page <= 1 && !hasMore {
		return nil
	}

	var navRow []models.InlineKeyboardButton
	if page > 1 && pageCB != nil {
		navRow = append(navRow, models.InlineKeyboardButton{
			Text:         "« Prev",
			CallbackData: pageCB(page - 1),
		})
	}

	pageCallback := CallbackNoop
	if page > 1 {
		if jumpFirstCB != nil {
			pageCallback = jumpFirstCB(page)
		} else if pageCB != nil {
			pageCallback = pageCB(1)
		}
	} else if returnPage > 1 && pageCB != nil {
		pageCallback = pageCB(returnPage)
	}
	navRow = append(navRow, models.InlineKeyboardButton{
		Text:         fmt.Sprintf("Page %d", page),
		CallbackData: pageCallback,
	})

	if hasMore && pageCB != nil {
		navRow = append(navRow, models.InlineKeyboardButton{
			Text:         "Next »",
			CallbackData: pageCB(page + 1),
		})
	}
	return navRow
}

// EditOrSendMessage updates an existing SPA bot message in place when editMessageID > 0,
// treating Telegram's "message is not modified" response (e.g., on Refresh) as a clean no-op
// instead of posting a duplicate message. Falls back to SendMessage if editing fails otherwise.
func EditOrSendMessage(
	ctx context.Context,
	b *tgbot.Bot,
	chatID int64,
	editMessageID int,
	text string,
	kb *models.InlineKeyboardMarkup,
) {
	var markup models.ReplyMarkup
	if kb != nil {
		markup = kb
	}

	if editMessageID > 0 {
		_, err := b.EditMessageText(ctx, &tgbot.EditMessageTextParams{
			ChatID:    chatID,
			MessageID: editMessageID,
			ParseMode: models.ParseModeHTML,
			Text:      text,
			LinkPreviewOptions: &models.LinkPreviewOptions{
				IsDisabled: tgbot.True(),
			},
			ReplyMarkup: markup,
		})
		if err == nil || isMessageNotModifiedErr(err) {
			return
		}
	}

	_, _ = b.SendMessage(ctx, &tgbot.SendMessageParams{
		ChatID:    chatID,
		ParseMode: models.ParseModeHTML,
		Text:      text,
		LinkPreviewOptions: &models.LinkPreviewOptions{
			IsDisabled: tgbot.True(),
		},
		ReplyMarkup: markup,
	})
}

func resolveActionButtonLabel(ui *config.UIConfig, screen, actionID, defaultText string) string {
	custom := ui.Label(screen, actionID, "")
	if custom == "" {
		return defaultText
	}
	if badge := trailingCountBadge(defaultText); badge != "" && !strings.HasSuffix(custom, badge) {
		return custom + badge
	}
	return custom
}

// trailingCountBadge extracts a trailing " (N)" numeric count suffix (e.g. "📎 Files (3)" -> " (3)").
func trailingCountBadge(label string) string {
	if !strings.HasSuffix(label, ")") {
		return ""
	}
	openIdx := strings.LastIndex(label, " (")
	if openIdx < 0 {
		return ""
	}
	digits := label[openIdx+2 : len(label)-1]
	if digits == "" {
		return ""
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return label[openIdx:]
}

func isMessageNotModifiedErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "message is not modified")
}
