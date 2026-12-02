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
	"github.com/s2gamb/bot-go/internal/config"
	"github.com/s2gamb/bot-go/internal/format"
	"github.com/s2gamb/bot-go/internal/sdp"
	"github.com/s2gamb/bot-go/internal/store"
	sdpapi "github.com/s2gamb/bot-go/pkg/sdp"
)

const (
	tasksActionID      = ActionRouteTasks
	stepTaskAddTitle   = "add_title"
	stepTaskEditDesc   = "edit_desc"
	stepTaskDoneDesc   = "done_desc"
	maxTaskTitleRunes  = 250
	maxTaskDescRunes   = 4000
	unassignOwnerToken = "0"
)

var (
	_ Module               = (*TasksProvider)(nil)
	_ DetailActionProvider = (*TasksProvider)(nil)
	_ TextInputProvider    = (*TasksProvider)(nil)
	_ UIConfigurable       = (*TasksProvider)(nil)
	_ ModuleGate           = (*TasksProvider)(nil)
)

func init() {
	config.RegisterModuleConfigSpec(config.ModuleConfigSpec{
		Name: config.ModuleTasks,
		Capabilities: []string{
			"create",
			"mark_done",
			"edit_status",
			"edit_owner",
			"edit_description",
			"delete",
		},
		Screens: []config.ScreenSpec{
			{
				Screen:         config.ScreenTaskList,
				AllowedActions: []string{config.ActionAdd},
				DefaultGrid:    [][]string{{config.ActionAdd}},
				ParentActions:  map[string][]string{config.ScreenTicketDetail: {config.ActionTasks}},
			},
			{
				Screen: config.ScreenTaskDetail,
				AllowedActions: []string{
					config.ActionMarkDone,
					config.ActionFiles,
					config.ActionEdit,
					config.ActionStatus,
					config.ActionOwner,
					config.ActionDescription,
					config.ActionDelete,
				},
				DefaultGrid: [][]string{
					{config.ActionMarkDone},
					{config.ActionFiles},
					{config.ActionEdit},
					{config.ActionDelete},
				},
			},
			{
				Screen:         config.ScreenTaskEdit,
				AllowedActions: []string{config.ActionOwner, config.ActionStatus, config.ActionDescription, config.ActionDelete},
				DefaultGrid:    [][]string{{config.ActionOwner}, {config.ActionStatus}, {config.ActionDescription}},
			},
		},
	})
}

// TasksModule constructs a TasksProvider from shared ModuleDeps.
func TasksModule(deps ModuleDeps) Module {
	return NewTasksProvider(deps.SDP, deps.RepStore, deps.PerPage, deps.Logger)
}

// TasksProvider implements DetailActionProvider and TextInputProvider for viewing,
// creating, completing, editing, and deleting tasks on a ticket.
type TasksProvider struct {
	sdp      *sdp.Service
	repStore *store.SupportRepStore
	perPage  int
	logger   *slog.Logger
	ui       *config.UIConfig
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
		ui:       config.DefaultUIConfig(),
	}
}

// SetUIConfig attaches declarative feature, flow, and layout configuration to TasksProvider.
func (p *TasksProvider) SetUIConfig(ui *config.UIConfig) {
	if ui == nil {
		p.ui = config.DefaultUIConfig()
		return
	}
	p.ui = ui
}

func (p *TasksProvider) uiConfig() *config.UIConfig {
	if p == nil || p.ui == nil {
		return config.DefaultUIConfig()
	}
	return p.ui
}

// ID returns the short callback identifier for this provider.
func (p *TasksProvider) ID() string {
	return tasksActionID
}

// Enabled reports whether the Tasks module is enabled in ui.
func (p *TasksProvider) Enabled(ui *config.UIConfig) bool {
	if ui == nil {
		return true
	}
	return ui.Features.TasksEnabled
}

func (p *TasksProvider) formatter() *format.Formatter {
	return format.NewFormatter(p.sdp.Statuses(), nil).WithBaseURL(p.sdp.BaseURL())
}

func (p *TasksProvider) hasAnyEditFeature() bool {
	ui := p.uiConfig()
	f := ui.Features
	for _, row := range ui.ScreenGrid(config.ScreenTaskEdit) {
		for _, actionID := range row {
			switch actionID {
			case config.ActionOwner:
				if f.TasksEditOwner {
					return true
				}
			case config.ActionStatus:
				if f.TasksEditStatus {
					return true
				}
			case config.ActionDescription:
				if f.TasksEditDescription {
					return true
				}
			case config.ActionDelete:
				if f.TasksDelete {
					return true
				}
			}
		}
	}
	return false
}

func (p *TasksProvider) actionUsesEditSubmenu(actionID string) bool {
	ui := p.uiConfig()
	return ui.HasScreenAction(config.ScreenTaskDetail, config.ActionEdit) &&
		p.hasAnyEditFeature() &&
		ui.HasScreenAction(config.ScreenTaskEdit, actionID) &&
		!ui.HasScreenAction(config.ScreenTaskDetail, actionID)
}

// TicketButtons exposes the "tasks" button for the Ticket Detail action grid without extra API calls.
func (p *TasksProvider) TicketButtons(bc TicketButtonContext) map[string]models.InlineKeyboardButton {
	if bc.Req == nil || bc.Req.ID == "" || !p.uiConfig().Features.TasksEnabled {
		return nil
	}
	return map[string]models.InlineKeyboardButton{
		config.ActionTasks: {
			Text:         "Tasks",
			CallbackData: EncodeActionCallback(p.ID(), bc.Req.ID, bc.Filter, bc.Page),
		},
	}
}

// Handle dispatches task list pagination, task detail viewing, Add Task prompt, edits, and cancel.
func (p *TasksProvider) Handle(ctx context.Context, ac *ActionContext) {
	ui := p.uiConfig()
	if !ui.Features.TasksEnabled {
		p.answerDisabled(ctx, ac)
		return
	}

	switch {
	case ac.Sub == "":
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
		p.renderTaskList(ctx, ac, 1)

	case ac.Sub == "add":
		if !ui.Features.TasksCreate {
			p.answerDisabled(ctx, ac)
			return
		}
		p.startAddTask(ctx, ac)

	case ac.Sub == "cancel":
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
		p.renderTaskList(ctx, ac, 1)

	case strings.HasPrefix(ac.Sub, "p:"):
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "p:"), ":")
		if len(parts) != 1 && len(parts) != 2 {
			p.answerInvalid(ctx, ac)
			return
		}
		taskPage, err := strconv.Atoi(parts[0])
		if err != nil || taskPage < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		var returnPage int
		if len(parts) == 2 {
			rp, err := strconv.Atoi(parts[1])
			if err != nil || rp < 2 {
				p.answerInvalid(ctx, ac)
				return
			}
			returnPage = rp
		}
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
		p.renderTaskListWithReturn(ctx, ac, taskPage, returnPage)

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

	case strings.HasPrefix(ac.Sub, "ed:"):
		if !p.hasAnyEditFeature() {
			p.answerDisabled(ctx, ac)
			return
		}
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "ed:"), ":")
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
		p.renderEditMenu(ctx, ac, parts[0], taskPage)

	case strings.HasPrefix(ac.Sub, "st:"):
		if !ui.Features.TasksEditStatus {
			p.answerDisabled(ctx, ac)
			return
		}
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "st:"), ":")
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
		p.renderStatusPicker(ctx, ac, parts[0], taskPage)

	case strings.HasPrefix(ac.Sub, "ss:"):
		if !ui.Features.TasksEditStatus {
			p.answerDisabled(ctx, ac)
			return
		}
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "ss:"), ":")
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
		p.applyStatusChange(ctx, ac, parts[0], taskPage, parts[2])

	case strings.HasPrefix(ac.Sub, "ds:"):
		if !ui.Features.TasksEditDescription {
			p.answerDisabled(ctx, ac)
			return
		}
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "ds:"), ":")
		if len(parts) != 2 || parts[0] == "" {
			p.answerInvalid(ctx, ac)
			return
		}
		taskPage, err := strconv.Atoi(parts[1])
		if err != nil || taskPage < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		p.startEditDescription(ctx, ac, parts[0], taskPage)

	case strings.HasPrefix(ac.Sub, "dsc:"):
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "dsc:"), ":")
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
		if p.actionUsesEditSubmenu(config.ActionDescription) {
			p.renderEditMenu(ctx, ac, parts[0], taskPage)
		} else {
			p.renderTaskDetail(ctx, ac, parts[0], taskPage)
		}

	case strings.HasPrefix(ac.Sub, "dl:"):
		if !ui.Features.TasksDelete {
			p.answerDisabled(ctx, ac)
			return
		}
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "dl:"), ":")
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
		if !ui.Flows.TaskDeleteConfirm {
			p.applyDeleteTask(ctx, ac, parts[0], taskPage)
			return
		}
		p.renderDeleteConfirm(ctx, ac, parts[0], taskPage)

	case strings.HasPrefix(ac.Sub, "dlc:"):
		if !ui.Features.TasksDelete {
			p.answerDisabled(ctx, ac)
			return
		}
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "dlc:"), ":")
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
		p.applyDeleteTask(ctx, ac, parts[0], taskPage)

	case strings.HasPrefix(ac.Sub, "dn:"):
		if !ui.Features.TasksMarkDone {
			p.answerDisabled(ctx, ac)
			return
		}
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "dn:"), ":")
		if len(parts) != 2 || parts[0] == "" {
			p.answerInvalid(ctx, ac)
			return
		}
		taskPage, err := strconv.Atoi(parts[1])
		if err != nil || taskPage < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		p.handleMarkDone(ctx, ac, parts[0], taskPage)

	case strings.HasPrefix(ac.Sub, "dnc:"):
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "dnc:"), ":")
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
		if !ui.Features.TasksEditOwner {
			p.answerDisabled(ctx, ac)
			return
		}
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "ot:"), ":")
		if (len(parts) != 3 && len(parts) != 4) || parts[0] == "" {
			p.answerInvalid(ctx, ac)
			return
		}
		taskPage, err1 := strconv.Atoi(parts[1])
		repPage, err2 := strconv.Atoi(parts[2])
		if err1 != nil || taskPage < 1 || err2 != nil || repPage < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		var returnPage int
		if len(parts) == 4 {
			rp, err := strconv.Atoi(parts[3])
			if err != nil || rp < 2 {
				p.answerInvalid(ctx, ac)
				return
			}
			returnPage = rp
		}
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
		p.renderOwnerPicker(ctx, ac, parts[0], taskPage, repPage, returnPage)

	case strings.HasPrefix(ac.Sub, "os:"):
		if !ui.Features.TasksEditOwner {
			p.answerDisabled(ctx, ac)
			return
		}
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

	case strings.HasPrefix(ac.Sub, "at:"):
		if !ui.Features.FilesEnabled {
			p.answerDisabled(ctx, ac)
			return
		}
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "at:"), ":")
		if (len(parts) < 2 || len(parts) > 4) || parts[0] == "" {
			p.answerInvalid(ctx, ac)
			return
		}
		taskPage, err := strconv.Atoi(parts[1])
		if err != nil || taskPage < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		attPage := 1
		if len(parts) >= 3 {
			ap, err := strconv.Atoi(parts[2])
			if err != nil || ap < 1 {
				p.answerInvalid(ctx, ac)
				return
			}
			attPage = ap
		}
		var returnPage int
		if len(parts) == 4 {
			rp, err := strconv.Atoi(parts[3])
			if err != nil || rp < 2 {
				p.answerInvalid(ctx, ac)
				return
			}
			returnPage = rp
		}
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
		p.renderTaskAttachmentPicker(ctx, ac, parts[0], taskPage, attPage, returnPage)

	case strings.HasPrefix(ac.Sub, "fa:"):
		if !ui.Features.FilesEnabled {
			p.answerDisabled(ctx, ac)
			return
		}
		parts := strings.SplitN(strings.TrimPrefix(ac.Sub, "fa:"), ":", 3)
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
		p.downloadTaskAttachmentByID(ctx, ac, parts[0], taskPage, parts[2])

	case strings.HasPrefix(ac.Sub, "fx:"):
		if !ui.Features.FilesEnabled {
			p.answerDisabled(ctx, ac)
			return
		}
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "fx:"), ":")
		if len(parts) != 3 || parts[0] == "" {
			p.answerInvalid(ctx, ac)
			return
		}
		taskPage, err1 := strconv.Atoi(parts[1])
		attIdx, err2 := strconv.Atoi(parts[2])
		if err1 != nil || taskPage < 1 || err2 != nil || attIdx < 0 {
			p.answerInvalid(ctx, ac)
			return
		}
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
		p.downloadTaskAttachmentByIndex(ctx, ac, parts[0], taskPage, attIdx)

	case strings.HasPrefix(ac.Sub, "fi:"):
		if !ui.Features.FilesEnabled {
			p.answerDisabled(ctx, ac)
			return
		}
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "fi:"), ":")
		if len(parts) != 3 || parts[0] == "" {
			p.answerInvalid(ctx, ac)
			return
		}
		taskPage, err1 := strconv.Atoi(parts[1])
		imgIdx, err2 := strconv.Atoi(parts[2])
		if err1 != nil || taskPage < 1 || err2 != nil || imgIdx < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
		p.downloadTaskInlineImage(ctx, ac, parts[0], taskPage, imgIdx)

	case strings.HasPrefix(ac.Sub, "fall:"):
		if !ui.Features.FilesEnabled {
			p.answerDisabled(ctx, ac)
			return
		}
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "fall:"), ":")
		if len(parts) != 3 || parts[0] == "" {
			p.answerInvalid(ctx, ac)
			return
		}
		taskPage, err1 := strconv.Atoi(parts[1])
		attPage, err2 := strconv.Atoi(parts[2])
		if err1 != nil || taskPage < 1 || err2 != nil || attPage < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
		p.downloadTaskBatch(ctx, ac, parts[0], taskPage, attPage)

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

	EditOrSendMessage(
		ctx,
		ac.Bot,
		ac.ChatID,
		ac.MessageID,
		formatAddTaskPrompt(ac.TicketID, p.sdp.Statuses().TaskInitialStatus(), ""),
		p.cancelKeyboard(ac.TicketID, ac.Filter, ac.Page),
	)
}

// HandleText processes follow-up text messages for active task dialogs (Add Task, Edit Description, Mark Done).
func (p *TasksProvider) HandleText(ctx context.Context, tc *TextContext) {
	if tc.Dialog == nil || !p.uiConfig().Features.TasksEnabled {
		tc.Dialogs.Clear(tc.Tech.TelegramUserID)
		return
	}

	ui := p.uiConfig()
	switch tc.Dialog.Step {
	case stepTaskAddTitle:
		if !ui.Features.TasksCreate {
			tc.Dialogs.Clear(tc.Tech.TelegramUserID)
			return
		}
		p.handleAddTaskTitleText(ctx, tc)
	case stepTaskEditDesc:
		if !ui.Features.TasksEditDescription {
			tc.Dialogs.Clear(tc.Tech.TelegramUserID)
			return
		}
		p.handleEditDescriptionText(ctx, tc)
	case stepTaskDoneDesc:
		if !ui.Features.TasksMarkDone {
			tc.Dialogs.Clear(tc.Tech.TelegramUserID)
			return
		}
		p.handleMarkDoneDescriptionText(ctx, tc)
	default:
		tc.Dialogs.Clear(tc.Tech.TelegramUserID)
	}
}

func (p *TasksProvider) handleAddTaskTitleText(ctx context.Context, tc *TextContext) {
	// Best-effort delete of the user's title message to keep the DM chat clean.
	_, _ = tc.Bot.DeleteMessage(ctx, &tgbot.DeleteMessageParams{
		ChatID:    tc.Message.Chat.ID,
		MessageID: tc.Message.ID,
	})

	title := strings.TrimSpace(tc.Message.Text)
	if title == "" || utf8.RuneCountInString(title) > maxTaskTitleRunes {
		EditOrSendMessage(
			ctx,
			tc.Bot,
			tc.Dialog.ChatID,
			tc.Dialog.EditMessageID,
			formatAddTaskPrompt(
				tc.Dialog.TicketID,
				p.sdp.Statuses().TaskInitialStatus(),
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

	if p.uiConfig().Flows.TaskAfterCreate == config.AfterCreateTaskList {
		p.renderTaskListFor(
			ctx,
			tc.Bot,
			tc.Dialog.ChatID,
			tc.Dialog.EditMessageID,
			tc.Token,
			tc.Dialog.TicketID,
			tc.Dialog.Filter,
			tc.Dialog.Page,
			1,
			tc.HandleSDPErr,
		)
		return
	}

	text := "✅ <i>Task created!</i>\n\n" + p.formatter().TaskDetail(tc.Dialog.TicketID, created)
	kb := p.taskDetailKeyboard(tc.Dialog.TicketID, created.ID, created, tc.Dialog.Filter, tc.Dialog.Page, taskPage)

	EditOrSendMessage(ctx, tc.Bot, tc.Dialog.ChatID, tc.Dialog.EditMessageID, text, kb)
}

func (p *TasksProvider) handleEditDescriptionText(ctx context.Context, tc *TextContext) {
	// Best-effort delete of the user's description message to keep the DM chat clean.
	_, _ = tc.Bot.DeleteMessage(ctx, &tgbot.DeleteMessageParams{
		ChatID:    tc.Message.Chat.ID,
		MessageID: tc.Message.ID,
	})

	taskPage := tc.Dialog.TaskPage
	if taskPage < 1 {
		taskPage = 1
	}

	desc := strings.TrimSpace(tc.Message.Text)
	if desc == "" || utf8.RuneCountInString(desc) > maxTaskDescRunes {
		EditOrSendMessage(
			ctx,
			tc.Bot,
			tc.Dialog.ChatID,
			tc.Dialog.EditMessageID,
			formatEditDescriptionPrompt(
				tc.Dialog.TaskID,
				fmt.Sprintf("⚠️ Description must be between 1 and %d characters. Please try again.", maxTaskDescRunes),
			),
			p.cancelEditDescKeyboard(tc.Dialog.TicketID, tc.Dialog.TaskID, tc.Dialog.Filter, tc.Dialog.Page, taskPage),
		)
		return
	}

	updated, err := p.sdp.UpdateTaskDescription(
		ctx,
		tc.Token,
		tc.Dialog.TicketID,
		tc.Dialog.TaskID,
		desc,
	)
	if err != nil {
		tc.Dialogs.Clear(tc.Tech.TelegramUserID)
		tc.HandleSDPErr(ctx, err)
		return
	}

	tc.Dialogs.Clear(tc.Tech.TelegramUserID)

	text := "✅ <i>Description updated!</i>\n\n" + p.formatter().TaskDetail(tc.Dialog.TicketID, updated)
	kb := p.taskDetailKeyboard(tc.Dialog.TicketID, tc.Dialog.TaskID, updated, tc.Dialog.Filter, tc.Dialog.Page, taskPage)

	EditOrSendMessage(ctx, tc.Bot, tc.Dialog.ChatID, tc.Dialog.EditMessageID, text, kb)
}

func (p *TasksProvider) handleMarkDoneDescriptionText(ctx context.Context, tc *TextContext) {
	// Best-effort delete of the user's description message to keep the DM chat clean.
	_, _ = tc.Bot.DeleteMessage(ctx, &tgbot.DeleteMessageParams{
		ChatID:    tc.Message.Chat.ID,
		MessageID: tc.Message.ID,
	})

	taskPage := tc.Dialog.TaskPage
	if taskPage < 1 {
		taskPage = 1
	}

	desc := strings.TrimSpace(tc.Message.Text)
	if desc == "" || utf8.RuneCountInString(desc) > maxTaskDescRunes {
		EditOrSendMessage(
			ctx,
			tc.Bot,
			tc.Dialog.ChatID,
			tc.Dialog.EditMessageID,
			formatMarkDoneDescriptionPrompt(
				tc.Dialog.TaskID,
				p.sdp.Statuses().TaskCompletedStatus(),
				fmt.Sprintf("⚠️ Description must be between 1 and %d characters. Please try again.", maxTaskDescRunes),
			),
			p.cancelMarkDoneKeyboard(tc.Dialog.TicketID, tc.Dialog.TaskID, tc.Dialog.Filter, tc.Dialog.Page, taskPage),
		)
		return
	}

	updated, err := p.sdp.CompleteTaskWithDescription(
		ctx,
		tc.Token,
		tc.Dialog.TicketID,
		tc.Dialog.TaskID,
		desc,
	)
	if err != nil {
		tc.Dialogs.Clear(tc.Tech.TelegramUserID)
		tc.HandleSDPErr(ctx, err)
		return
	}

	tc.Dialogs.Clear(tc.Tech.TelegramUserID)

	text := "✅ <i>Task marked as done!</i>\n\n" + p.formatter().TaskDetail(tc.Dialog.TicketID, updated)
	kb := p.taskDetailKeyboard(tc.Dialog.TicketID, tc.Dialog.TaskID, updated, tc.Dialog.Filter, tc.Dialog.Page, taskPage)

	EditOrSendMessage(ctx, tc.Bot, tc.Dialog.ChatID, tc.Dialog.EditMessageID, text, kb)
}

// HandleCancel aborts the active dialog when /cancel is sent and returns to the appropriate screen.
func (p *TasksProvider) HandleCancel(ctx context.Context, tc *TextContext) {
	if tc.Dialog == nil {
		return
	}
	taskPage := tc.Dialog.TaskPage
	if taskPage < 1 {
		taskPage = 1
	}
	if tc.Dialog.Step == stepTaskDoneDesc && tc.Dialog.TaskID != "" {
		p.renderTaskDetailFor(
			ctx,
			tc.Bot,
			tc.Dialog.ChatID,
			tc.Dialog.EditMessageID,
			tc.Token,
			tc.Dialog.TicketID,
			tc.Dialog.TaskID,
			tc.Dialog.Filter,
			tc.Dialog.Page,
			taskPage,
			tc.HandleSDPErr,
		)
		return
	}
	if tc.Dialog.Step == stepTaskEditDesc && tc.Dialog.TaskID != "" {
		if p.actionUsesEditSubmenu(config.ActionDescription) {
			p.renderEditMenuFor(
				ctx,
				tc.Bot,
				tc.Dialog.ChatID,
				tc.Dialog.EditMessageID,
				tc.Token,
				tc.Dialog.TicketID,
				tc.Dialog.TaskID,
				tc.Dialog.Filter,
				tc.Dialog.Page,
				taskPage,
				tc.HandleSDPErr,
			)
		} else {
			p.renderTaskDetailFor(
				ctx,
				tc.Bot,
				tc.Dialog.ChatID,
				tc.Dialog.EditMessageID,
				tc.Token,
				tc.Dialog.TicketID,
				tc.Dialog.TaskID,
				tc.Dialog.Filter,
				tc.Dialog.Page,
				taskPage,
				tc.HandleSDPErr,
			)
		}
		return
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
	p.renderTaskListWithReturn(ctx, ac, taskPage, 0)
}

func (p *TasksProvider) renderTaskListWithReturn(ctx context.Context, ac *ActionContext, taskPage, returnPage int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	p.renderTaskListForWithReturn(
		ctx,
		ac.Bot,
		ac.ChatID,
		ac.MessageID,
		ac.Token,
		ac.TicketID,
		ac.Filter,
		ac.Page,
		taskPage,
		returnPage,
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
	p.renderTaskListForWithReturn(ctx, b, chatID, editMessageID, token, ticketID, filter, page, taskPage, 0, handleSDPErr)
}

func (p *TasksProvider) renderTaskListForWithReturn(
	ctx context.Context,
	b *tgbot.Bot,
	chatID int64,
	editMessageID int,
	token string,
	ticketID string,
	filter sdp.FilterKind,
	page int,
	taskPage int,
	returnPage int,
	handleSDPErr func(ctx context.Context, err error),
) {
	resp, err := p.sdp.ListTasks(ctx, token, ticketID, taskPage, p.perPage)
	if err != nil {
		handleSDPErr(ctx, err)
		return
	}

	ui := p.uiConfig()
	text := format.FormatTaskListHeader(ticketID, taskPage, len(resp.Tasks))

	var rows [][]models.InlineKeyboardButton

	// Zone 1: Task item buttons (1 per row)
	f := p.formatter()
	for _, task := range resp.Tasks {
		rows = append(rows, []models.InlineKeyboardButton{
			{
				Text: f.TaskButtonLabel(task),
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

	// Zone 2: Paginator row (shown only when multiple pages exist)
	if navRow := BuildPaginatorRowWithReturn(taskPage, returnPage, resp.ListInfo.HasMoreRows, false, func(next int) string {
		return EncodeActionSubCallback(p.ID(), ticketID, filter, page, fmt.Sprintf("p:%d", next))
	}, func(fromPage int) string {
		return EncodeActionSubCallback(p.ID(), ticketID, filter, page, fmt.Sprintf("p:1:%d", fromPage))
	}); len(navRow) > 0 {
		rows = append(rows, navRow)
	}

	// Zone 3: Configurable Task List action grid (default: [["add"]])
	listCatalog := map[string]ButtonResolver{
		config.ActionAdd: func() *models.InlineKeyboardButton {
			if !ui.Features.TasksCreate {
				return nil
			}
			return &models.InlineKeyboardButton{
				Text:         "+ Add Task",
				CallbackData: EncodeActionSubCallback(p.ID(), ticketID, filter, page, "add"),
			}
		},
	}
	rows = append(rows, BuildActionGrid(ui, config.ScreenTaskList, ui.ScreenGrid(config.ScreenTaskList), listCatalog)...)

	// Zone 4: Standardized bottom navigation footer
	rows = append(rows, []models.InlineKeyboardButton{
		{
			Text: ui.Label(config.ScreenTaskList, config.LabelKeyRefresh, "Refresh •"),
			CallbackData: EncodeActionSubCallback(
				p.ID(), ticketID, filter, page, fmt.Sprintf("p:%d", taskPage),
			),
		},
		{
			Text:         ui.Label(config.ScreenTaskList, config.LabelKeyBack, "« Back to Ticket"),
			CallbackData: EncodeDetailCallback(ticketID, filter, page),
		},
	})

	EditOrSendMessage(ctx, b, chatID, editMessageID, text, &models.InlineKeyboardMarkup{InlineKeyboard: rows})
}

func (p *TasksProvider) renderTaskDetail(ctx context.Context, ac *ActionContext, taskID string, taskPage int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	p.renderTaskDetailFor(
		ctx,
		ac.Bot,
		ac.ChatID,
		ac.MessageID,
		ac.Token,
		ac.TicketID,
		taskID,
		ac.Filter,
		ac.Page,
		taskPage,
		ac.HandleSDPErr,
	)
}

func (p *TasksProvider) renderTaskDetailFor(
	ctx context.Context,
	b *tgbot.Bot,
	chatID int64,
	editMessageID int,
	token string,
	ticketID string,
	taskID string,
	filter sdp.FilterKind,
	page int,
	taskPage int,
	handleSDPErr func(ctx context.Context, err error),
) {
	task, err := p.sdp.GetTask(ctx, token, ticketID, taskID)
	if err != nil {
		if sdp.IsAuthError(err) {
			handleSDPErr(ctx, err)
			return
		}
		p.logger.Error("failed to load task detail", "ticket_id", ticketID, "task_id", taskID, "err", err)
		errKB := &models.InlineKeyboardMarkup{
			InlineKeyboard: [][]models.InlineKeyboardButton{
				{
					{
						Text:         p.uiConfig().Label(config.ScreenTaskDetail, config.LabelKeyBack, "« Back to Tasks"),
						CallbackData: EncodeActionSubCallback(p.ID(), ticketID, filter, page, fmt.Sprintf("p:%d", max(taskPage, 1))),
					},
				},
				{
					{
						Text:         "« Back to Ticket",
						CallbackData: EncodeDetailCallback(ticketID, filter, page),
					},
				},
			},
		}
		EditOrSendMessage(ctx, b, chatID, editMessageID, "⚠️ Failed to load this task from SupportCenter Plus. Please try again.", errKB)
		return
	}

	text := p.formatter().TaskDetail(ticketID, task)
	kb := p.taskDetailKeyboard(ticketID, taskID, task, filter, page, taskPage)

	EditOrSendMessage(ctx, b, chatID, editMessageID, text, kb)
}

func (p *TasksProvider) handleMarkDone(ctx context.Context, ac *ActionContext, taskID string, taskPage int) {
	completedStatus := p.sdp.Statuses().TaskCompletedStatus()
	if completedStatus == "" {
		p.answerInvalid(ctx, ac)
		return
	}

	task, err := p.sdp.GetTask(ctx, ac.Token, ac.TicketID, taskID)
	if err != nil {
		_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: ac.Callback.ID,
		})
		ac.HandleSDPErr(ctx, err)
		return
	}

	if !p.uiConfig().Flows.TaskMarkDoneRequireDescription || hasTaskDescription(task) {
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
		updated, err := p.sdp.UpdateTaskStatus(ctx, ac.Token, ac.TicketID, taskID, completedStatus)
		if err != nil {
			_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
				CallbackQueryID: ac.Callback.ID,
			})
			ac.HandleSDPErr(ctx, err)
			return
		}

		_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: ac.Callback.ID,
			Text:            "✅ Marked as done.",
		})

		text := p.formatter().TaskDetail(ac.TicketID, updated)
		kb := p.taskDetailKeyboard(ac.TicketID, taskID, updated, ac.Filter, ac.Page, taskPage)
		EditOrSendMessage(ctx, ac.Bot, ac.ChatID, ac.MessageID, text, kb)
		return
	}

	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	ac.Dialogs.Set(ac.Tech.TelegramUserID, &PendingDialog{
		ActionID:      p.ID(),
		Step:          stepTaskDoneDesc,
		TicketID:      ac.TicketID,
		TaskID:        taskID,
		Filter:        ac.Filter,
		Page:          ac.Page,
		TaskPage:      taskPage,
		ChatID:        ac.ChatID,
		EditMessageID: ac.MessageID,
	})

	EditOrSendMessage(
		ctx,
		ac.Bot,
		ac.ChatID,
		ac.MessageID,
		formatMarkDoneDescriptionPrompt(taskID, completedStatus, ""),
		p.cancelMarkDoneKeyboard(ac.TicketID, taskID, ac.Filter, ac.Page, taskPage),
	)
}

func hasTaskDescription(task *sdpapi.DefaultTask) bool {
	if task == nil || task.Description == nil {
		return false
	}
	return strings.TrimSpace(format.SanitizeHTMLForTelegram(*task.Description)) != ""
}

func (p *TasksProvider) subDialogReturnTarget(actionID, ticketID, taskID string, filter sdp.FilterKind, page, taskPage int) (string, string) {
	ui := p.uiConfig()
	if p.actionUsesEditSubmenu(actionID) {
		return EncodeActionSubCallback(
				p.ID(), ticketID, filter, page, fmt.Sprintf("ed:%s:%d", taskID, taskPage),
			),
			ui.Label(config.ScreenTaskEdit, config.LabelKeyBack, "« Back to Edit")
	}
	return EncodeActionSubCallback(
			p.ID(), ticketID, filter, page, fmt.Sprintf("v:%s:%d", taskID, taskPage),
		),
		ui.Label(config.ScreenTaskDetail, config.LabelKeyBack, "« Back to Task")
}

func (p *TasksProvider) renderOwnerPicker(ctx context.Context, ac *ActionContext, taskID string, taskPage, repPage, returnPage int) {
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
		EditOrSendMessage(
			ctx,
			ac.Bot,
			ac.ChatID,
			ac.MessageID,
			"⚠️ Failed to load support reps list. Please try again.",
			p.taskDetailKeyboard(ac.TicketID, taskID, task, ac.Filter, ac.Page, taskPage),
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

	backCB, backLabel := p.subDialogReturnTarget(config.ActionOwner, ac.TicketID, taskID, ac.Filter, ac.Page, taskPage)

	kb := BuildTechPickerKeyboard(TechPickerConfig{
		Reps:           reps,
		CurrentOwnerID: currentOwnerID,
		Page:           repPage,
		ReturnPage:     returnPage,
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
		JumpFirstCallback: func(fromPage int) string {
			return EncodeActionSubCallback(
				p.ID(), ac.TicketID, ac.Filter, ac.Page,
				fmt.Sprintf("ot:%s:%d:1:%d", taskID, taskPage, fromPage),
			)
		},
		BackCallback: backCB,
		BackLabel:    backLabel,
	})

	EditOrSendMessage(ctx, ac.Bot, ac.ChatID, ac.MessageID, b.String(), kb)
}

func (p *TasksProvider) renderEditMenu(ctx context.Context, ac *ActionContext, taskID string, taskPage int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	p.renderEditMenuFor(
		ctx,
		ac.Bot,
		ac.ChatID,
		ac.MessageID,
		ac.Token,
		ac.TicketID,
		taskID,
		ac.Filter,
		ac.Page,
		taskPage,
		ac.HandleSDPErr,
	)
}

func (p *TasksProvider) renderEditMenuFor(
	ctx context.Context,
	b *tgbot.Bot,
	chatID int64,
	editMessageID int,
	token string,
	ticketID string,
	taskID string,
	filter sdp.FilterKind,
	page int,
	taskPage int,
	handleSDPErr func(ctx context.Context, err error),
) {
	task, err := p.sdp.GetTask(ctx, token, ticketID, taskID)
	if err != nil {
		if sdp.IsAuthError(err) {
			handleSDPErr(ctx, err)
			return
		}
		p.logger.Error("failed to load task detail", "ticket_id", ticketID, "task_id", taskID, "err", err)
		errKB := &models.InlineKeyboardMarkup{
			InlineKeyboard: [][]models.InlineKeyboardButton{
				{
					{
						Text:         p.uiConfig().Label(config.ScreenTaskDetail, config.LabelKeyBack, "« Back to Tasks"),
						CallbackData: EncodeActionSubCallback(p.ID(), ticketID, filter, page, fmt.Sprintf("p:%d", max(taskPage, 1))),
					},
				},
				{
					{
						Text:         "« Back to Ticket",
						CallbackData: EncodeDetailCallback(ticketID, filter, page),
					},
				},
			},
		}
		EditOrSendMessage(ctx, b, chatID, editMessageID, "⚠️ Failed to load this task from SupportCenter Plus. Please try again.", errKB)
		return
	}

	title := "(no title)"
	statusName := "Unknown"
	ownerName := "Unassigned"
	if task != nil {
		if t := strings.TrimSpace(task.Title); t != "" {
			title = t
		}
		if task.Status != nil && strings.TrimSpace(task.Status.Name) != "" {
			statusName = strings.TrimSpace(task.Status.Name)
		}
		if task.Owner != nil && strings.TrimSpace(task.Owner.Name) != "" {
			ownerName = strings.TrimSpace(task.Owner.Name)
		}
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "✏️ <b>Edit Task #%s</b> (Ticket #%s)\n", stdhtml.EscapeString(taskID), stdhtml.EscapeString(ticketID))
	fmt.Fprintf(&sb, "<b>%s</b>\n\n", stdhtml.EscapeString(title))
	if emoji := p.formatter().TaskStatusEmoji(statusName); emoji != "" {
		fmt.Fprintf(&sb, "<b>Status:</b> %s %s\n", emoji, stdhtml.EscapeString(statusName))
	} else {
		fmt.Fprintf(&sb, "<b>Status:</b> %s\n", stdhtml.EscapeString(statusName))
	}
	fmt.Fprintf(&sb, "<b>Owner:</b> %s\n\n", stdhtml.EscapeString(ownerName))
	sb.WriteString("<i>Choose a field to edit:</i>")

	ui := p.uiConfig()
	catalog := p.taskActionCatalog(ticketID, taskID, task, filter, page, taskPage)
	rows := BuildActionGrid(ui, config.ScreenTaskEdit, ui.ScreenGrid(config.ScreenTaskEdit), catalog)

	rows = append(rows, []models.InlineKeyboardButton{
		{
			Text: ui.Label(config.ScreenTaskEdit, config.LabelKeyBack, "« Back to Task"),
			CallbackData: EncodeActionSubCallback(
				p.ID(), ticketID, filter, page, fmt.Sprintf("v:%s:%d", taskID, taskPage),
			),
		},
	})

	EditOrSendMessage(ctx, b, chatID, editMessageID, sb.String(), &models.InlineKeyboardMarkup{InlineKeyboard: rows})
}

func (p *TasksProvider) renderStatusPicker(ctx context.Context, ac *ActionContext, taskID string, taskPage int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	task, err := p.sdp.GetTask(ctx, ac.Token, ac.TicketID, taskID)
	if err != nil {
		ac.HandleSDPErr(ctx, err)
		return
	}

	var currentStatus string
	if task != nil && task.Status != nil {
		currentStatus = strings.TrimSpace(task.Status.Name)
	}

	text := fmt.Sprintf("🔄 <b>Change Status for Task #%s</b>\n<i>Select a new status below:</i>", stdhtml.EscapeString(taskID))
	backCB, backLabel := p.subDialogReturnTarget(config.ActionStatus, ac.TicketID, taskID, ac.Filter, ac.Page, taskPage)

	kb := BuildStatusPickerKeyboard(StatusPickerConfig{
		Options:       p.sdp.Statuses().TaskOptions(),
		CurrentStatus: currentStatus,
		SelectCallback: func(code string) string {
			return EncodeActionSubCallback(
				p.ID(), ac.TicketID, ac.Filter, ac.Page,
				fmt.Sprintf("ss:%s:%d:%s", taskID, taskPage, code),
			)
		},
		BackCallback: backCB,
		BackLabel:    backLabel,
	})

	EditOrSendMessage(ctx, ac.Bot, ac.ChatID, ac.MessageID, text, kb)
}

func (p *TasksProvider) applyStatusChange(ctx context.Context, ac *ActionContext, taskID string, taskPage int, statusCode string) {
	opt, ok := p.sdp.Statuses().ResolveTaskCode(statusCode)
	if !ok {
		p.answerInvalid(ctx, ac)
		return
	}

	updated, err := p.sdp.UpdateTaskStatus(ctx, ac.Token, ac.TicketID, taskID, opt.Name)
	if err != nil {
		_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: ac.Callback.ID,
		})
		ac.HandleSDPErr(ctx, err)
		return
	}

	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "✅ Status updated.",
	})

	text := p.formatter().TaskDetail(ac.TicketID, updated)
	kb := p.taskDetailKeyboard(ac.TicketID, taskID, updated, ac.Filter, ac.Page, taskPage)

	EditOrSendMessage(ctx, ac.Bot, ac.ChatID, ac.MessageID, text, kb)
}

func (p *TasksProvider) startEditDescription(ctx context.Context, ac *ActionContext, taskID string, taskPage int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	ac.Dialogs.Set(ac.Tech.TelegramUserID, &PendingDialog{
		ActionID:      p.ID(),
		Step:          stepTaskEditDesc,
		TicketID:      ac.TicketID,
		TaskID:        taskID,
		Filter:        ac.Filter,
		Page:          ac.Page,
		TaskPage:      taskPage,
		ChatID:        ac.ChatID,
		EditMessageID: ac.MessageID,
	})

	EditOrSendMessage(
		ctx,
		ac.Bot,
		ac.ChatID,
		ac.MessageID,
		formatEditDescriptionPrompt(taskID, ""),
		p.cancelEditDescKeyboard(ac.TicketID, taskID, ac.Filter, ac.Page, taskPage),
	)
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

	text := p.formatter().TaskDetail(ac.TicketID, updated)
	kb := p.taskDetailKeyboard(ac.TicketID, taskID, updated, ac.Filter, ac.Page, taskPage)

	EditOrSendMessage(ctx, ac.Bot, ac.ChatID, ac.MessageID, text, kb)
}

func (p *TasksProvider) renderDeleteConfirm(ctx context.Context, ac *ActionContext, taskID string, taskPage int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	ui := p.uiConfig()
	backCB, _ := p.subDialogReturnTarget(config.ActionDelete, ac.TicketID, taskID, ac.Filter, ac.Page, taskPage)

	text := fmt.Sprintf("⚠️ <b>Delete Task #%s?</b>\n\n<i>This action cannot be undone.</i>", stdhtml.EscapeString(taskID))
	kb := &models.InlineKeyboardMarkup{
		InlineKeyboard: [][]models.InlineKeyboardButton{
			{
				{
					Text: "Yes, Delete",
					CallbackData: EncodeActionSubCallback(
						p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("dlc:%s:%d", taskID, taskPage),
					),
				},
				{
					Text:         ui.Label("", config.LabelKeyCancel, "« Cancel"),
					CallbackData: backCB,
				},
			},
		},
	}

	EditOrSendMessage(ctx, ac.Bot, ac.ChatID, ac.MessageID, text, kb)
}

func (p *TasksProvider) applyDeleteTask(ctx context.Context, ac *ActionContext, taskID string, taskPage int) {
	if err := p.sdp.DeleteTask(ctx, ac.Token, ac.TicketID, taskID); err != nil {
		_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: ac.Callback.ID,
		})
		ac.HandleSDPErr(ctx, err)
		return
	}

	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "🗑 Task deleted.",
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
		1,
		ac.HandleSDPErr,
	)
}

func (p *TasksProvider) taskActionCatalog(
	ticketID, taskID string,
	task *sdpapi.DefaultTask,
	filter sdp.FilterKind,
	page, taskPage int,
) map[string]ButtonResolver {
	ui := p.uiConfig()
	statuses := p.sdp.Statuses()
	hasCompleted := statuses.TaskCompletedStatus() != ""
	showMarkDone := ui.Features.TasksMarkDone &&
		hasCompleted &&
		(task == nil || (!task.IsCancelled && (task.Status == nil || !statuses.IsTaskTerminal(task.Status.Name))))

	return map[string]ButtonResolver{
		config.ActionMarkDone: func() *models.InlineKeyboardButton {
			if !showMarkDone {
				return nil
			}
			return &models.InlineKeyboardButton{
				Text: "Mark as Done",
				CallbackData: EncodeActionSubCallback(
					p.ID(), ticketID, filter, page, fmt.Sprintf("dn:%s:%d", taskID, taskPage),
				),
			}
		},
		config.ActionFiles: func() *models.InlineKeyboardButton {
			if !ui.Features.FilesEnabled {
				return nil
			}
			items := CollectTaskMediaItems(task, p.sdp.BaseURL())
			if len(items) == 0 {
				return nil
			}
			return &models.InlineKeyboardButton{
				Text: fmt.Sprintf("Files (%d)", len(items)),
				CallbackData: EncodeActionSubCallback(
					p.ID(), ticketID, filter, page, fmt.Sprintf("at:%s:%d", taskID, taskPage),
				),
			}
		},
		config.ActionEdit: func() *models.InlineKeyboardButton {
			if !p.hasAnyEditFeature() {
				return nil
			}
			return &models.InlineKeyboardButton{
				Text: "Edit",
				CallbackData: EncodeActionSubCallback(
					p.ID(), ticketID, filter, page, fmt.Sprintf("ed:%s:%d", taskID, taskPage),
				),
			}
		},
		config.ActionOwner: func() *models.InlineKeyboardButton {
			if !ui.Features.TasksEditOwner {
				return nil
			}
			return &models.InlineKeyboardButton{
				Text: "Technician",
				CallbackData: EncodeActionSubCallback(
					p.ID(), ticketID, filter, page, fmt.Sprintf("ot:%s:%d:1", taskID, taskPage),
				),
			}
		},
		config.ActionStatus: func() *models.InlineKeyboardButton {
			if !ui.Features.TasksEditStatus {
				return nil
			}
			return &models.InlineKeyboardButton{
				Text: "Status",
				CallbackData: EncodeActionSubCallback(
					p.ID(), ticketID, filter, page, fmt.Sprintf("st:%s:%d", taskID, taskPage),
				),
			}
		},
		config.ActionDescription: func() *models.InlineKeyboardButton {
			if !ui.Features.TasksEditDescription {
				return nil
			}
			return &models.InlineKeyboardButton{
				Text: "Description",
				CallbackData: EncodeActionSubCallback(
					p.ID(), ticketID, filter, page, fmt.Sprintf("ds:%s:%d", taskID, taskPage),
				),
			}
		},
		config.ActionDelete: func() *models.InlineKeyboardButton {
			if !ui.Features.TasksDelete {
				return nil
			}
			return &models.InlineKeyboardButton{
				Text: "Delete",
				CallbackData: EncodeActionSubCallback(
					p.ID(), ticketID, filter, page, fmt.Sprintf("dl:%s:%d", taskID, taskPage),
				),
			}
		},
	}
}

func (p *TasksProvider) taskDetailKeyboard(ticketID, taskID string, task *sdpapi.DefaultTask, filter sdp.FilterKind, page, taskPage int) *models.InlineKeyboardMarkup {
	ui := p.uiConfig()
	catalog := p.taskActionCatalog(ticketID, taskID, task, filter, page, taskPage)

	rows := BuildActionGrid(ui, config.ScreenTaskDetail, ui.ScreenGrid(config.ScreenTaskDetail), catalog)

	rows = append(rows,
		[]models.InlineKeyboardButton{
			{
				Text: ui.Label(config.ScreenTaskDetail, config.LabelKeyRefresh, "Refresh •"),
				CallbackData: EncodeActionSubCallback(
					p.ID(), ticketID, filter, page, fmt.Sprintf("v:%s:%d", taskID, taskPage),
				),
			},
			{
				Text: ui.Label(config.ScreenTaskDetail, config.LabelKeyBack, "« Back to Tasks"),
				CallbackData: EncodeActionSubCallback(
					p.ID(), ticketID, filter, page, fmt.Sprintf("p:%d", taskPage),
				),
			},
		},
		[]models.InlineKeyboardButton{
			{
				Text:         "« Back to Ticket",
				CallbackData: EncodeDetailCallback(ticketID, filter, page),
			},
		},
	)
	return &models.InlineKeyboardMarkup{InlineKeyboard: rows}
}

func (p *TasksProvider) cancelEditDescKeyboard(ticketID, taskID string, filter sdp.FilterKind, page, taskPage int) *models.InlineKeyboardMarkup {
	return &models.InlineKeyboardMarkup{
		InlineKeyboard: [][]models.InlineKeyboardButton{
			{
				{
					Text: p.uiConfig().Label("", config.LabelKeyCancel, "Cancel"),
					CallbackData: EncodeActionSubCallback(
						p.ID(), ticketID, filter, page, fmt.Sprintf("dsc:%s:%d", taskID, taskPage),
					),
				},
			},
		},
	}
}

func (p *TasksProvider) cancelMarkDoneKeyboard(ticketID, taskID string, filter sdp.FilterKind, page, taskPage int) *models.InlineKeyboardMarkup {
	return &models.InlineKeyboardMarkup{
		InlineKeyboard: [][]models.InlineKeyboardButton{
			{
				{
					Text: p.uiConfig().Label("", config.LabelKeyCancel, "Cancel"),
					CallbackData: EncodeActionSubCallback(
						p.ID(), ticketID, filter, page, fmt.Sprintf("dnc:%s:%d", taskID, taskPage),
					),
				},
			},
		},
	}
}

func (p *TasksProvider) cancelKeyboard(ticketID string, filter sdp.FilterKind, page int) *models.InlineKeyboardMarkup {
	return &models.InlineKeyboardMarkup{
		InlineKeyboard: [][]models.InlineKeyboardButton{
			{
				{
					Text:         p.uiConfig().Label("", config.LabelKeyCancel, "Cancel"),
					CallbackData: EncodeActionSubCallback(p.ID(), ticketID, filter, page, "cancel"),
				},
			},
		},
	}
}

func (p *TasksProvider) answerInvalid(ctx context.Context, ac *ActionContext) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "Invalid task action.",
	})
}

func (p *TasksProvider) answerDisabled(ctx context.Context, ac *ActionContext) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "This action is disabled.",
		ShowAlert:       true,
	})
}

func formatAddTaskPrompt(ticketID, initialStatus, validationErr string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "➕ <b>New Task for Ticket #%s</b>\n\n", stdhtml.EscapeString(ticketID))
	if validationErr != "" {
		fmt.Fprintf(&b, "%s\n\n", stdhtml.EscapeString(validationErr))
	}
	b.WriteString("Send the task title as a message below.\n")
	if strings.TrimSpace(initialStatus) != "" {
		fmt.Fprintf(&b, "<i>The task will be assigned to you with status \"%s\".</i>\n", stdhtml.EscapeString(initialStatus))
	} else {
		b.WriteString("<i>The task will be assigned to you.</i>\n")
	}
	b.WriteString("<i>Click Cancel or send /cancel to abort.</i>")
	return b.String()
}

func formatEditDescriptionPrompt(taskID, validationErr string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "📝 <b>Edit Description for Task #%s</b>\n\n", stdhtml.EscapeString(taskID))
	if validationErr != "" {
		fmt.Fprintf(&b, "%s\n\n", stdhtml.EscapeString(validationErr))
	}
	b.WriteString("Send the new task description as a message below.\n")
	b.WriteString("<i>Click Cancel or send /cancel to abort.</i>")
	return b.String()
}

func formatMarkDoneDescriptionPrompt(taskID, completedStatus, validationErr string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "✅ <b>Complete Task #%s</b>\n\n", stdhtml.EscapeString(taskID))
	if validationErr != "" {
		fmt.Fprintf(&b, "%s\n\n", stdhtml.EscapeString(validationErr))
	}
	if strings.TrimSpace(completedStatus) != "" {
		fmt.Fprintf(&b, "This task has no description yet. Please send a description below to mark it as \"%s\".\n", stdhtml.EscapeString(completedStatus))
	} else {
		b.WriteString("This task has no description yet. Please send a description below to mark it as completed.\n")
	}
	b.WriteString("<i>Click Cancel or send /cancel to abort.</i>")
	return b.String()
}

func (p *TasksProvider) renderTaskAttachmentPicker(ctx context.Context, ac *ActionContext, taskID string, taskPage, attPage, returnPage int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	task, err := p.sdp.GetTask(ctx, ac.Token, ac.TicketID, taskID)
	if err != nil {
		ac.HandleSDPErr(ctx, err)
		return
	}

	ui := p.uiConfig()
	items := CollectTaskMediaItems(task, p.sdp.BaseURL())
	title := fmt.Sprintf("📎 <b>Files for Task #%s</b> (Ticket #%s)", stdhtml.EscapeString(taskID), stdhtml.EscapeString(ac.TicketID))

	text, kb, _ := BuildAttachmentPicker(ui, AttachmentPickerConfig{
		TitleHTML:  title,
		Items:      items,
		Page:       attPage,
		ReturnPage: returnPage,
		PerPage:    p.perPage,
		SelectItemCB: func(item MediaItem) string {
			return p.encodeSelectTaskMediaCallback(ac.TicketID, ac.Filter, ac.Page, taskID, taskPage, item)
		},
		PageCB: func(next int) string {
			return EncodeActionSubCallback(p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("at:%s:%d:%d", taskID, taskPage, next))
		},
		JumpFirstCB: func(fromPage int) string {
			return EncodeActionSubCallback(p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("at:%s:%d:1:%d", taskID, taskPage, fromPage))
		},
		DownloadAllCB: func(effPage int) string {
			return EncodeActionSubCallback(p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("fall:%s:%d:%d", taskID, taskPage, effPage))
		},
		RefreshCB: func(effPage int) string {
			return EncodeActionSubCallback(p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("at:%s:%d:%d", taskID, taskPage, effPage))
		},
		BackCB:            EncodeActionSubCallback(p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("v:%s:%d", taskID, taskPage)),
		BackLabel:         ui.Label(config.ScreenTaskDetail, config.LabelKeyBack, "« Back to Task"),
		SecondaryBackCB:   EncodeDetailCallback(ac.TicketID, ac.Filter, ac.Page),
		SecondaryBackText: "« Back to Ticket",
	})

	EditOrSendMessage(ctx, ac.Bot, ac.ChatID, ac.MessageID, text, kb)
}

func (p *TasksProvider) encodeSelectTaskMediaCallback(ticketID string, filter sdp.FilterKind, page int, taskID string, taskPage int, item MediaItem) string {
	if item.Kind == MediaKindInlineImage {
		return EncodeActionSubCallback(p.ID(), ticketID, filter, page, fmt.Sprintf("fi:%s:%d:%d", taskID, taskPage, item.ImageIndex))
	}
	attID := strings.TrimSpace(item.Attachment.ID)
	if attID != "" && !strings.Contains(attID, ":") {
		raw := fmt.Sprintf("%s%s:%s:%s:%d:fa:%s:%d:%s", PrefixDetailAction, p.ID(), ticketID, sdp.ParseFilterKind(string(filter)), max(page, 1), taskID, taskPage, attID)
		if len(raw) <= maxCallbackDataBytes {
			return raw
		}
	}
	return EncodeActionSubCallback(p.ID(), ticketID, filter, page, fmt.Sprintf("fx:%s:%d:%d", taskID, taskPage, item.AttachmentIdx))
}

func (p *TasksProvider) downloadTaskAttachmentByID(ctx context.Context, ac *ActionContext, taskID string, taskPage int, attID string) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "⏬ Downloading...",
	})

	task, err := p.sdp.GetTask(ctx, ac.Token, ac.TicketID, taskID)
	if err != nil {
		ac.HandleSDPErr(ctx, err)
		return
	}
	att, ok := findAttachmentByID(task.Attachments, attID)
	if !ok {
		p.sendMissingTaskMediaNotice(ctx, ac, taskID, "Attachment #"+attID)
		return
	}
	p.deliverTaskAttachment(ctx, ac, taskID, att)
}

func (p *TasksProvider) downloadTaskAttachmentByIndex(ctx context.Context, ac *ActionContext, taskID string, taskPage int, idx int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "⏬ Downloading...",
	})

	task, err := p.sdp.GetTask(ctx, ac.Token, ac.TicketID, taskID)
	if err != nil {
		ac.HandleSDPErr(ctx, err)
		return
	}
	if idx < 0 || idx >= len(task.Attachments) {
		p.sendMissingTaskMediaNotice(ctx, ac, taskID, fmt.Sprintf("Attachment #%d", idx+1))
		return
	}
	p.deliverTaskAttachment(ctx, ac, taskID, task.Attachments[idx])
}

func (p *TasksProvider) downloadTaskInlineImage(ctx context.Context, ac *ActionContext, taskID string, taskPage int, imgIdx int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "⏬ Downloading...",
	})

	task, err := p.sdp.GetTask(ctx, ac.Token, ac.TicketID, taskID)
	if err != nil {
		ac.HandleSDPErr(ctx, err)
		return
	}
	imgs := format.ExtractInlineImages(TaskDescriptionHTML(task), p.sdp.BaseURL())
	img, ok := findInlineImageByIndex(imgs, imgIdx)
	if !ok {
		p.sendMissingTaskMediaNotice(ctx, ac, taskID, fmt.Sprintf("Inline Image #%d", imgIdx))
		return
	}
	p.deliverTaskInlineImage(ctx, ac, taskID, img)
}

func (p *TasksProvider) downloadTaskBatch(ctx context.Context, ac *ActionContext, taskID string, taskPage int, attPage int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "⏬ Downloading files...",
	})

	task, err := p.sdp.GetTask(ctx, ac.Token, ac.TicketID, taskID)
	if err != nil {
		ac.HandleSDPErr(ctx, err)
		return
	}
	items := CollectTaskMediaItems(task, p.sdp.BaseURL())
	batch := BatchItemsForDownloadAll(items, attPage, p.perPage)
	p.deliverTaskItems(ctx, ac, taskID, batch)
}

func (p *TasksProvider) deliverTaskAttachment(ctx context.Context, ac *ActionContext, taskID string, att sdpapi.Attachment) {
	p.deliverTaskItems(ctx, ac, taskID, []MediaItem{{Kind: MediaKindAttachment, Attachment: att}})
}

func (p *TasksProvider) deliverTaskInlineImage(ctx context.Context, ac *ActionContext, taskID string, img format.InlineImage) {
	p.deliverTaskItems(ctx, ac, taskID, []MediaItem{{Kind: MediaKindInlineImage, ImageIndex: img.Index, InlineImage: img}})
}

func (p *TasksProvider) deliverTaskItems(ctx context.Context, ac *ActionContext, taskID string, items []MediaItem) {
	DeliverMediaItems(
		ctx,
		ac,
		p.uiConfig(),
		items,
		fmt.Sprintf("Task #%s (Ticket #%s)", taskID, ac.TicketID),
		p.sdp.TicketWebURL(ac.TicketID),
		func(dlCtx context.Context, item MediaItem) (*sdp.DownloadedFile, error) {
			if item.Kind == MediaKindInlineImage {
				return p.sdp.DownloadInlineImage(dlCtx, ac.Token, item.InlineImage.Src, item.ImageIndex)
			}
			return p.sdp.DownloadTaskAttachment(dlCtx, ac.Token, ac.TicketID, taskID, item.Attachment)
		},
		p.logger,
	)
}

func (p *TasksProvider) sendMissingTaskMediaNotice(ctx context.Context, ac *ActionContext, taskID, label string) {
	_, _ = ac.Bot.SendMessage(ctx, &tgbot.SendMessageParams{
		ChatID:      ac.ChatID,
		ParseMode:   models.ParseModeHTML,
		Text:        fmt.Sprintf("⚠️ <b>%s</b> is no longer available on Task #%s.", stdhtml.EscapeString(label), stdhtml.EscapeString(taskID)),
		ReplyMarkup: MediaCloseKeyboard(p.uiConfig()),
	})
}
