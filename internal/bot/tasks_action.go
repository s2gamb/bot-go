package bot

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/s2gamb/bot-go/internal/format"
	"github.com/s2gamb/bot-go/internal/sdp"
	sdpapi "github.com/s2gamb/sdp-go"
)

const tasksActionID = "tsk"

// TasksProvider implements DetailActionProvider for viewing a ticket's tasks.
type TasksProvider struct {
	sdp     *sdp.Service
	perPage int
	logger  *slog.Logger
}

// NewTasksProvider creates a new read-only TasksProvider with a reserved Add Task placeholder button.
func NewTasksProvider(sdpSvc *sdp.Service, perPage int, logger *slog.Logger) *TasksProvider {
	if perPage < 1 {
		perPage = 8
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &TasksProvider{
		sdp:     sdpSvc,
		perPage: perPage,
		logger:  logger,
	}
}

// ID returns the short callback identifier for this provider.
func (p *TasksProvider) ID() string {
	return tasksActionID
}

// Button always returns the Tasks button on the ticket detail screen without making extra API calls.
func (p *TasksProvider) Button(req *sdpapi.DefaultRequest, filter sdp.FilterKind, page int) *models.InlineKeyboardButton {
	if req == nil || req.ID == "" {
		return nil
	}
	return &models.InlineKeyboardButton{
		Text:         "✅ Tasks",
		CallbackData: EncodeActionCallback(p.ID(), req.ID, filter, page),
	}
}

// Handle dispatches task list pagination, task detail viewing, and the Add Task placeholder.
func (p *TasksProvider) Handle(ctx context.Context, ac *ActionContext) {
	switch {
	case ac.Sub == "":
		p.renderTaskList(ctx, ac, 1)

	case ac.Sub == "add":
		_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: ac.Callback.ID,
			Text:            "Adding tasks is coming soon.",
			ShowAlert:       true,
		})

	case strings.HasPrefix(ac.Sub, "p:"):
		taskPage, err := strconv.Atoi(strings.TrimPrefix(ac.Sub, "p:"))
		if err != nil || taskPage < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		p.renderTaskList(ctx, ac, taskPage)

	case strings.HasPrefix(ac.Sub, "v:"):
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "v:"), ":")
		if len(parts) != 2 || parts[0] == "" {
			p.answerInvalid(ctx, ac)
			return
		}
		taskPage, err := strconv.Atoi(parts[1])
		if err != nil || taskPage < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		p.renderTaskDetail(ctx, ac, parts[0], taskPage)

	default:
		p.answerInvalid(ctx, ac)
	}
}

func (p *TasksProvider) renderTaskList(ctx context.Context, ac *ActionContext, taskPage int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	resp, err := p.sdp.ListTasks(ctx, ac.Token, ac.TicketID, taskPage, p.perPage)
	if err != nil {
		ac.HandleSDPErr(ctx, err)
		return
	}

	text := format.FormatTaskListHeader(ac.TicketID, taskPage, len(resp.Tasks))

	var rows [][]models.InlineKeyboardButton

	// Task item buttons (1 per row)
	for _, task := range resp.Tasks {
		rows = append(rows, []models.InlineKeyboardButton{
			{
				Text: format.FormatTaskButtonLabel(task),
				CallbackData: EncodeActionSubCallback(
					p.ID(),
					ac.TicketID,
					ac.Filter,
					ac.Page,
					fmt.Sprintf("v:%s:%d", task.ID, taskPage),
				),
			},
		})
	}

	// Pagination row (shown only when multiple pages exist)
	if taskPage > 1 || resp.ListInfo.HasMoreRows {
		var navRow []models.InlineKeyboardButton
		if taskPage > 1 {
			navRow = append(navRow, models.InlineKeyboardButton{
				Text: "« Prev",
				CallbackData: EncodeActionSubCallback(
					p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("p:%d", taskPage-1),
				),
			})
		}
		navRow = append(navRow, models.InlineKeyboardButton{
			Text:         fmt.Sprintf("Page %d", taskPage),
			CallbackData: CallbackNoop,
		})
		if resp.ListInfo.HasMoreRows {
			navRow = append(navRow, models.InlineKeyboardButton{
				Text: "Next »",
				CallbackData: EncodeActionSubCallback(
					p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("p:%d", taskPage+1),
				),
			})
		}
		rows = append(rows, navRow)
	}

	// Reserved action row for adding tasks (shown even when list is empty)
	rows = append(rows, []models.InlineKeyboardButton{
		{
			Text:         "➕ Add Task",
			CallbackData: EncodeActionSubCallback(p.ID(), ac.TicketID, ac.Filter, ac.Page, "add"),
		},
	})

	// Bottom navigation row
	rows = append(rows, []models.InlineKeyboardButton{
		{
			Text: "🔄 Refresh",
			CallbackData: EncodeActionSubCallback(
				p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("p:%d", taskPage),
			),
		},
		{
			Text:         "« Back to Ticket",
			CallbackData: EncodeDetailCallback(ac.TicketID, ac.Filter, ac.Page),
		},
	})

	_, _ = ac.Bot.EditMessageText(ctx, &tgbot.EditMessageTextParams{
		ChatID:    ac.ChatID,
		MessageID: ac.MessageID,
		ParseMode: models.ParseModeHTML,
		Text:      text,
		LinkPreviewOptions: &models.LinkPreviewOptions{
			IsDisabled: tgbot.True(),
		},
		ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: rows},
	})
}

func (p *TasksProvider) renderTaskDetail(ctx context.Context, ac *ActionContext, taskID string, taskPage int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	task, err := p.sdp.GetTask(ctx, ac.Token, ac.TicketID, taskID)
	if err != nil {
		ac.HandleSDPErr(ctx, err)
		return
	}

	text := format.FormatTaskDetail(ac.TicketID, task)

	rows := [][]models.InlineKeyboardButton{
		{
			{
				Text: "🔄 Refresh",
				CallbackData: EncodeActionSubCallback(
					p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("v:%s:%d", taskID, taskPage),
				),
			},
			{
				Text: "« Back to Tasks",
				CallbackData: EncodeActionSubCallback(
					p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("p:%d", taskPage),
				),
			},
		},
		{
			{
				Text:         "« Back to Ticket",
				CallbackData: EncodeDetailCallback(ac.TicketID, ac.Filter, ac.Page),
			},
		},
	}

	_, _ = ac.Bot.EditMessageText(ctx, &tgbot.EditMessageTextParams{
		ChatID:    ac.ChatID,
		MessageID: ac.MessageID,
		ParseMode: models.ParseModeHTML,
		Text:      text,
		LinkPreviewOptions: &models.LinkPreviewOptions{
			IsDisabled: tgbot.True(),
		},
		ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: rows},
	})
}

func (p *TasksProvider) answerInvalid(ctx context.Context, ac *ActionContext) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "Invalid task action.",
	})
}
