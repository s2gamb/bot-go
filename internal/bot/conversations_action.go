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
	sdpapi "github.com/s2gamb/bot-go/pkg/sdp"
)

const (
	notesActionID    = ActionRouteNotes
	stepNoteAddText  = "note_add"
	stepReplyText    = "reply_text"
	stepReplyConfirm = "reply_confirm"
	maxNoteTextRunes = 4000
)

var (
	_ Module               = (*ConversationsProvider)(nil)
	_ DetailActionProvider = (*ConversationsProvider)(nil)
	_ TextInputProvider    = (*ConversationsProvider)(nil)
	_ UIConfigurable       = (*ConversationsProvider)(nil)
	_ ModuleGate           = (*ConversationsProvider)(nil)
	_ UserCacheClearer     = (*ConversationsProvider)(nil)
)

func init() {
	config.RegisterModuleConfigSpec(config.ModuleConfigSpec{
		Name: config.ModuleConversation,
		Capabilities: []string{
			"add_note",
			"reply",
		},
		Screens: []config.ScreenSpec{
			{
				Screen:         config.ScreenConversationList,
				AllowedActions: []string{config.ActionAddNote, config.ActionReply},
				DefaultGrid:    [][]string{{config.ActionAddNote}, {config.ActionReply}},
				ParentActions:  map[string][]string{config.ScreenTicketDetail: {config.ActionConversation}},
			},
			{
				Screen:         config.ScreenConversationDetail,
				AllowedActions: []string{config.ActionFiles, config.ActionReply},
				DefaultGrid:    [][]string{{config.ActionFiles}, {config.ActionReply}},
			},
		},
	})
}

// ConversationsModule constructs a ConversationsProvider from shared ModuleDeps.
func ConversationsModule(deps ModuleDeps) Module {
	return NewConversationsProvider(deps.SDP, deps.PerPage, deps.Logger)
}

// ConversationsProvider implements DetailActionProvider and TextInputProvider for viewing
// a ticket's unified chronological Notes & Conversations timeline, inspecting entries and
// their attachments/inline images, adding notes, and replying to the requester.
type ConversationsProvider struct {
	sdp     *sdp.Service
	perPage int
	logger  *slog.Logger
	ui      *config.UIConfig
	cache   *TimelineCache
}

// NewConversationsProvider creates a new ConversationsProvider.
func NewConversationsProvider(sdpSvc *sdp.Service, perPage int, logger *slog.Logger) *ConversationsProvider {
	if perPage < 1 {
		perPage = 8
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &ConversationsProvider{
		sdp:     sdpSvc,
		perPage: perPage,
		logger:  logger,
		ui:      config.DefaultUIConfig(),
		cache:   NewTimelineCache(),
	}
}

// SetUIConfig attaches declarative feature, flow, and layout configuration to ConversationsProvider.
func (p *ConversationsProvider) SetUIConfig(ui *config.UIConfig) {
	if ui == nil {
		p.ui = config.DefaultUIConfig()
		return
	}
	p.ui = ui
}

func (p *ConversationsProvider) uiConfig() *config.UIConfig {
	if p == nil || p.ui == nil {
		return config.DefaultUIConfig()
	}
	return p.ui
}

// ID returns the compact callback route ID ("nts").
func (p *ConversationsProvider) ID() string {
	return notesActionID
}

// Enabled reports whether the Conversations & Notes module is enabled in ui.
func (p *ConversationsProvider) Enabled(ui *config.UIConfig) bool {
	if ui == nil {
		return true
	}
	return ui.Features.ConversationEnabled
}

// ClearUserCache clears all cached timelines for userID (called on /logout, /auth, and auth errors).
func (p *ConversationsProvider) ClearUserCache(userID int64) {
	if p != nil && p.cache != nil {
		p.cache.ClearUser(userID)
	}
}

// TicketButtons exposes the "notes" button on Ticket Detail without extra API calls.
func (p *ConversationsProvider) TicketButtons(bc TicketButtonContext) map[string]models.InlineKeyboardButton {
	if bc.Req == nil || bc.Req.ID == "" || !p.uiConfig().Features.ConversationEnabled {
		return nil
	}
	label := "Conversations"
	if bc.Req.HasNotes {
		label = "Conversations •"
	}
	return map[string]models.InlineKeyboardButton{
		config.ActionConversation: {
			Text:         label,
			CallbackData: EncodeActionCallback(p.ID(), bc.Req.ID, bc.Filter, bc.Page),
		},
	}
}

// Handle dispatches timeline pagination, entry viewing, entry file downloads, add note, and reply flows.
func (p *ConversationsProvider) Handle(ctx context.Context, ac *ActionContext) {
	ui := p.uiConfig()
	if !ui.Features.ConversationEnabled {
		p.answerDisabled(ctx, ac)
		return
	}

	switch {
	case ac.Sub == "":
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
		p.renderTimeline(ctx, ac, 1, 0, false)

	case strings.HasPrefix(ac.Sub, "p:"):
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "p:"), ":")
		if len(parts) != 1 && len(parts) != 2 {
			p.answerInvalid(ctx, ac)
			return
		}
		tlPage, err := strconv.Atoi(parts[0])
		if err != nil || tlPage < 1 {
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
		p.renderTimeline(ctx, ac, tlPage, returnPage, false)

	case strings.HasPrefix(ac.Sub, "r:"):
		tlPage, err := strconv.Atoi(strings.TrimPrefix(ac.Sub, "r:"))
		if err != nil || tlPage < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
		p.renderTimeline(ctx, ac, tlPage, 0, true)

	case strings.HasPrefix(ac.Sub, "v:"):
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "v:"), ":")
		if len(parts) != 2 {
			p.answerInvalid(ctx, ac)
			return
		}
		kind, entryID, ok := parseEntryRef(parts[0])
		tlPage, err := strconv.Atoi(parts[1])
		if !ok || err != nil || tlPage < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
		p.renderEntryDetail(ctx, ac, kind, entryID, tlPage)

	case strings.HasPrefix(ac.Sub, "f:"):
		if !ui.Features.FilesEnabled {
			p.answerDisabled(ctx, ac)
			return
		}
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "f:"), ":")
		if len(parts) < 2 || len(parts) > 4 {
			p.answerInvalid(ctx, ac)
			return
		}
		kind, entryID, ok := parseEntryRef(parts[0])
		tlPage, err := strconv.Atoi(parts[1])
		if !ok || err != nil || tlPage < 1 {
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
		p.renderEntryAttachmentPicker(ctx, ac, kind, entryID, tlPage, attPage, returnPage)

	case strings.HasPrefix(ac.Sub, "fx:"):
		if !ui.Features.FilesEnabled {
			p.answerDisabled(ctx, ac)
			return
		}
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "fx:"), ":")
		if len(parts) != 2 {
			p.answerInvalid(ctx, ac)
			return
		}
		kind, entryID, ok := parseEntryRef(parts[0])
		idx, err := strconv.Atoi(parts[1])
		if !ok || err != nil || idx < 0 {
			p.answerInvalid(ctx, ac)
			return
		}
		p.downloadEntryAttachmentByIndex(ctx, ac, kind, entryID, idx)

	case strings.HasPrefix(ac.Sub, "fi:"):
		if !ui.Features.FilesEnabled {
			p.answerDisabled(ctx, ac)
			return
		}
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "fi:"), ":")
		if len(parts) != 2 {
			p.answerInvalid(ctx, ac)
			return
		}
		kind, entryID, ok := parseEntryRef(parts[0])
		imgIdx, err := strconv.Atoi(parts[1])
		if !ok || err != nil || imgIdx < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		p.downloadEntryInlineImage(ctx, ac, kind, entryID, imgIdx)

	case strings.HasPrefix(ac.Sub, "fall:"):
		if !ui.Features.FilesEnabled {
			p.answerDisabled(ctx, ac)
			return
		}
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "fall:"), ":")
		if len(parts) != 2 {
			p.answerInvalid(ctx, ac)
			return
		}
		kind, entryID, ok := parseEntryRef(parts[0])
		attPage, err := strconv.Atoi(parts[1])
		if !ok || err != nil || attPage < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		p.downloadEntryBatch(ctx, ac, kind, entryID, attPage)

	case ac.Sub == "add" || strings.HasPrefix(ac.Sub, "add:"):
		if !ui.Features.ConversationAddNote {
			p.answerDisabled(ctx, ac)
			return
		}
		tlPage := 1
		if strings.HasPrefix(ac.Sub, "add:") {
			parsed, err := strconv.Atoi(strings.TrimPrefix(ac.Sub, "add:"))
			if err != nil || parsed < 1 {
				p.answerInvalid(ctx, ac)
				return
			}
			tlPage = parsed
		}
		p.startAddNote(ctx, ac, tlPage)

	case ac.Sub == "vis":
		if !ui.Features.ConversationAddNote {
			p.answerDisabled(ctx, ac)
			return
		}
		p.toggleNoteVisibility(ctx, ac)

	case ac.Sub == "rp":
		if !ui.Features.ConversationReply {
			p.answerDisabled(ctx, ac)
			return
		}
		p.startReply(ctx, ac, 0, "", 1)

	case strings.HasPrefix(ac.Sub, "rp:"):
		if !ui.Features.ConversationReply {
			p.answerDisabled(ctx, ac)
			return
		}
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "rp:"), ":")
		if len(parts) == 1 {
			tlPage, err := strconv.Atoi(parts[0])
			if err != nil || tlPage < 1 {
				p.answerInvalid(ctx, ac)
				return
			}
			p.startReply(ctx, ac, 0, "", tlPage)
			return
		}
		if len(parts) != 2 {
			p.answerInvalid(ctx, ac)
			return
		}
		kind, entryID, ok := parseEntryRef(parts[0])
		tlPage, err := strconv.Atoi(parts[1])
		if !ok || err != nil || tlPage < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		p.startReply(ctx, ac, kind, entryID, tlPage)

	case ac.Sub == "snd":
		if !ui.Features.ConversationReply {
			p.answerDisabled(ctx, ac)
			return
		}
		p.confirmSendReply(ctx, ac)

	case ac.Sub == "edt":
		if !ui.Features.ConversationReply {
			p.answerDisabled(ctx, ac)
			return
		}
		p.editReplyDraft(ctx, ac)

	case ac.Sub == "cnl":
		p.cancelDialogCallback(ctx, ac)

	default:
		p.answerInvalid(ctx, ac)
	}
}

func (p *ConversationsProvider) renderTimeline(ctx context.Context, ac *ActionContext, tlPage, returnPage int, forceRefresh bool) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	p.renderTimelineFor(
		ctx,
		ac.Bot,
		ac.ChatID,
		ac.MessageID,
		ac.Tech.TelegramUserID,
		ac.Token,
		ac.TicketID,
		ac.Filter,
		ac.Page,
		tlPage,
		returnPage,
		forceRefresh,
		"",
		ac.HandleSDPErr,
	)
}

func (p *ConversationsProvider) renderTimelineFor(
	ctx context.Context,
	b *tgbot.Bot,
	chatID int64,
	editMessageID int,
	userID int64,
	token string,
	ticketID string,
	filter sdp.FilterKind,
	page int,
	tlPage int,
	returnPage int,
	forceRefresh bool,
	bannerHTML string,
	handleSDPErr func(ctx context.Context, err error),
) {
	ui := p.uiConfig()
	cacheTTL := ui.Features.ConversationCacheTTL
	if forceRefresh {
		p.cache.ClearTicket(userID, ticketID)
	}

	var (
		res *sdp.TimelineListResult
		ok  bool
	)
	if cacheTTL > 0 {
		res, ok = p.cache.Get(userID, ticketID)
	}
	if !ok {
		var err error
		res, err = p.sdp.ListTimeline(ctx, token, ticketID)
		if err != nil {
			handleSDPErr(ctx, err)
			return
		}
		if cacheTTL > 0 {
			p.cache.Put(userID, ticketID, res, cacheTTL)
		}
	}

	total := len(res.Entries)
	totalPages := 1
	if total > 0 {
		totalPages = (total + p.perPage - 1) / p.perPage
	}
	if tlPage < 1 {
		tlPage = 1
	}
	if tlPage > totalPages {
		tlPage = totalPages
	}

	var pageEntries []sdp.TimelineEntry
	if total > 0 {
		start := (tlPage - 1) * p.perPage
		end := min(start+p.perPage, total)
		pageEntries = res.Entries[start:end]
	}

	text := format.FormatTimelineHeader(ticketID, tlPage, len(pageEntries), total, res.Capped)
	if bannerHTML != "" {
		text = bannerHTML + "\n\n" + text
	}

	var rows [][]models.InlineKeyboardButton

	// Zone 1: Timeline entry rows (1 per row)
	for _, entry := range pageEntries {
		rows = append(rows, []models.InlineKeyboardButton{
			{
				Text: format.TimelineButtonLabel(entry),
				CallbackData: EncodeActionSubCallback(
					p.ID(), ticketID, filter, page,
					fmt.Sprintf("v:%s:%d", formatEntryRef(entry.Kind, entry.ID), tlPage),
				),
			},
		})
	}

	// Zone 2: Paginator row
	hasMore := tlPage < totalPages
	if navRow := BuildPaginatorRowWithReturn(tlPage, returnPage, hasMore, false, func(next int) string {
		return EncodeActionSubCallback(p.ID(), ticketID, filter, page, fmt.Sprintf("p:%d", next))
	}, func(fromPage int) string {
		return EncodeActionSubCallback(p.ID(), ticketID, filter, page, fmt.Sprintf("p:1:%d", fromPage))
	}); len(navRow) > 0 {
		rows = append(rows, navRow)
	}

	// Zone 3: Configurable Conversation List action grid (default: [["add_note"], ["reply"]])
	catalog := map[string]ButtonResolver{
		config.ActionAddNote: func() *models.InlineKeyboardButton {
			if !ui.Features.ConversationAddNote {
				return nil
			}
			return &models.InlineKeyboardButton{
				Text:         "+ Add Note",
				CallbackData: EncodeActionSubCallback(p.ID(), ticketID, filter, page, fmt.Sprintf("add:%d", tlPage)),
			}
		},
		config.ActionReply: func() *models.InlineKeyboardButton {
			if !ui.Features.ConversationReply {
				return nil
			}
			return &models.InlineKeyboardButton{
				Text:         "Reply",
				CallbackData: EncodeActionSubCallback(p.ID(), ticketID, filter, page, fmt.Sprintf("rp:%d", tlPage)),
			}
		},
	}
	rows = append(rows, BuildActionGrid(ui, config.ScreenConversationList, ui.ScreenGrid(config.ScreenConversationList), catalog)...)

	// Zone 4: Standardized bottom navigation footer
	rows = append(rows, []models.InlineKeyboardButton{
		{
			Text:         ui.Label(config.ScreenConversationList, config.LabelKeyRefresh, "Refresh •"),
			CallbackData: EncodeActionSubCallback(p.ID(), ticketID, filter, page, fmt.Sprintf("r:%d", tlPage)),
		},
		{
			Text:         ui.Label(config.ScreenConversationList, config.LabelKeyBack, "« Back to Ticket"),
			CallbackData: EncodeDetailCallback(ticketID, filter, page),
		},
	})

	EditOrSendMessage(ctx, b, chatID, editMessageID, text, &models.InlineKeyboardMarkup{InlineKeyboard: rows})
}

func (p *ConversationsProvider) renderEntryDetail(ctx context.Context, ac *ActionContext, kind sdp.TimelineKind, entryID string, tlPage int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	p.renderEntryDetailFor(
		ctx,
		ac.Bot,
		ac.ChatID,
		ac.MessageID,
		ac.Tech.TelegramUserID,
		ac.Token,
		ac.TicketID,
		ac.Filter,
		ac.Page,
		kind,
		entryID,
		tlPage,
		ac.HandleSDPErr,
	)
}

func (p *ConversationsProvider) renderEntryDetailFor(
	ctx context.Context,
	b *tgbot.Bot,
	chatID int64,
	editMessageID int,
	userID int64,
	token string,
	ticketID string,
	filter sdp.FilterKind,
	page int,
	kind sdp.TimelineKind,
	entryID string,
	tlPage int,
	handleSDPErr func(ctx context.Context, err error),
) {
	knownURL := p.lookupCachedContentURL(userID, ticketID, kind, entryID)
	detail, err := p.sdp.GetTimelineDetail(ctx, token, ticketID, kind, entryID, knownURL)
	if err != nil {
		if sdp.IsAuthError(err) {
			handleSDPErr(ctx, err)
			return
		}
		p.logger.Error("failed to load conversation entry detail", "ticket_id", ticketID, "entry_id", entryID, "err", err)
		errKB := &models.InlineKeyboardMarkup{
			InlineKeyboard: [][]models.InlineKeyboardButton{
				{
					{
						Text:         p.uiConfig().Label(config.ScreenConversationDetail, config.LabelKeyBack, "« Back to Conversations"),
						CallbackData: EncodeActionSubCallback(p.ID(), ticketID, filter, page, fmt.Sprintf("p:%d", max(tlPage, 1))),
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
		EditOrSendMessage(ctx, b, chatID, editMessageID, "⚠️ Failed to load this message from SupportCenter Plus. Please try again.", errKB)
		return
	}

	ui := p.uiConfig()
	text := format.FormatTimelineDetail(ticketID, detail, p.sdp.BaseURL())
	items := CollectMediaItems(detail.Attachments, detail.BodyHTML, p.sdp.BaseURL())
	ref := formatEntryRef(kind, entryID)

	// Zone 3: Configurable Note Detail action grid (default: [["attachments"], ["reply"]])
	catalog := map[string]ButtonResolver{
		config.ActionFiles: func() *models.InlineKeyboardButton {
			if !ui.Features.FilesEnabled || len(items) == 0 {
				return nil
			}
			return &models.InlineKeyboardButton{
				Text: fmt.Sprintf("Files (%d)", len(items)),
				CallbackData: EncodeActionSubCallback(
					p.ID(), ticketID, filter, page,
					fmt.Sprintf("f:%s:%d", ref, tlPage),
				),
			}
		},
		config.ActionReply: func() *models.InlineKeyboardButton {
			if !ui.Features.ConversationReply {
				return nil
			}
			return &models.InlineKeyboardButton{
				Text: "Reply",
				CallbackData: EncodeActionSubCallback(
					p.ID(), ticketID, filter, page,
					fmt.Sprintf("rp:%s:%d", ref, tlPage),
				),
			}
		},
	}
	rows := BuildActionGrid(ui, config.ScreenConversationDetail, ui.ScreenGrid(config.ScreenConversationDetail), catalog)

	// Zone 4: Unified 2-row detail navigation footer (matching Task Detail)
	rows = append(rows,
		[]models.InlineKeyboardButton{
			{
				Text: ui.Label(config.ScreenConversationDetail, config.LabelKeyRefresh, "Refresh •"),
				CallbackData: EncodeActionSubCallback(
					p.ID(), ticketID, filter, page, fmt.Sprintf("v:%s:%d", ref, tlPage),
				),
			},
			{
				Text: ui.Label(config.ScreenConversationDetail, config.LabelKeyBack, "« Back to Conversations"),
				CallbackData: EncodeActionSubCallback(
					p.ID(), ticketID, filter, page, fmt.Sprintf("p:%d", tlPage),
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

	EditOrSendMessage(ctx, b, chatID, editMessageID, text, &models.InlineKeyboardMarkup{InlineKeyboard: rows})
}

func (p *ConversationsProvider) renderEntryAttachmentPicker(
	ctx context.Context,
	ac *ActionContext,
	kind sdp.TimelineKind,
	entryID string,
	tlPage, attPage, returnPage int,
) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	knownURL := p.lookupCachedContentURL(ac.Tech.TelegramUserID, ac.TicketID, kind, entryID)
	detail, err := p.sdp.GetTimelineDetail(ctx, ac.Token, ac.TicketID, kind, entryID, knownURL)
	if err != nil {
		ac.HandleSDPErr(ctx, err)
		return
	}

	ui := p.uiConfig()
	items := CollectMediaItems(detail.Attachments, detail.BodyHTML, p.sdp.BaseURL())
	ref := formatEntryRef(kind, entryID)
	_, kindLabel := format.TimelineEntryBadge(detail.Entry)
	title := fmt.Sprintf("📎 <b>Files for %s #%s</b> (Ticket #%s)", stdhtml.EscapeString(kindLabel), stdhtml.EscapeString(entryID), stdhtml.EscapeString(ac.TicketID))

	text, kb, _ := BuildAttachmentPicker(ui, AttachmentPickerConfig{
		TitleHTML:  title,
		Items:      items,
		Page:       attPage,
		ReturnPage: returnPage,
		PerPage:    p.perPage,
		SelectItemCB: func(item MediaItem) string {
			if item.Kind == MediaKindInlineImage {
				return EncodeActionSubCallback(p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("fi:%s:%d", ref, item.ImageIndex))
			}
			return EncodeActionSubCallback(p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("fx:%s:%d", ref, item.AttachmentIdx))
		},
		PageCB: func(next int) string {
			return EncodeActionSubCallback(p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("f:%s:%d:%d", ref, tlPage, next))
		},
		JumpFirstCB: func(fromPage int) string {
			return EncodeActionSubCallback(p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("f:%s:%d:1:%d", ref, tlPage, fromPage))
		},
		DownloadAllCB: func(effPage int) string {
			return EncodeActionSubCallback(p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("fall:%s:%d", ref, effPage))
		},
		RefreshCB: func(effPage int) string {
			return EncodeActionSubCallback(p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("f:%s:%d:%d", ref, tlPage, effPage))
		},
		BackCB:            EncodeActionSubCallback(p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("v:%s:%d", ref, tlPage)),
		BackLabel:         "« Back to Message",
		SecondaryBackCB:   EncodeActionSubCallback(p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("p:%d", tlPage)),
		SecondaryBackText: "« Back to Conversations",
	})

	EditOrSendMessage(ctx, ac.Bot, ac.ChatID, ac.MessageID, text, kb)
}

func (p *ConversationsProvider) downloadEntryAttachmentByIndex(ctx context.Context, ac *ActionContext, kind sdp.TimelineKind, entryID string, idx int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "⏬ Downloading...",
	})

	knownURL := p.lookupCachedContentURL(ac.Tech.TelegramUserID, ac.TicketID, kind, entryID)
	detail, err := p.sdp.GetTimelineDetail(ctx, ac.Token, ac.TicketID, kind, entryID, knownURL)
	if err != nil {
		ac.HandleSDPErr(ctx, err)
		return
	}
	if idx < 0 || idx >= len(detail.Attachments) {
		p.sendMissingEntryMediaNotice(ctx, ac, entryID, fmt.Sprintf("Attachment #%d", idx+1))
		return
	}
	p.deliverEntryItems(ctx, ac, detail, []MediaItem{{Kind: MediaKindAttachment, AttachmentIdx: idx, Attachment: detail.Attachments[idx]}})
}

func (p *ConversationsProvider) downloadEntryInlineImage(ctx context.Context, ac *ActionContext, kind sdp.TimelineKind, entryID string, imgIdx int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "⏬ Downloading...",
	})

	knownURL := p.lookupCachedContentURL(ac.Tech.TelegramUserID, ac.TicketID, kind, entryID)
	detail, err := p.sdp.GetTimelineDetail(ctx, ac.Token, ac.TicketID, kind, entryID, knownURL)
	if err != nil {
		ac.HandleSDPErr(ctx, err)
		return
	}
	imgs := format.ExtractInlineImages(detail.BodyHTML, p.sdp.BaseURL())
	img, ok := findInlineImageByIndex(imgs, imgIdx)
	if !ok {
		p.sendMissingEntryMediaNotice(ctx, ac, entryID, fmt.Sprintf("Inline Image #%d", imgIdx))
		return
	}
	p.deliverEntryItems(ctx, ac, detail, []MediaItem{{Kind: MediaKindInlineImage, ImageIndex: img.Index, InlineImage: img}})
}

func (p *ConversationsProvider) downloadEntryBatch(ctx context.Context, ac *ActionContext, kind sdp.TimelineKind, entryID string, attPage int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "⏬ Downloading files...",
	})

	knownURL := p.lookupCachedContentURL(ac.Tech.TelegramUserID, ac.TicketID, kind, entryID)
	detail, err := p.sdp.GetTimelineDetail(ctx, ac.Token, ac.TicketID, kind, entryID, knownURL)
	if err != nil {
		ac.HandleSDPErr(ctx, err)
		return
	}
	items := CollectMediaItems(detail.Attachments, detail.BodyHTML, p.sdp.BaseURL())
	batch := BatchItemsForDownloadAll(items, attPage, p.perPage)
	p.deliverEntryItems(ctx, ac, detail, batch)
}

func (p *ConversationsProvider) deliverEntryItems(ctx context.Context, ac *ActionContext, detail *sdp.TimelineDetail, items []MediaItem) {
	_, kindLabel := format.TimelineEntryBadge(detail.Entry)
	ctxLabel := fmt.Sprintf("%s #%s (Ticket #%s)", kindLabel, detail.Entry.ID, ac.TicketID)
	DeliverMediaItems(
		ctx,
		ac,
		p.uiConfig(),
		items,
		ctxLabel,
		p.sdp.TicketWebURL(ac.TicketID),
		func(dlCtx context.Context, item MediaItem) (*sdp.DownloadedFile, error) {
			if item.Kind == MediaKindInlineImage {
				return p.sdp.DownloadInlineImage(dlCtx, ac.Token, item.InlineImage.Src, item.ImageIndex)
			}
			att := item.Attachment
			if err := sdp.CheckAttachmentSizeLimit(att); err != nil {
				return nil, err
			}
			if strings.TrimSpace(att.ContentURL) != "" {
				if f, err := p.sdp.DownloadURL(dlCtx, ac.Token, att.ContentURL, att.Name, att.ContentType); err == nil {
					return f, nil
				} else if sdp.IsAuthError(err) || att.ID == "" {
					return nil, err
				}
			}
			return p.sdp.DownloadRequestAttachment(dlCtx, ac.Token, ac.TicketID, att)
		},
		p.logger,
	)
}

func (p *ConversationsProvider) startAddNote(ctx context.Context, ac *ActionContext, tlPage int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	public := p.uiConfig().Flows.ConversationDefaultVisibility == config.NoteVisibilityPublic
	ac.Dialogs.Set(ac.Tech.TelegramUserID, &PendingDialog{
		ActionID:      p.ID(),
		Step:          stepNoteAddText,
		TicketID:      ac.TicketID,
		Filter:        ac.Filter,
		Page:          ac.Page,
		TaskPage:      max(tlPage, 1),
		Public:        public,
		ChatID:        ac.ChatID,
		EditMessageID: ac.MessageID,
	})

	EditOrSendMessage(
		ctx,
		ac.Bot,
		ac.ChatID,
		ac.MessageID,
		format.FormatNotePrompt(ac.TicketID, public, ""),
		p.notePromptKeyboard(ac.TicketID, ac.Filter, ac.Page, public),
	)
}

func (p *ConversationsProvider) toggleNoteVisibility(ctx context.Context, ac *ActionContext) {
	dlg, ok := ac.Dialogs.Get(ac.Tech.TelegramUserID)
	if !ok || dlg.ActionID != p.ID() || dlg.Step != stepNoteAddText {
		p.answerInvalid(ctx, ac)
		return
	}

	dlg.Public = !dlg.Public
	ac.Dialogs.Set(ac.Tech.TelegramUserID, dlg)

	toast := "🔒 Private note"
	if dlg.Public {
		toast = "🌐 Public note"
	}
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            toast,
	})

	EditOrSendMessage(
		ctx,
		ac.Bot,
		ac.ChatID,
		ac.MessageID,
		format.FormatNotePrompt(dlg.TicketID, dlg.Public, ""),
		p.notePromptKeyboard(dlg.TicketID, dlg.Filter, dlg.Page, dlg.Public),
	)
}

func (p *ConversationsProvider) startReply(ctx context.Context, ac *ActionContext, refKind sdp.TimelineKind, refID string, tlPage int) {
	req, err := p.sdp.GetRequest(ctx, ac.Token, ac.TicketID)
	if err != nil {
		_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: ac.Callback.ID,
		})
		ac.HandleSDPErr(ctx, err)
		return
	}

	requesterEmail := extractRequesterEmail(req)
	if requesterEmail == "" {
		_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: ac.Callback.ID,
			Text:            "⚠️ Requester has no email address on this ticket.",
			ShowAlert:       true,
		})
		return
	}

	toEmails := []string{requesterEmail}
	var ccEmails []string
	replySubject := sdp.FormatReplySubject(ac.TicketID, req.Subject, p.uiConfig().Flows.ConversationReplyIDDelimiter)

	if refKind == sdp.TimelineKindConversation && refID != "" {
		knownURL := p.lookupCachedContentURL(ac.Tech.TelegramUserID, ac.TicketID, refKind, refID)
		if detail, dErr := p.sdp.GetTimelineDetail(ctx, ac.Token, ac.TicketID, refKind, refID, knownURL); dErr == nil && detail != nil {
			ccEmails = filterCCEmails(detail.CC, toEmails)
			if strings.TrimSpace(detail.Entry.Subject) != "" {
				replySubject = sdp.FormatReplySubject(ac.TicketID, detail.Entry.Subject, p.uiConfig().Flows.ConversationReplyIDDelimiter)
			}
		} else if dErr != nil && sdp.IsAuthError(dErr) {
			_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
				CallbackQueryID: ac.Callback.ID,
			})
			ac.HandleSDPErr(ctx, dErr)
			return
		}
	}

	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	ac.Dialogs.Set(ac.Tech.TelegramUserID, &PendingDialog{
		ActionID:      p.ID(),
		Step:          stepReplyText,
		TicketID:      ac.TicketID,
		Filter:        ac.Filter,
		Page:          ac.Page,
		TaskPage:      max(tlPage, 1),
		RefKind:       refKind,
		RefID:         refID,
		ReplyTo:       toEmails,
		ReplyCC:       ccEmails,
		ReplySubject:  replySubject,
		ChatID:        ac.ChatID,
		EditMessageID: ac.MessageID,
	})

	EditOrSendMessage(
		ctx,
		ac.Bot,
		ac.ChatID,
		ac.MessageID,
		format.FormatReplyPrompt(ac.TicketID, replySubject, toEmails, ccEmails, "", ""),
		p.cancelDialogKeyboard(ac.TicketID, ac.Filter, ac.Page),
	)
}

func (p *ConversationsProvider) confirmSendReply(ctx context.Context, ac *ActionContext) {
	dlg, ok := ac.Dialogs.Get(ac.Tech.TelegramUserID)
	if !ok || dlg.ActionID != p.ID() || dlg.Step != stepReplyConfirm || strings.TrimSpace(dlg.Draft) == "" {
		p.answerInvalid(ctx, ac)
		return
	}

	_, err := p.sdp.ReplyToRequester(ctx, ac.Token, dlg.TicketID, dlg.ReplySubject, dlg.Draft, dlg.ReplyTo, dlg.ReplyCC)
	if err != nil {
		_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: ac.Callback.ID,
		})
		if sdp.IsAuthError(err) {
			ac.Dialogs.Clear(ac.Tech.TelegramUserID)
			ac.HandleSDPErr(ctx, err)
			return
		}
		p.logger.Warn("ReplyToRequester failed", "ticket_id", dlg.TicketID, "err", err)
		errBanner := "⚠️ <i>Failed to send reply. You can retry or edit your message.</i>\n\n"
		EditOrSendMessage(
			ctx,
			ac.Bot,
			ac.ChatID,
			ac.MessageID,
			errBanner+format.FormatReplyPreview(dlg.TicketID, dlg.ReplySubject, dlg.ReplyTo, dlg.ReplyCC, dlg.Draft),
			p.replyPreviewKeyboard(dlg.TicketID, dlg.Filter, dlg.Page),
		)
		return
	}

	ac.Dialogs.Clear(ac.Tech.TelegramUserID)
	p.cache.ClearTicket(ac.Tech.TelegramUserID, dlg.TicketID)

	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "✅ Reply sent.",
	})

	p.renderTimelineFor(
		ctx,
		ac.Bot,
		ac.ChatID,
		ac.MessageID,
		ac.Tech.TelegramUserID,
		ac.Token,
		dlg.TicketID,
		dlg.Filter,
		dlg.Page,
		1,
		0,
		true,
		"✅ <i>Reply sent!</i>",
		ac.HandleSDPErr,
	)
}

func (p *ConversationsProvider) editReplyDraft(ctx context.Context, ac *ActionContext) {
	dlg, ok := ac.Dialogs.Get(ac.Tech.TelegramUserID)
	if !ok || dlg.ActionID != p.ID() || dlg.Step != stepReplyConfirm {
		p.answerInvalid(ctx, ac)
		return
	}

	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	dlg.Step = stepReplyText
	ac.Dialogs.Set(ac.Tech.TelegramUserID, dlg)

	EditOrSendMessage(
		ctx,
		ac.Bot,
		ac.ChatID,
		ac.MessageID,
		format.FormatReplyPrompt(dlg.TicketID, dlg.ReplySubject, dlg.ReplyTo, dlg.ReplyCC, dlg.Draft, ""),
		p.cancelDialogKeyboard(dlg.TicketID, dlg.Filter, dlg.Page),
	)
}

func (p *ConversationsProvider) cancelDialogCallback(ctx context.Context, ac *ActionContext) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	dlg, existed := ac.Dialogs.Clear(ac.Tech.TelegramUserID)
	if existed && dlg.RefKind != 0 && dlg.RefID != "" {
		p.renderEntryDetailFor(
			ctx,
			ac.Bot,
			ac.ChatID,
			ac.MessageID,
			ac.Tech.TelegramUserID,
			ac.Token,
			dlg.TicketID,
			dlg.Filter,
			dlg.Page,
			dlg.RefKind,
			dlg.RefID,
			max(dlg.TaskPage, 1),
			ac.HandleSDPErr,
		)
		return
	}
	tlPage := 1
	if existed && dlg.TaskPage > 1 {
		tlPage = dlg.TaskPage
	}
	p.renderTimelineFor(
		ctx,
		ac.Bot,
		ac.ChatID,
		ac.MessageID,
		ac.Tech.TelegramUserID,
		ac.Token,
		ac.TicketID,
		ac.Filter,
		ac.Page,
		tlPage,
		0,
		false,
		"",
		ac.HandleSDPErr,
	)
}

// HandleText processes follow-up text messages for Add Note and Reply dialogs.
func (p *ConversationsProvider) HandleText(ctx context.Context, tc *TextContext) {
	if tc.Dialog == nil || !p.uiConfig().Features.ConversationEnabled {
		tc.Dialogs.Clear(tc.Tech.TelegramUserID)
		return
	}

	ui := p.uiConfig()
	switch tc.Dialog.Step {
	case stepNoteAddText:
		if !ui.Features.ConversationAddNote {
			tc.Dialogs.Clear(tc.Tech.TelegramUserID)
			return
		}
		p.handleAddNoteText(ctx, tc)
	case stepReplyText:
		if !ui.Features.ConversationReply {
			tc.Dialogs.Clear(tc.Tech.TelegramUserID)
			return
		}
		p.handleReplyText(ctx, tc)
	default:
		// Ignore stray text while on reply_confirm preview; keep the preview dialog active.
	}
}

func (p *ConversationsProvider) handleAddNoteText(ctx context.Context, tc *TextContext) {
	_, _ = tc.Bot.DeleteMessage(ctx, &tgbot.DeleteMessageParams{
		ChatID:    tc.Message.Chat.ID,
		MessageID: tc.Message.ID,
	})

	body := strings.TrimSpace(tc.Message.Text)
	if body == "" || utf8.RuneCountInString(body) > maxNoteTextRunes {
		EditOrSendMessage(
			ctx,
			tc.Bot,
			tc.Dialog.ChatID,
			tc.Dialog.EditMessageID,
			format.FormatNotePrompt(
				tc.Dialog.TicketID,
				tc.Dialog.Public,
				fmt.Sprintf("⚠️ Note text must be between 1 and %d characters. Please try again.", maxNoteTextRunes),
			),
			p.notePromptKeyboard(tc.Dialog.TicketID, tc.Dialog.Filter, tc.Dialog.Page, tc.Dialog.Public),
		)
		return
	}

	if _, err := p.sdp.AddNote(ctx, tc.Token, tc.Dialog.TicketID, body, tc.Dialog.Public); err != nil {
		if sdp.IsAuthError(err) {
			tc.Dialogs.Clear(tc.Tech.TelegramUserID)
			tc.HandleSDPErr(ctx, err)
			return
		}
		p.logger.Warn("AddNote failed", "ticket_id", tc.Dialog.TicketID, "err", err)
		EditOrSendMessage(
			ctx,
			tc.Bot,
			tc.Dialog.ChatID,
			tc.Dialog.EditMessageID,
			format.FormatNotePrompt(tc.Dialog.TicketID, tc.Dialog.Public, "⚠️ Failed to save note in SupportCenter Plus. Please try again."),
			p.notePromptKeyboard(tc.Dialog.TicketID, tc.Dialog.Filter, tc.Dialog.Page, tc.Dialog.Public),
		)
		return
	}

	tc.Dialogs.Clear(tc.Tech.TelegramUserID)
	p.cache.ClearTicket(tc.Tech.TelegramUserID, tc.Dialog.TicketID)

	p.renderTimelineFor(
		ctx,
		tc.Bot,
		tc.Dialog.ChatID,
		tc.Dialog.EditMessageID,
		tc.Tech.TelegramUserID,
		tc.Token,
		tc.Dialog.TicketID,
		tc.Dialog.Filter,
		tc.Dialog.Page,
		1,
		0,
		true,
		"✅ <i>Note added!</i>",
		tc.HandleSDPErr,
	)
}

func (p *ConversationsProvider) handleReplyText(ctx context.Context, tc *TextContext) {
	_, _ = tc.Bot.DeleteMessage(ctx, &tgbot.DeleteMessageParams{
		ChatID:    tc.Message.Chat.ID,
		MessageID: tc.Message.ID,
	})

	body := strings.TrimSpace(tc.Message.Text)
	if body == "" || utf8.RuneCountInString(body) > maxNoteTextRunes {
		EditOrSendMessage(
			ctx,
			tc.Bot,
			tc.Dialog.ChatID,
			tc.Dialog.EditMessageID,
			format.FormatReplyPrompt(
				tc.Dialog.TicketID,
				tc.Dialog.ReplySubject,
				tc.Dialog.ReplyTo,
				tc.Dialog.ReplyCC,
				tc.Dialog.Draft,
				fmt.Sprintf("⚠️ Reply text must be between 1 and %d characters. Please try again.", maxNoteTextRunes),
			),
			p.cancelDialogKeyboard(tc.Dialog.TicketID, tc.Dialog.Filter, tc.Dialog.Page),
		)
		return
	}

	if p.uiConfig().Flows.ConversationConfirmReply {
		dlg := *tc.Dialog
		dlg.Step = stepReplyConfirm
		dlg.Draft = body
		tc.Dialogs.Set(tc.Tech.TelegramUserID, &dlg)

		EditOrSendMessage(
			ctx,
			tc.Bot,
			dlg.ChatID,
			dlg.EditMessageID,
			format.FormatReplyPreview(dlg.TicketID, dlg.ReplySubject, dlg.ReplyTo, dlg.ReplyCC, body),
			p.replyPreviewKeyboard(dlg.TicketID, dlg.Filter, dlg.Page),
		)
		return
	}

	// Direct send when flows.notes.confirm_reply == false
	if _, err := p.sdp.ReplyToRequester(ctx, tc.Token, tc.Dialog.TicketID, tc.Dialog.ReplySubject, body, tc.Dialog.ReplyTo, tc.Dialog.ReplyCC); err != nil {
		if sdp.IsAuthError(err) {
			tc.Dialogs.Clear(tc.Tech.TelegramUserID)
			tc.HandleSDPErr(ctx, err)
			return
		}
		p.logger.Warn("ReplyToRequester (direct) failed", "ticket_id", tc.Dialog.TicketID, "err", err)
		EditOrSendMessage(
			ctx,
			tc.Bot,
			tc.Dialog.ChatID,
			tc.Dialog.EditMessageID,
			format.FormatReplyPrompt(
				tc.Dialog.TicketID,
				tc.Dialog.ReplySubject,
				tc.Dialog.ReplyTo,
				tc.Dialog.ReplyCC,
				body,
				"⚠️ Failed to send reply in SupportCenter Plus. Please try again.",
			),
			p.cancelDialogKeyboard(tc.Dialog.TicketID, tc.Dialog.Filter, tc.Dialog.Page),
		)
		return
	}

	tc.Dialogs.Clear(tc.Tech.TelegramUserID)
	p.cache.ClearTicket(tc.Tech.TelegramUserID, tc.Dialog.TicketID)

	p.renderTimelineFor(
		ctx,
		tc.Bot,
		tc.Dialog.ChatID,
		tc.Dialog.EditMessageID,
		tc.Tech.TelegramUserID,
		tc.Token,
		tc.Dialog.TicketID,
		tc.Dialog.Filter,
		tc.Dialog.Page,
		1,
		0,
		true,
		"✅ <i>Reply sent!</i>",
		tc.HandleSDPErr,
	)
}

// HandleCancel aborts an active Add Note or Reply dialog when /cancel is sent.
func (p *ConversationsProvider) HandleCancel(ctx context.Context, tc *TextContext) {
	if tc.Dialog == nil {
		return
	}
	if tc.Dialog.RefKind != 0 && tc.Dialog.RefID != "" {
		p.renderEntryDetailFor(
			ctx,
			tc.Bot,
			tc.Dialog.ChatID,
			tc.Dialog.EditMessageID,
			tc.Tech.TelegramUserID,
			tc.Token,
			tc.Dialog.TicketID,
			tc.Dialog.Filter,
			tc.Dialog.Page,
			tc.Dialog.RefKind,
			tc.Dialog.RefID,
			max(tc.Dialog.TaskPage, 1),
			tc.HandleSDPErr,
		)
		return
	}
	p.renderTimelineFor(
		ctx,
		tc.Bot,
		tc.Dialog.ChatID,
		tc.Dialog.EditMessageID,
		tc.Tech.TelegramUserID,
		tc.Token,
		tc.Dialog.TicketID,
		tc.Dialog.Filter,
		tc.Dialog.Page,
		max(tc.Dialog.TaskPage, 1),
		0,
		false,
		"",
		tc.HandleSDPErr,
	)
}

func (p *ConversationsProvider) notePromptKeyboard(ticketID string, filter sdp.FilterKind, page int, public bool) *models.InlineKeyboardMarkup {
	toggleText := "🔒 Private ⇄ Switch to 🌐 Public"
	if public {
		toggleText = "🌐 Public ⇄ Switch to 🔒 Private"
	}
	return &models.InlineKeyboardMarkup{
		InlineKeyboard: [][]models.InlineKeyboardButton{
			{
				{
					Text:         toggleText,
					CallbackData: EncodeActionSubCallback(p.ID(), ticketID, filter, page, "vis"),
				},
			},
			{
				{
					Text:         p.uiConfig().Label("", config.LabelKeyCancel, "Cancel"),
					CallbackData: EncodeActionSubCallback(p.ID(), ticketID, filter, page, "cnl"),
				},
			},
		},
	}
}

func (p *ConversationsProvider) replyPreviewKeyboard(ticketID string, filter sdp.FilterKind, page int) *models.InlineKeyboardMarkup {
	return &models.InlineKeyboardMarkup{
		InlineKeyboard: [][]models.InlineKeyboardButton{
			{
				{
					Text:         "Send",
					CallbackData: EncodeActionSubCallback(p.ID(), ticketID, filter, page, "snd"),
				},
				{
					Text:         "Edit",
					CallbackData: EncodeActionSubCallback(p.ID(), ticketID, filter, page, "edt"),
				},
			},
			{
				{
					Text:         p.uiConfig().Label("", config.LabelKeyCancel, "« Cancel"),
					CallbackData: EncodeActionSubCallback(p.ID(), ticketID, filter, page, "cnl"),
				},
			},
		},
	}
}

func (p *ConversationsProvider) cancelDialogKeyboard(ticketID string, filter sdp.FilterKind, page int) *models.InlineKeyboardMarkup {
	return &models.InlineKeyboardMarkup{
		InlineKeyboard: [][]models.InlineKeyboardButton{
			{
				{
					Text:         p.uiConfig().Label("", config.LabelKeyCancel, "Cancel"),
					CallbackData: EncodeActionSubCallback(p.ID(), ticketID, filter, page, "cnl"),
				},
			},
		},
	}
}

func (p *ConversationsProvider) lookupCachedContentURL(userID int64, ticketID string, kind sdp.TimelineKind, entryID string) string {
	if kind != sdp.TimelineKindConversation || p.uiConfig().Features.ConversationCacheTTL <= 0 {
		return ""
	}
	res, ok := p.cache.Get(userID, ticketID)
	if !ok || res == nil {
		return ""
	}
	for _, e := range res.Entries {
		if e.Kind == kind && e.ID == entryID {
			return e.ContentURL
		}
	}
	return ""
}

func (p *ConversationsProvider) sendMissingEntryMediaNotice(ctx context.Context, ac *ActionContext, entryID, label string) {
	_, _ = ac.Bot.SendMessage(ctx, &tgbot.SendMessageParams{
		ChatID:      ac.ChatID,
		ParseMode:   models.ParseModeHTML,
		Text:        fmt.Sprintf("⚠️ <b>%s</b> is no longer available on message #%s.", stdhtml.EscapeString(label), stdhtml.EscapeString(entryID)),
		ReplyMarkup: MediaCloseKeyboard(p.uiConfig()),
	})
}

func (p *ConversationsProvider) answerInvalid(ctx context.Context, ac *ActionContext) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "Invalid note/conversation action.",
	})
}

func (p *ConversationsProvider) answerDisabled(ctx context.Context, ac *ActionContext) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "This action is disabled.",
		ShowAlert:       true,
	})
}

func formatEntryRef(kind sdp.TimelineKind, id string) string {
	return string(byte(kind)) + strings.TrimSpace(id)
}

func parseEntryRef(raw string) (sdp.TimelineKind, string, bool) {
	raw = strings.TrimSpace(raw)
	if len(raw) < 2 {
		return 0, "", false
	}
	k := sdp.TimelineKind(raw[0])
	if k != sdp.TimelineKindNote && k != sdp.TimelineKindConversation {
		return 0, "", false
	}
	id := strings.TrimSpace(raw[1:])
	if id == "" {
		return 0, "", false
	}
	return k, id, true
}

func extractRequesterEmail(req *sdpapi.DefaultRequest) string {
	if req == nil || req.Requester == nil {
		return ""
	}
	if req.Requester.EmailID != nil && strings.TrimSpace(*req.Requester.EmailID) != "" {
		return strings.TrimSpace(*req.Requester.EmailID)
	}
	if strings.Contains(req.Requester.Name, "@") {
		return strings.TrimSpace(req.Requester.Name)
	}
	return ""
}

func filterCCEmails(cc, exclude []string) []string {
	excl := make(map[string]struct{}, len(exclude))
	for _, e := range exclude {
		excl[strings.ToLower(strings.TrimSpace(e))] = struct{}{}
	}
	var out []string
	seen := make(map[string]struct{}, len(cc))
	for _, raw := range cc {
		addr := strings.TrimSpace(raw)
		if addr == "" {
			continue
		}
		lower := strings.ToLower(addr)
		if _, skip := excl[lower]; skip {
			continue
		}
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		out = append(out, addr)
	}
	return out
}
