package bot

import (
	"context"
	"fmt"
	stdhtml "html"
	"log/slog"
	"strconv"
	"strings"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/s2gamb/bot-go/internal/config"
	"github.com/s2gamb/bot-go/internal/format"
	"github.com/s2gamb/bot-go/internal/sdp"
	sdpapi "github.com/s2gamb/bot-go/pkg/sdp"
)

const attachmentsActionID = ActionRouteAttachments

var (
	_ Module               = (*AttachmentsProvider)(nil)
	_ DetailActionProvider = (*AttachmentsProvider)(nil)
	_ UIConfigurable       = (*AttachmentsProvider)(nil)
	_ ModuleGate           = (*AttachmentsProvider)(nil)
)

func init() {
	config.RegisterModuleConfigSpec(config.ModuleConfigSpec{
		Name: config.ModuleFiles,
		Screens: []config.ScreenSpec{
			{
				Screen:         config.ScreenFileList,
				AllowedActions: []string{config.ActionDownloadAll},
				DefaultGrid:    [][]string{{config.ActionDownloadAll}},
				ParentActions: map[string][]string{
					config.ScreenTicketDetail:       {config.ActionFiles},
					config.ScreenTaskDetail:         {config.ActionFiles},
					config.ScreenConversationDetail: {config.ActionFiles},
					config.ScreenResolutionDetail:   {config.ActionFiles},
				},
			},
		},
	})
}

// AttachmentsModule constructs an AttachmentsProvider from shared ModuleDeps.
func AttachmentsModule(deps ModuleDeps) Module {
	return NewAttachmentsProvider(deps.SDP, deps.PerPage, deps.Logger)
}

// AttachmentsProvider implements DetailActionProvider for browsing and downloading
// ticket attachments and inline description images ("a:att:<ticketID>:<filter>:<page>[:<sub>]").
type AttachmentsProvider struct {
	sdp     *sdp.Service
	perPage int
	logger  *slog.Logger
	ui      *config.UIConfig
}

// NewAttachmentsProvider creates a new AttachmentsProvider.
func NewAttachmentsProvider(sdpSvc *sdp.Service, perPage int, logger *slog.Logger) *AttachmentsProvider {
	if perPage < 1 {
		perPage = 8
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &AttachmentsProvider{
		sdp:     sdpSvc,
		perPage: perPage,
		logger:  logger,
		ui:      config.DefaultUIConfig(),
	}
}

// SetUIConfig attaches declarative feature, flow, and layout configuration to AttachmentsProvider.
func (p *AttachmentsProvider) SetUIConfig(ui *config.UIConfig) {
	if ui == nil {
		p.ui = config.DefaultUIConfig()
		return
	}
	p.ui = ui
}

func (p *AttachmentsProvider) uiConfig() *config.UIConfig {
	if p == nil || p.ui == nil {
		return config.DefaultUIConfig()
	}
	return p.ui
}

// ID returns the short callback route ID ("att").
func (p *AttachmentsProvider) ID() string {
	return attachmentsActionID
}

// Enabled reports whether the Attachments module is enabled in ui.
func (p *AttachmentsProvider) Enabled(ui *config.UIConfig) bool {
	if ui == nil {
		return true
	}
	return ui.Features.FilesEnabled
}

// TicketButtons dynamically exposes "📎 Files (N)" on Ticket Detail only when the ticket
// has at least one attachment or downloadable inline image (zero extra API calls).
func (p *AttachmentsProvider) TicketButtons(bc TicketButtonContext) map[string]models.InlineKeyboardButton {
	if bc.Req == nil || bc.Req.ID == "" || !p.uiConfig().Features.FilesEnabled {
		return nil
	}
	items := CollectRequestMediaItems(bc.Req, p.sdp.BaseURL())
	if len(items) == 0 {
		return nil
	}
	return map[string]models.InlineKeyboardButton{
		config.ActionFiles: {
			Text:         fmt.Sprintf("Files (%d)", len(items)),
			CallbackData: EncodeActionCallback(p.ID(), bc.Req.ID, bc.Filter, bc.Page),
		},
	}
}

// Handle dispatches picker pagination, single attachment/image downloads, and Download All.
func (p *AttachmentsProvider) Handle(ctx context.Context, ac *ActionContext) {
	if !p.uiConfig().Features.FilesEnabled {
		p.answerDisabled(ctx, ac)
		return
	}
	if ac.Dialogs != nil && ac.Tech != nil {
		ac.Dialogs.Clear(ac.Tech.TelegramUserID)
	}

	switch {
	case ac.Sub == "":
		p.renderPicker(ctx, ac, 1, 0)

	case strings.HasPrefix(ac.Sub, "p:"):
		parts := strings.Split(strings.TrimPrefix(ac.Sub, "p:"), ":")
		if len(parts) != 1 && len(parts) != 2 {
			p.answerInvalid(ctx, ac)
			return
		}
		attPage, err := strconv.Atoi(parts[0])
		if err != nil || attPage < 1 {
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
		p.renderPicker(ctx, ac, attPage, returnPage)

	case strings.HasPrefix(ac.Sub, "a:"):
		attID := strings.TrimSpace(strings.TrimPrefix(ac.Sub, "a:"))
		if attID == "" {
			p.answerInvalid(ctx, ac)
			return
		}
		p.downloadSingleAttachmentByID(ctx, ac, attID)

	case strings.HasPrefix(ac.Sub, "x:"):
		idx, err := strconv.Atoi(strings.TrimPrefix(ac.Sub, "x:"))
		if err != nil || idx < 0 {
			p.answerInvalid(ctx, ac)
			return
		}
		p.downloadSingleAttachmentByIndex(ctx, ac, idx)

	case strings.HasPrefix(ac.Sub, "i:"):
		imgIdx, err := strconv.Atoi(strings.TrimPrefix(ac.Sub, "i:"))
		if err != nil || imgIdx < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		p.downloadSingleInlineImage(ctx, ac, imgIdx)

	case strings.HasPrefix(ac.Sub, "all:"):
		attPage, err := strconv.Atoi(strings.TrimPrefix(ac.Sub, "all:"))
		if err != nil || attPage < 1 {
			p.answerInvalid(ctx, ac)
			return
		}
		p.downloadBatch(ctx, ac, attPage)

	default:
		p.answerInvalid(ctx, ac)
	}
}

func (p *AttachmentsProvider) renderPicker(ctx context.Context, ac *ActionContext, attPage, returnPage int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
	})

	req, err := p.sdp.GetRequest(ctx, ac.Token, ac.TicketID)
	if err != nil {
		ac.HandleSDPErr(ctx, err)
		return
	}

	ui := p.uiConfig()
	items := CollectRequestMediaItems(req, p.sdp.BaseURL())
	title := fmt.Sprintf("📎 <b>Files for Ticket #%s</b>", stdhtml.EscapeString(ac.TicketID))

	text, kb, _ := BuildAttachmentPicker(ui, AttachmentPickerConfig{
		TitleHTML:  title,
		Items:      items,
		Page:       attPage,
		ReturnPage: returnPage,
		PerPage:    p.perPage,
		SelectItemCB: func(item MediaItem) string {
			return p.encodeSelectItemCallback(ac.TicketID, ac.Filter, ac.Page, item)
		},
		PageCB: func(next int) string {
			return EncodeActionSubCallback(p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("p:%d", next))
		},
		JumpFirstCB: func(fromPage int) string {
			return EncodeActionSubCallback(p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("p:1:%d", fromPage))
		},
		DownloadAllCB: func(effPage int) string {
			return EncodeActionSubCallback(p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("all:%d", effPage))
		},
		RefreshCB: func(effPage int) string {
			return EncodeActionSubCallback(p.ID(), ac.TicketID, ac.Filter, ac.Page, fmt.Sprintf("p:%d", effPage))
		},
		BackCB:    EncodeDetailCallback(ac.TicketID, ac.Filter, ac.Page),
		BackLabel: ui.Label(config.ScreenFileList, config.LabelKeyBack, "« Back to Ticket"),
	})

	EditOrSendMessage(ctx, ac.Bot, ac.ChatID, ac.MessageID, text, kb)
}

func (p *AttachmentsProvider) encodeSelectItemCallback(ticketID string, filter sdp.FilterKind, page int, item MediaItem) string {
	if item.Kind == MediaKindInlineImage {
		return EncodeActionSubCallback(p.ID(), ticketID, filter, page, fmt.Sprintf("i:%d", item.ImageIndex))
	}
	attID := strings.TrimSpace(item.Attachment.ID)
	if attID != "" && !strings.Contains(attID, ":") {
		raw := fmt.Sprintf("%s%s:%s:%s:%d:a:%s", PrefixDetailAction, p.ID(), ticketID, sdp.ParseFilterKind(string(filter)), max(page, 1), attID)
		if len(raw) <= maxCallbackDataBytes {
			return raw
		}
	}
	return EncodeActionSubCallback(p.ID(), ticketID, filter, page, fmt.Sprintf("x:%d", item.AttachmentIdx))
}

func (p *AttachmentsProvider) downloadSingleAttachmentByID(ctx context.Context, ac *ActionContext, attID string) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "⏬ Downloading...",
	})

	req, err := p.sdp.GetRequest(ctx, ac.Token, ac.TicketID)
	if err != nil {
		ac.HandleSDPErr(ctx, err)
		return
	}

	att, ok := findAttachmentByID(req.Attachments, attID)
	if !ok {
		p.sendMissingNotice(ctx, ac, "Attachment #"+attID)
		return
	}
	p.deliverTicketAttachment(ctx, ac, att)
}

func (p *AttachmentsProvider) downloadSingleAttachmentByIndex(ctx context.Context, ac *ActionContext, idx int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "⏬ Downloading...",
	})

	req, err := p.sdp.GetRequest(ctx, ac.Token, ac.TicketID)
	if err != nil {
		ac.HandleSDPErr(ctx, err)
		return
	}

	if idx < 0 || idx >= len(req.Attachments) {
		p.sendMissingNotice(ctx, ac, fmt.Sprintf("Attachment #%d", idx+1))
		return
	}
	p.deliverTicketAttachment(ctx, ac, req.Attachments[idx])
}

func (p *AttachmentsProvider) downloadSingleInlineImage(ctx context.Context, ac *ActionContext, imgIdx int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "⏬ Downloading...",
	})

	req, err := p.sdp.GetRequest(ctx, ac.Token, ac.TicketID)
	if err != nil {
		ac.HandleSDPErr(ctx, err)
		return
	}

	imgs := format.ExtractInlineImages(RequestDescriptionHTML(req), p.sdp.BaseURL())
	img, ok := findInlineImageByIndex(imgs, imgIdx)
	if !ok {
		p.sendMissingNotice(ctx, ac, fmt.Sprintf("Inline Image #%d", imgIdx))
		return
	}
	p.deliverTicketInlineImage(ctx, ac, img)
}

func (p *AttachmentsProvider) downloadBatch(ctx context.Context, ac *ActionContext, attPage int) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "⏬ Downloading files...",
	})

	req, err := p.sdp.GetRequest(ctx, ac.Token, ac.TicketID)
	if err != nil {
		ac.HandleSDPErr(ctx, err)
		return
	}

	items := CollectRequestMediaItems(req, p.sdp.BaseURL())
	batch := BatchItemsForDownloadAll(items, attPage, p.perPage)
	p.deliverTicketItems(ctx, ac, batch)
}

func (p *AttachmentsProvider) deliverTicketAttachment(ctx context.Context, ac *ActionContext, att sdpapi.Attachment) {
	p.deliverTicketItems(ctx, ac, []MediaItem{{Kind: MediaKindAttachment, Attachment: att}})
}

func (p *AttachmentsProvider) deliverTicketInlineImage(ctx context.Context, ac *ActionContext, img format.InlineImage) {
	p.deliverTicketItems(ctx, ac, []MediaItem{{Kind: MediaKindInlineImage, ImageIndex: img.Index, InlineImage: img}})
}

func (p *AttachmentsProvider) deliverTicketItems(ctx context.Context, ac *ActionContext, items []MediaItem) {
	DeliverMediaItems(
		ctx,
		ac,
		p.uiConfig(),
		items,
		"Ticket #"+ac.TicketID,
		p.sdp.TicketWebURL(ac.TicketID),
		func(dlCtx context.Context, item MediaItem) (*sdp.DownloadedFile, error) {
			if item.Kind == MediaKindInlineImage {
				return p.sdp.DownloadInlineImage(dlCtx, ac.Token, item.InlineImage.Src, item.ImageIndex)
			}
			return p.sdp.DownloadRequestAttachment(dlCtx, ac.Token, ac.TicketID, item.Attachment)
		},
		p.logger,
	)
}

func (p *AttachmentsProvider) sendMissingNotice(ctx context.Context, ac *ActionContext, label string) {
	_, _ = ac.Bot.SendMessage(ctx, &tgbot.SendMessageParams{
		ChatID:      ac.ChatID,
		ParseMode:   models.ParseModeHTML,
		Text:        fmt.Sprintf("⚠️ <b>%s</b> is no longer available on Ticket #%s.", stdhtml.EscapeString(label), stdhtml.EscapeString(ac.TicketID)),
		ReplyMarkup: MediaCloseKeyboard(p.uiConfig()),
	})
}

func (p *AttachmentsProvider) answerInvalid(ctx context.Context, ac *ActionContext) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "Invalid file request.",
	})
}

func (p *AttachmentsProvider) answerDisabled(ctx context.Context, ac *ActionContext) {
	_, _ = ac.Bot.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: ac.Callback.ID,
		Text:            "Attachments module is disabled.",
		ShowAlert:       true,
	})
}
