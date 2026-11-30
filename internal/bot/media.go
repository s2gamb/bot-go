package bot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	stdhtml "html"
	"log/slog"
	"net/url"
	"path"
	"strings"
	"unicode/utf8"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/s2gamb/bot-go/internal/config"
	"github.com/s2gamb/bot-go/internal/format"
	"github.com/s2gamb/bot-go/internal/sdp"
	sdpapi "github.com/s2gamb/sdp-go"
)

// MediaKind distinguishes explicit SDP file attachments from inline HTML <img> elements.
type MediaKind string

const (
	MediaKindAttachment  MediaKind = "att"
	MediaKindInlineImage MediaKind = "img"

	maxBatchDownloadItems = 10
	maxMediaCaptionRunes  = 1024
	maxPickerButtonRunes  = 128
)

// MediaItem represents a single downloadable attachment or inline image in an entity's picker.
type MediaItem struct {
	Kind          MediaKind
	AttachmentIdx int
	Attachment    sdpapi.Attachment
	ImageIndex    int
	InlineImage   format.InlineImage
}

// CollectMediaItems merges explicit SDP attachments with unique downloadable inline <img> elements
// extracted from rawHTML (reusable across Tickets, Tasks, Conversations/Notes, and Resolutions).
func CollectMediaItems(attachments []sdpapi.Attachment, rawHTML string, sdpBaseURL string) []MediaItem {
	inlineImgs := format.DeduplicateInlineImages(attachments, format.ExtractInlineImages(rawHTML, sdpBaseURL))
	if len(attachments) == 0 && len(inlineImgs) == 0 {
		return nil
	}

	items := make([]MediaItem, 0, len(attachments)+len(inlineImgs))
	for i, att := range attachments {
		items = append(items, MediaItem{
			Kind:          MediaKindAttachment,
			AttachmentIdx: i,
			Attachment:    att,
		})
	}
	for _, img := range inlineImgs {
		items = append(items, MediaItem{
			Kind:        MediaKindInlineImage,
			ImageIndex:  img.Index,
			InlineImage: img,
		})
	}
	return items
}

// RequestDescriptionHTML extracts the primary HTML description from a SupportCenter request.
func RequestDescriptionHTML(req *sdpapi.DefaultRequest) string {
	if req == nil {
		return ""
	}
	if req.Description != nil && strings.TrimSpace(*req.Description) != "" {
		return *req.Description
	}
	return req.ShortDescription
}

// CollectRequestMediaItems collects all downloadable attachments and inline images on a ticket.
func CollectRequestMediaItems(req *sdpapi.DefaultRequest, sdpBaseURL string) []MediaItem {
	if req == nil {
		return nil
	}
	return CollectMediaItems(req.Attachments, RequestDescriptionHTML(req), sdpBaseURL)
}

// TaskDescriptionHTML extracts the HTML description from a SupportCenter task.
func TaskDescriptionHTML(task *sdpapi.DefaultTask) string {
	if task == nil || task.Description == nil {
		return ""
	}
	return *task.Description
}

// CollectTaskMediaItems collects all downloadable attachments and inline images on a task.
func CollectTaskMediaItems(task *sdpapi.DefaultTask, sdpBaseURL string) []MediaItem {
	if task == nil {
		return nil
	}
	return CollectMediaItems(task.Attachments, TaskDescriptionHTML(task), sdpBaseURL)
}

// FormatMediaButtonLabel formats a single-line 128-rune padded/truncated button label for the picker.
func FormatMediaButtonLabel(item MediaItem) string {
	var raw string
	switch item.Kind {
	case MediaKindInlineImage:
		label := fmt.Sprintf("🖼 Inline Image #%d", item.ImageIndex)
		if hint := inlineImageHint(item.InlineImage); hint != "" {
			label += " — " + hint
		}
		raw = label

	default:
		name := strings.TrimSpace(item.Attachment.Name)
		if name == "" {
			if item.Attachment.ID != "" {
				name = "Attachment #" + strings.TrimSpace(item.Attachment.ID)
			} else {
				name = fmt.Sprintf("Attachment #%d", item.AttachmentIdx+1)
			}
		}
		name = strings.Join(strings.Fields(name), " ")
		icon := attachmentEmoji(name, item.Attachment.ContentType)
		if item.Attachment.Size != nil && strings.TrimSpace(item.Attachment.Size.String()) != "" {
			raw = fmt.Sprintf("%s %s (%s)", icon, name, strings.TrimSpace(item.Attachment.Size.String()))
		} else {
			raw = fmt.Sprintf("%s %s", icon, name)
		}
	}

	return padOrTruncateButtonLabel(raw)
}

// MediaItemShortName returns a concise human-readable display name for captions and error notices.
func MediaItemShortName(item MediaItem) string {
	if item.Kind == MediaKindInlineImage {
		if item.InlineImage.Alt != "" {
			return fmt.Sprintf("Inline Image #%d (%s)", item.ImageIndex, item.InlineImage.Alt)
		}
		return fmt.Sprintf("Inline Image #%d", item.ImageIndex)
	}
	if name := strings.TrimSpace(item.Attachment.Name); name != "" {
		return name
	}
	if id := strings.TrimSpace(item.Attachment.ID); id != "" {
		return "Attachment #" + id
	}
	return fmt.Sprintf("Attachment #%d", item.AttachmentIdx+1)
}

func inlineImageHint(img format.InlineImage) string {
	if img.Alt != "" {
		return img.Alt
	}
	trimmed := strings.TrimSpace(img.Src)
	if trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "data:") {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	base := strings.TrimSpace(path.Base(u.Path))
	if base == "" || base == "." || base == "/" || strings.EqualFold(base, "images") || strings.EqualFold(base, "download") {
		return ""
	}
	if ext := path.Ext(base); ext != "" {
		return base
	}
	return ""
}

func attachmentEmoji(name, contentType string) string {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	ext := strings.ToLower(path.Ext(name))

	if strings.HasPrefix(ct, "image/") {
		return "🖼"
	}
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".svg", ".heic":
		return "🖼"
	case ".pdf":
		return "📕"
	case ".zip", ".rar", ".7z", ".tar", ".gz", ".tgz":
		return "🗜"
	case ".xls", ".xlsx", ".csv":
		return "📊"
	case ".doc", ".docx", ".txt", ".log", ".json", ".xml", ".yaml", ".yml", ".md":
		return "📄"
	default:
		if ct == "application/pdf" {
			return "📕"
		}
		if strings.HasPrefix(ct, "text/") {
			return "📄"
		}
		return "📎"
	}
}

func padOrTruncateButtonLabel(s string) string {
	runeLen := utf8.RuneCountInString(s)
	if runeLen < maxPickerButtonRunes {
		return s + strings.Repeat(" ", maxPickerButtonRunes-runeLen-1) + "."
	}
	if runeLen == maxPickerButtonRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxPickerButtonRunes-1]) + "…"
}

// AttachmentPickerConfig configures the universal 4-zone Attachment & Inline Image picker screen.
type AttachmentPickerConfig struct {
	TitleHTML         string
	Items             []MediaItem
	Page              int
	ReturnPage        int
	PerPage           int
	SelectItemCB      func(item MediaItem) string
	PageCB            func(nextPage int) string
	JumpFirstCB       func(fromPage int) string
	DownloadAllCB     func(effectivePage int) string
	RefreshCB         func(effectivePage int) string
	BackCB            string
	BackLabel         string
	SecondaryBackCB   string
	SecondaryBackText string
}

// BuildAttachmentPicker renders the 4-zone picker HTML text and inline keyboard markup,
// along with the clamped effective page number.
func BuildAttachmentPicker(ui *config.UIConfig, cfg AttachmentPickerConfig) (string, *models.InlineKeyboardMarkup, int) {
	perPage := cfg.PerPage
	if perPage < 1 {
		perPage = 8
	}

	total := len(cfg.Items)
	totalPages := 1
	if total > 0 {
		totalPages = (total + perPage - 1) / perPage
	}

	page := cfg.Page
	if page < 1 {
		page = 1
	}
	if page > totalPages {
		page = totalPages
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s — Page %d\n", cfg.TitleHTML, page)
	if total == 0 {
		b.WriteString("\n<i>No attachments or inline images found.</i>")
	} else {
		attCount := 0
		imgCount := 0
		for _, it := range cfg.Items {
			if it.Kind == MediaKindInlineImage {
				imgCount++
			} else {
				attCount++
			}
		}
		var counts []string
		if attCount == 1 {
			counts = append(counts, "1 attachment")
		} else if attCount > 1 {
			counts = append(counts, fmt.Sprintf("%d attachments", attCount))
		}
		if imgCount == 1 {
			counts = append(counts, "1 inline image")
		} else if imgCount > 1 {
			counts = append(counts, fmt.Sprintf("%d inline images", imgCount))
		}
		fmt.Fprintf(&b, "<i>Select an item below to send it to chat (%s):</i>", strings.Join(counts, ", "))
	}

	var rows [][]models.InlineKeyboardButton

	// Zone 1: Paginated file & inline image buttons (1 per row)
	var pageSlice []MediaItem
	if total > 0 {
		start := (page - 1) * perPage
		end := min(start+perPage, total)
		pageSlice = cfg.Items[start:end]
		for _, item := range pageSlice {
			cb := CallbackNoop
			if cfg.SelectItemCB != nil {
				cb = cfg.SelectItemCB(item)
			}
			rows = append(rows, []models.InlineKeyboardButton{
				{
					Text:         FormatMediaButtonLabel(item),
					CallbackData: cb,
				},
			})
		}
	}

	// Zone 2: Paginator row
	hasMore := page < totalPages
	if navRow := BuildPaginatorRowWithReturn(page, cfg.ReturnPage, hasMore, false, cfg.PageCB, cfg.JumpFirstCB); len(navRow) > 0 {
		rows = append(rows, navRow)
	}

	// Zone 3: Configurable Attachment List action grid (default: [["download_all"]])
	batchItems := BatchItemsForDownloadAll(cfg.Items, page, perPage)
	catalog := map[string]ButtonResolver{
		config.ActionDownloadAll: func() *models.InlineKeyboardButton {
			if len(batchItems) <= 1 || cfg.DownloadAllCB == nil {
				return nil
			}
			label := fmt.Sprintf("📥 Download All (%d)", len(batchItems))
			if total > maxBatchDownloadItems {
				label = fmt.Sprintf("📥 Download Batch (%d)", len(batchItems))
			}
			return &models.InlineKeyboardButton{
				Text:         label,
				CallbackData: cfg.DownloadAllCB(page),
			}
		},
	}
	rows = append(rows, BuildActionGrid(ui, config.ScreenAttachmentList, ui.ScreenGrid(config.ScreenAttachmentList), catalog)...)

	// Zone 4: Standardized bottom navigation footer
	var footerRow []models.InlineKeyboardButton
	if cfg.RefreshCB != nil {
		footerRow = append(footerRow, models.InlineKeyboardButton{
			Text:         ui.Label(config.ScreenAttachmentList, config.LabelKeyRefresh, "Refresh •"),
			CallbackData: cfg.RefreshCB(page),
		})
	}
	if cfg.BackCB != "" {
		backText := cfg.BackLabel
		if backText == "" {
			backText = ui.Label(config.ScreenAttachmentList, config.LabelKeyBack, "« Back")
		}
		footerRow = append(footerRow, models.InlineKeyboardButton{
			Text:         backText,
			CallbackData: cfg.BackCB,
		})
	}
	if len(footerRow) > 0 {
		rows = append(rows, footerRow)
	}
	if cfg.SecondaryBackCB != "" && cfg.SecondaryBackText != "" {
		rows = append(rows, []models.InlineKeyboardButton{
			{
				Text:         cfg.SecondaryBackText,
				CallbackData: cfg.SecondaryBackCB,
			},
		})
	}

	return b.String(), &models.InlineKeyboardMarkup{InlineKeyboard: rows}, page
}

// BatchItemsForDownloadAll returns the bounded slice of MediaItems to send on "Download All":
// all items when len(items) <= maxBatchDownloadItems, or up to maxBatchDownloadItems starting at page.
func BatchItemsForDownloadAll(items []MediaItem, page, perPage int) []MediaItem {
	if len(items) == 0 {
		return nil
	}
	if len(items) <= maxBatchDownloadItems {
		return items
	}
	if perPage < 1 {
		perPage = 8
	}
	totalPages := (len(items) + perPage - 1) / perPage
	if page < 1 {
		page = 1
	}
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * perPage
	end := min(start+min(perPage, maxBatchDownloadItems), len(items))
	return items[start:end]
}

// MediaCloseKeyboard builds the stateless "[ 🗑 Close ]" inline keyboard attached to sent media messages.
func MediaCloseKeyboard(ui *config.UIConfig) *models.InlineKeyboardMarkup {
	return &models.InlineKeyboardMarkup{
		InlineKeyboard: [][]models.InlineKeyboardButton{
			{
				{
					Text:         ui.Label(config.ScreenAttachmentList, config.LabelKeyClose, "🗑 Close"),
					CallbackData: CallbackMediaClose,
				},
			},
		},
	}
}

// FormatMediaCaption builds a safe Telegram HTML media caption (<= 1024 runes).
func FormatMediaCaption(icon, displayName, contextLabel string) string {
	name := strings.TrimSpace(displayName)
	if name == "" {
		name = "File"
	}
	ctxPart := strings.TrimSpace(contextLabel)
	maxNameRunes := maxMediaCaptionRunes - utf8.RuneCountInString(ctxPart) - 24
	if maxNameRunes < 32 {
		maxNameRunes = 32
	}
	if utf8.RuneCountInString(name) > maxNameRunes {
		r := []rune(name)
		name = string(r[:maxNameRunes-1]) + "…"
	}
	if icon == "" {
		icon = "📎"
	}
	if ctxPart != "" {
		return fmt.Sprintf("%s <b>%s</b> — %s", icon, stdhtml.EscapeString(name), stdhtml.EscapeString(ctxPart))
	}
	return fmt.Sprintf("%s <b>%s</b>", icon, stdhtml.EscapeString(name))
}

// SendDownloadedFile sends a downloaded SupportCenter file or image to chatID with a "[ 🗑 Close ]" button,
// using SendPhoto for compatible raster images <= 10 MB (with automatic fallback to SendDocument) and
// SendDocument for all other files <= 50 MB.
func SendDownloadedFile(
	ctx context.Context,
	b *tgbot.Bot,
	chatID int64,
	ui *config.UIConfig,
	caption string,
	file *sdp.DownloadedFile,
	logger *slog.Logger,
) error {
	if file == nil || len(file.Data) == 0 {
		return errors.New("bot: downloaded file is empty")
	}

	kb := MediaCloseKeyboard(ui)

	if file.IsPhotoCompatible() {
		_, _ = b.SendChatAction(ctx, &tgbot.SendChatActionParams{
			ChatID: chatID,
			Action: models.ChatActionUploadPhoto,
		})
		_, err := b.SendPhoto(ctx, &tgbot.SendPhotoParams{
			ChatID:      chatID,
			Photo:       &models.InputFileUpload{Filename: file.Filename, Data: bytes.NewReader(file.Data)},
			Caption:     caption,
			ParseMode:   models.ParseModeHTML,
			ReplyMarkup: kb,
		})
		if err == nil {
			return nil
		}
		if logger != nil {
			logger.Warn("SendPhoto rejected by Telegram; falling back to SendDocument", "filename", file.Filename, "err", err)
		}
	}

	_, _ = b.SendChatAction(ctx, &tgbot.SendChatActionParams{
		ChatID: chatID,
		Action: models.ChatActionUploadDocument,
	})
	_, err := b.SendDocument(ctx, &tgbot.SendDocumentParams{
		ChatID:      chatID,
		Document:    &models.InputFileUpload{Filename: file.Filename, Data: bytes.NewReader(file.Data)},
		Caption:     caption,
		ParseMode:   models.ParseModeHTML,
		ReplyMarkup: kb,
	})
	return err
}

// HandleMediaDownloadError reports download failures cleanly without wiping the active SPA picker screen:
// auth errors delegate to handleSDPErr, while size-limit and transient failures post a dismissible notice.
func HandleMediaDownloadError(
	ctx context.Context,
	b *tgbot.Bot,
	chatID int64,
	ui *config.UIConfig,
	itemName string,
	webURL string,
	err error,
	handleSDPErr func(ctx context.Context, err error),
	logger *slog.Logger,
) {
	if sdp.IsAuthError(err) {
		if handleSDPErr != nil {
			handleSDPErr(ctx, err)
		}
		return
	}

	if logger != nil {
		logger.Warn("media download failed", "item", itemName, "err", err)
	}

	escapedName := stdhtml.EscapeString(strings.TrimSpace(itemName))
	if escapedName == "" {
		escapedName = "file"
	}

	var text string
	if errors.Is(err, sdp.ErrFileTooLarge) {
		if webURL != "" {
			text = fmt.Sprintf(
				"⚠️ <b>%s</b> exceeds Telegram's 50 MB bot limit.\n<i>Please <a href=\"%s\">open the ticket in SupportCenter</a> to download it.</i>",
				escapedName,
				stdhtml.EscapeString(webURL),
			)
		} else {
			text = fmt.Sprintf("⚠️ <b>%s</b> exceeds Telegram's 50 MB bot limit.", escapedName)
		}
	} else {
		text = fmt.Sprintf("⚠️ Failed to download <b>%s</b> from SupportCenter Plus.", escapedName)
	}

	_, _ = b.SendMessage(ctx, &tgbot.SendMessageParams{
		ChatID:    chatID,
		ParseMode: models.ParseModeHTML,
		Text:      text,
		LinkPreviewOptions: &models.LinkPreviewOptions{
			IsDisabled: tgbot.True(),
		},
		ReplyMarkup: MediaCloseKeyboard(ui),
	})
}

// MediaDownloader fetches the binary payload for a single MediaItem using the technician's token.
type MediaDownloader func(ctx context.Context, item MediaItem) (*sdp.DownloadedFile, error)

// DeliverMediaItems downloads and sends each item in items via SendDownloadedFile, reporting
// individual download errors cleanly and stopping immediately if an SDP auth error occurs.
func DeliverMediaItems(
	ctx context.Context,
	ac *ActionContext,
	ui *config.UIConfig,
	items []MediaItem,
	contextLabel string,
	webURL string,
	download MediaDownloader,
	logger *slog.Logger,
) {
	for _, item := range items {
		label := MediaItemShortName(item)
		file, err := download(ctx, item)
		if err != nil {
			HandleMediaDownloadError(
				ctx,
				ac.Bot,
				ac.ChatID,
				ui,
				label,
				webURL,
				err,
				ac.HandleSDPErr,
				logger,
			)
			if sdp.IsAuthError(err) {
				return
			}
			continue
		}

		var icon, display string
		if item.Kind == MediaKindInlineImage {
			icon = "🖼"
			display = label
		} else {
			icon = attachmentEmoji(file.Filename, file.ContentType)
			display = file.Filename
		}
		caption := FormatMediaCaption(icon, display, contextLabel)
		if err := SendDownloadedFile(ctx, ac.Bot, ac.ChatID, ui, caption, file, logger); err != nil && logger != nil {
			logger.Error("failed to send downloaded media to telegram", "context", contextLabel, "filename", file.Filename, "err", err)
		}
	}
}

func findAttachmentByID(atts []sdpapi.Attachment, id string) (sdpapi.Attachment, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return sdpapi.Attachment{}, false
	}
	for _, a := range atts {
		if strings.TrimSpace(a.ID) == id {
			return a, true
		}
	}
	return sdpapi.Attachment{}, false
}

func findInlineImageByIndex(imgs []format.InlineImage, index int) (format.InlineImage, bool) {
	for _, img := range imgs {
		if img.Index == index {
			return img, true
		}
	}
	return format.InlineImage{}, false
}
