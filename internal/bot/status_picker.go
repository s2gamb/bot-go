package bot

import (
	"fmt"
	"strings"

	"github.com/go-telegram/bot/models"
	"github.com/s2gamb/bot-go/internal/format"
	"github.com/s2gamb/bot-go/internal/sdp"
)

// StatusPickerConfig configures a reusable, stateless status selector keyboard
// suitable for granular field editing (Tasks, Tickets, Request Creation dialogs).
type StatusPickerConfig struct {
	Options        []sdp.TaskStatusOption
	CurrentStatus  string
	SelectCallback func(code string) string
	BackCallback   string
	BackLabel      string
}

// BuildStatusPickerKeyboard builds an inline keyboard for choosing a SupportCenter Plus status.
func BuildStatusPickerKeyboard(cfg StatusPickerConfig) *models.InlineKeyboardMarkup {
	current := strings.TrimSpace(cfg.CurrentStatus)

	var rows [][]models.InlineKeyboardButton
	for _, opt := range cfg.Options {
		label := fmt.Sprintf("%s %s", format.StatusEmoji(opt.Name), opt.Name)
		if current != "" && strings.EqualFold(current, opt.Name) {
			label = "✓ " + label
		}
		rows = append(rows, []models.InlineKeyboardButton{
			{
				Text:         label,
				CallbackData: cfg.SelectCallback(opt.Code),
			},
		})
	}

	backLabel := cfg.BackLabel
	if backLabel == "" {
		backLabel = "« Back"
	}
	if cfg.BackCallback != "" {
		rows = append(rows, []models.InlineKeyboardButton{
			{
				Text:         backLabel,
				CallbackData: cfg.BackCallback,
			},
		})
	}

	return &models.InlineKeyboardMarkup{InlineKeyboard: rows}
}
