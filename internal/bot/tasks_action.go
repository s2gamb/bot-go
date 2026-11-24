package bot

import (
	"context"
	"fmt"
	stdhtml "html"
	"log/slog"
	"strconv"
	"strings"
	"unicode/utf8"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/s2gamb/bot-go/internal/format"
	"github.com/s2gamb/bot-go/internal/sdp"
	"github.com/s2gamb/bot-go/internal/store"
	sdpapi "github.com/s2gamb/sdp-go"
)

const (
	tasksActionID      = "tsk"
	stepTaskAddTitle   = "add_title"
	maxTaskTitleRunes  = 250
	unassignOwnerToken = "0"
)

// TasksProvider implements DetailActionProvider and TextInputProvider for viewing,
// creating, and reassigning tasks on a ticket.
type TasksProvider struct {
	sdp      *sdp.Service
	repStore *store.SupportRepStore
	perPage  int
	logger   *slog.Logger
}

// NewTasksProvider creates a new TasksProvider.
func NewTasksProvider(sdpSvc *sdp.Service, repStore *store.SupportRepStore, perPage int, logger *slog.Logger) *TasksProvider {
	if perPage < 1 {
		perPage = 8
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &TasksProvider{
		sdp:      sdpSvc,
		repStore: repStore,
		perPage:  perPage,
		logger:   logger,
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

// Handle dispatches task list pagination, task detail viewing, Add Task prompt, and cancel.
func (p *TasksProvider) Handle(ctx context.Context, ac *ActionContext) {
	switch {
	case ac.Sub == "":
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
		p.renderTaskList(ctx, ac, 1)

	case ac.Sub == "add":
		p.startAddTask(ctx, ac)

	case ac.Sub == "cancel":
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
		p.renderTaskList(ctx, ac, 1)

	case strings.HasPrefix(ac.Sub, "p:"):
		taskPage, err := strconv.Atoi(strings.TrimPrefix(ac.Sub, "p:"))
		if err != nil || taskPage < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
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
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
		p.renderTaskDetail(ctx, ac, parts[0], taskPage)

	case strings.HasPrefix(ac.Sub, "ot:"):
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "ot:"), ":")
		if len(parts) != 3 || parts[0] == "" {
			p.answerInvalid(ctx, ac)
			return
		}
		taskPage, err1 := strconv.Atoi(parts[1])
		repPage, err2 := strconv.Atoi(parts[2])
		if err1 != nil || taskPage < 1 || err2 != nil || repPage < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
		p.renderOwnerPicker(ctx, ac, parts[0], taskPage, repPage)

	case strings.HasPrefix(ac.Sub, "os:"):
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "os:"), ":")
		if len(parts) != 3 || parts[0] == "" || parts[2] == "" {
			p.answerInvalid(ctx, ac)
			return
		}
		taskPage, err := strconv.Atoi(parts[1])
		if err != nil || taskPage < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
		p.applyOwnerChange(ctx, ac, parts[0], taskPage, parts[2])

	default:
		p.answerInvalid(ctx, ac)
	}
}

func (p *TasksProvider) startAddTask(ctx context.Context, ac *ActionContext) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	ac.Dialogs.Set(ac.Tech.TelegramUserID, &PendingDialog{
		ActionID:      p.ID(),
		Step:          stepTaskAddTitle,
		TicketID:      ac.TicketID,
		Filter:        ac.Filter,
		Page:          ac.Page,
		TaskPage:      1,
		ChatID:        ac.ChatID,
		EditMessageID: ac.MessageID,
	})

	p.editOrSend(
		ctx,
		ac.Bot,
		ac.ChatID,
		ac.MessageID,
		formatAddTaskPrompt(ac.TicketID, ""),
		p.cancelKeyboard(ac.TicketID, ac.Filter, ac.Page),
	)
}

// HandleText processes the technician's follow-up text message when adding a task.
func (p *TasksProvider) HandleText(ctx context.Context, tc *TextContext) {
	if tc.Dialog == nil || tc.Dialog.Step != stepTaskAddTitle {
		tc.Dialogs.Clear(tc.Tech.TelegramUserID)
		return
	}

	// Best-effort delete of the user's title message to keep the DM chat clean.
	_, _ = tc.Bot.DeleteMessage(ctx, &tgbot.DeleteMessageParams{
		ChatID:    tc.Message.Chat.ID,
		MessageID: tc.Message.ID,
	})

	title := strings.TrimSpace(tc.Message.Text)
	if title == "" || utf8.RuneCountInString(title) > maxTaskTitleRunes {
		p.editOrSend(
			ctx,
			tc.Bot,
			tc.Dialog.ChatID,
			tc.Dialog.EditMessageID,
			formatAddTaskPrompt(
				tc.Dialog.TicketID,
				fmt.Sprintf("⚠️ Task title must be between 1 and %d characters. Please try again.", maxTaskTitleRunes),
			),
			p.cancelKeyboard(tc.Dialog.TicketID, tc.Dialog.Filter, tc.Dialog.Page),
		)
		return
	}

	created, err := p.sdp.CreateTask(
		ctx,
		tc.Token,
		tc.Dialog.TicketID,
		title,
		tc.Tech.SDPTechnicianID,
	)
	if err != nil {
		tc.Dialogs.Clear(tc.Tech.TelegramUserID)
		tc.HandleSDPErr(ctx, err)
		return
	}

	tc.Dialogs.Clear(tc.Tech.TelegramUserID)

	taskPage := tc.Dialog.TaskPage
	if taskPage < 1 {
		taskPage = 1
	}

	text := "✅ <i>Task created!</i>\n\n" + format.FormatTaskDetail(tc.Dialog.TicketID, created)
	kb := p.taskDetailKeyboard(tc.Dialog.TicketID, created.ID, tc.Dialog.Filter, tc.Dialog.Page, taskPage)

	p.editOrSend(ctx, tc.Bot, tc.Dialog.ChatID, tc.Dialog.EditMessageID, text, kb)
}

// HandleCancel returns the technician to the ticket's task list when /cancel is sent.
func (p *TasksProvider) HandleCancel(ctx context.Context, tc *TextContext) {
	if tc.Dialog == nil {
		return
	}
	taskPage := tc.Dialog.TaskPage
	if taskPage < 1 {
		taskPage = 1
	}
	p.renderTaskListFor(
		ctx,
		tc.Bot,
		tc.Dialog.ChatID,
		tc.Dialog.EditMessageID,
		tc.Token,
		tc.Dialog.TicketID,
		tc.Dialog.Filter,
		tc.Dialog.Page,
		taskPage,
		tc.HandleSDPErr,
	)
}

func (p *TasksProvider) renderTaskList(ctx context.Context, ac *ActionContext, taskPage int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	p.renderTaskListFor(
		ctx,
		ac.Bot,
		ac.ChatID,
		ac.MessageID,
		ac.Token,
		ac.TicketID,
		ac.Filter,
		ac.Page,
		taskPage,
		ac.HandleSDPErr,
	)
}

func (p *TasksProvider) renderTaskListFor(
	ctx context.Context,
	b *tgbot.Bot,
	chatID int64,
	editMessageID int,
	token string,
	ticketID string,
	filter sdp.FilterKind,
	page int,
	taskPage int,
	handleSDPErr func(ctx context.Context, err error),
) {
	resp, err := p.sdp.ListTasks(ctx, token, ticketID, taskPage, p.perPage)
	if err != nil {
		handleSDPErr(ctx, err)
		return
	}

	text := format.FormatTaskListHeader(ticketID, taskPage, len(resp.Tasks))

	var rows [][]models.InlineKeyboardButton

	// Task item buttons (1 per row)
	for _, task := range resp.Tasks {
		rows = append(rows, []models.InlineKeyboardButton{
			{
				Text: format.FormatTaskButtonLabel(task),
				CallbackData: EncodeActionSubCallback(
					p.ID(),
					ticketID,
					filter,
					page,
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
					p.ID(), ticketID, filter, page, fmt.Sprintf("p:%d", taskPage-1),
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
					p.ID(), ticketID, filter, page, fmt.Sprintf("p:%d", taskPage+1),
				),
			})
		}
		rows = append(rows, navRow)
	}

	// Action row for adding tasks (shown even when list is empty)
	rows = append(rows, []models.InlineKeyboardButton{
		{
			Text:         "➕ Add Task",
			CallbackData: EncodeActionSubCallback(p.ID(), ticketID, filter, page, "add"),
		},
	})

	// Bottom navigation row
	rows = append(rows, []models.InlineKeyboardButton{
		{
			Text: "🔄 Refresh",
			CallbackData: EncodeActionSubCallback(
				p.ID(), ticketID, filter, page, fmt.Sprintf("p:%d", taskPage),
			),
		},
		{
			Text:         "« Back to Ticket",
			CallbackData: EncodeDetailCallback(ticketID, filter, page),
		},
	})

	p.editOrSend(ctx, b, chatID, editMessageID, text, &models.InlineKeyboardMarkup{InlineKeyboard: rows})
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
	kb := p.taskDetailKeyboard(ac.TicketID, taskID, ac.Filter, ac.Page, taskPage)

	p.editOrSend(ctx, ac.Bot, ac.ChatID, ac.MessageID, text, kb)
}

func (p *TasksProvider) renderOwnerPicker(ctx context.Context, ac *ActionContext, taskID string, taskPage, repPage int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	task, err := p.sdp.GetTask(ctx, ac.Token, ac.TicketID, taskID)
	if err != nil {
		ac.HandleSDPErr(ctx, err)
		return
	}

	var currentOwnerID string
	if task != nil && task.Owner != nil {
		currentOwnerID = strings.TrimSpace(task.Owner.ID)
	}

	reps, hasMore, err := p.repStore.ListPage(ctx, repPage, p.perPage)
	if err != nil {
		p.logger.Error("failed to load support reps from sqlite", "err", err)
		p.editOrSend(
			ctx,
			ac.Bot,
			ac.ChatID,
			ac.MessageID,
			"⚠️ Failed to load support reps list. Please try again.",
			p.taskDetailKeyboard(ac.TicketID, taskID, ac.Filter, ac.Page, taskPage),
		)
		return
	}

	var b strings.Builder
	fmt.Fprintf(&b, "👤 <b>Change Technician for Task #%s</b> — Page %d\n", stdhtml.EscapeString(taskID), repPage)
	if len(reps) == 0 && repPage == 1 {
		b.WriteString("\n<i>No synced support reps found. Run sync-groups or restart the bot to sync.</i>")
	} else {
		b.WriteString("<i>Select a support rep below:</i>")
	}

	kb := BuildTechPickerKeyboard(TechPickerConfig{
		Reps:           reps,
		CurrentOwnerID: currentOwnerID,
		Page:           repPage,
		HasMore:        hasMore,
		AllowUnassign:  true,
		SelectCallback: func(techID string) string {
			target := techID
			if target == "" {
				target = unassignOwnerToken
			}
			return EncodeActionSubCallback(
				p.ID(), ac.TicketID, ac.Filter, ac.Page,
				fmt.Sprintf("os:%s:%d:%s", taskID, taskPage, target),
			)
		},
		PageCallback: func(nextPage int) string {
			return EncodeActionSubCallback(
				p.ID(), ac.TicketID, ac.Filter, ac.Page,
				fmt.Sprintf("ot:%s:%d:%d", taskID, taskPage, nextPage),
			)
		},
		BackCallback: EncodeActionSubCallback(
			p.ID(), ac.TicketID, ac.Filter, ac.Page,
			fmt.Sprintf("v:%s:%d", taskID, taskPage),
		),
		BackLabel: "« Back to Task",
	})

	p.editOrSend(ctx, ac.Bot, ac.ChatID, ac.MessageID, b.String(), kb)
}

func (p *TasksProvider) applyOwnerChange(ctx context.Context, ac *ActionContext, taskID string, taskPage int, ownerToken string) {
	ownerID := ownerToken
	toast := "✅ Technician updated."
	if ownerToken == unassignOwnerToken {
		ownerID = ""
		toast = "✅ Task unassigned."
	}

	updated, err := p.sdp.UpdateTaskOwner(ctx, ac.Token, ac.TicketID, taskID, ownerID)
	if err != nil {
		_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: ac.Callback.ID,
		})
		ac.HandleSDPErr(ctx, err)
		return
	}

	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            toast,
	})

	text := format.FormatTaskDetail(ac.TicketID, updated)
	kb := p.taskDetailKeyboard(ac.TicketID, taskID, ac.Filter, ac.Page, taskPage)

	p.editOrSend(ctx, ac.Bot, ac.ChatID, ac.MessageID, text, kb)
}

func (p *TasksProvider) taskDetailKeyboard(ticketID, taskID string, filter sdp.FilterKind, page, taskPage int) *models.InlineKeyboardMarkup {
	rows := [][]models.InlineKeyboardButton{
		{
			{
				Text: "👤 Change Technician",
				CallbackData: EncodeActionSubCallback(
					p.ID(), ticketID, filter, page, fmt.Sprintf("ot:%s:%d:1", taskID, taskPage),
				),
			},
		},
		{
			{
				Text: "🔄 Refresh",
				CallbackData: EncodeActionSubCallback(
					p.ID(), ticketID, filter, page, fmt.Sprintf("v:%s:%d", taskID, taskPage),
				),
			},
			{
				Text: "« Back to Tasks",
				CallbackData: EncodeActionSubCallback(
					p.ID(), ticketID, filter, page, fmt.Sprintf("p:%d", taskPage),
				),
			},
		},
		{
			{
				Text:         "« Back to Ticket",
				CallbackData: EncodeDetailCallback(ticketID, filter, page),
			},
		},
	}
	return &models.InlineKeyboardMarkup{InlineKeyboard: rows}
}

func (p *TasksProvider) cancelKeyboard(ticketID string, filter sdp.FilterKind, page int) *models.InlineKeyboardMarkup {
	return &models.InlineKeyboardMarkup{
		InlineKeyboard: [][]models.InlineKeyboardButton{
			{
				{
					Text:         "❌ Cancel",
					CallbackData: EncodeActionSubCallback(p.ID(), ticketID, filter, page, "cancel"),
				},
			},
		},
	}
}

func (p *TasksProvider) editOrSend(
	ctx context.Context,
	b *tgbot.Bot,
	chatID int64,
	editMessageID int,
	text string,
	kb *models.InlineKeyboardMarkup,
) {
	if editMessageID > 0 {
		if _, err := b.EditMessageText(ctx, &tgbot.EditMessageTextParams{
			ChatID:    chatID,
			MessageID: editMessageID,
			ParseMode: models.ParseModeHTML,
			Text:      text,
			LinkPreviewOptions: &models.LinkPreviewOptions{
				IsDisabled: tgbot.True(),
			},
			ReplyMarkup: kb,
		}); err == nil {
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
		ReplyMarkup: kb,
	})
}

func (p *TasksProvider) answerInvalid(ctx context.Context, ac *ActionContext) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "Invalid task action.",
	})
}

func formatAddTaskPrompt(ticketID, validationErr string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "➕ <b>New Task for Ticket #%s</b>\n\n", stdhtml.EscapeString(ticketID))
	if validationErr != "" {
		fmt.Fprintf(&b, "%s\n\n", stdhtml.EscapeString(validationErr))
	}
	b.WriteString("Send the task title as a message below.\n")
	fmt.Fprintf(&b, "<i>The task will be assigned to you with status \"%s\".</i>\n", stdhtml.EscapeString(sdp.StatusOpen))
	b.WriteString("<i>Click Cancel or send /cancel to abort.</i>")
	return b.String()
}
