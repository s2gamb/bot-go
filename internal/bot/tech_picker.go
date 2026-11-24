package bot

import (
	"fmt"

	"github.com/go-telegram/bot/models"
	"github.com/s2gamb/bot-go/internal/store"
)

// TechPickerConfig configures a reusable, stateless paginated technician selector keyboard
// suitable for granular field editing (Tasks, Tickets, Request Creation dialogs).
type TechPickerConfig struct {
	Reps           []store.SupportRep
	CurrentOwnerID string
	Page           int
	HasMore        bool
	AllowUnassign  bool
	SelectCallback func(techID string) string // techID == "" represents Unassign
	PageCallback   func(page int) string
	BackCallback   string
	BackLabel      string
}

// BuildTechPickerKeyboard builds a paginated inline keyboard for choosing a support rep.
func BuildTechPickerKeyboard(cfg TechPickerConfig) *models.InlineKeyboardMarkup {
	page := cfg.Page
	if page < 1 {
		page = 1
	}

	var rows [][]models.InlineKeyboardButton

	for _, rep := range cfg.Reps {
		label := rep.Name
		if cfg.CurrentOwnerID != "" && rep.SDPTechnicianID == cfg.CurrentOwnerID {
			label = "✓ " + label
		}
		rows = append(rows, []models.InlineKeyboardButton{
			{
				Text:         label,
				CallbackData: cfg.SelectCallback(rep.SDPTechnicianID),
			},
		})
	}

	if cfg.AllowUnassign {
		unassignLabel := "🚫 Unassign"
		if cfg.CurrentOwnerID == "" {
			unassignLabel = "✓ 🚫 Unassign"
		}
		rows = append(rows, []models.InlineKeyboardButton{
			{
				Text:         unassignLabel,
				CallbackData: cfg.SelectCallback(""),
			},
		})
	}

	if page > 1 || cfg.HasMore {
		var navRow []models.InlineKeyboardButton
		if page > 1 {
			navRow = append(navRow, models.InlineKeyboardButton{
				Text:         "« Prev",
				CallbackData: cfg.PageCallback(page - 1),
			})
		}
		navRow = append(navRow, models.InlineKeyboardButton{
			Text:         fmt.Sprintf("Page %d", page),
			CallbackData: CallbackNoop,
		})
		if cfg.HasMore {
			navRow = append(navRow, models.InlineKeyboardButton{
				Text:         "Next »",
				CallbackData: cfg.PageCallback(page + 1),
			})
		}
		rows = append(rows, navRow)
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
