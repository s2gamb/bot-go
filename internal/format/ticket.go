package format

import (
	"fmt"
	stdhtml "html"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	botsdp "github.com/s2gamb/bot-go/internal/sdp"
	"github.com/s2gamb/bot-go/pkg/sdp"
)

const (
	maxButtonLabelRunes = 128
	maxExtraFieldRunes  = 400
	maxMetaRunes        = 3600
	maxDetailDescRunes  = 2600
	telegramMaxRunes    = 4096
)

// TemplateField defines a template-specific request field to render on the ticket detail view.
type TemplateField struct {
	Field string
	Label string
}

// Formatter renders tickets and tasks using configured instance statuses and template field mappings.
type Formatter struct {
	statuses       *botsdp.StatusRegistry
	templateFields map[string][]TemplateField
	sdpBaseURL     string
}

// NewFormatter creates a Formatter backed by the given StatusRegistry and per-template extra field definitions.
func NewFormatter(statuses *botsdp.StatusRegistry, templateFields map[string][]TemplateField) *Formatter {
	return &Formatter{
		statuses:       statuses,
		templateFields: templateFields,
	}
}

// WithBaseURL returns a shallow copy of Formatter configured with sdpBaseURL so inline <img>
// host matching aligns with SupportCenter download rules.
func (f *Formatter) WithBaseURL(sdpBaseURL string) *Formatter {
	if f == nil {
		return &Formatter{sdpBaseURL: strings.TrimSpace(sdpBaseURL)}
	}
	cp := *f
	cp.sdpBaseURL = strings.TrimSpace(sdpBaseURL)
	return &cp
}

// TicketStatusEmoji returns the configured emoji for a ticket status name.
func (f *Formatter) TicketStatusEmoji(statusName string) string {
	if f == nil {
		return botsdp.DefaultStatusEmoji
	}
	return f.statuses.TicketEmoji(statusName)
}

// TaskStatusEmoji returns the configured emoji for a task status name.
func (f *Formatter) TaskStatusEmoji(statusName string) string {
	if f == nil {
		return botsdp.DefaultStatusEmoji
	}
	return f.statuses.TaskEmoji(statusName)
}

// TicketButtonLabel produces a concise single-line label for a ticket inline button.
func (f *Formatter) TicketButtonLabel(req sdp.DefaultRequest) string {
	var statusName string
	if req.Status != nil {
		statusName = req.Status.Name
	}
	return f.TicketSummaryButtonLabel(req.ID, req.Subject, statusName)
}

// TicketSummaryButtonLabel produces a concise single-line inline button label from slim ticket fields.
func (f *Formatter) TicketSummaryButtonLabel(id, subject, statusName string) string {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		subject = "(no subject)"
	}
	subject = strings.Join(strings.Fields(subject), " ")

	emoji := f.TicketStatusEmoji(statusName)
	var prefix string
	if emoji != "" {
		prefix = fmt.Sprintf("#%s %s ", id, emoji)
	} else {
		prefix = fmt.Sprintf("#%s ", id)
	}

	full := prefix + subject
	runeLen := utf8.RuneCountInString(full)
	if runeLen < maxButtonLabelRunes {
		return full + strings.Repeat(" ", maxButtonLabelRunes-runeLen-1) + "."
	}
	if runeLen == maxButtonLabelRunes {
		return full
	}

	runes := []rune(full)
	return string(runes[:maxButtonLabelRunes-1]) + "…"
}

// TicketDetail renders a single ticket's metadata, template-specific fields (if configured),
// and sanitized description in Telegram HTML.
func (f *Formatter) TicketDetail(req *sdp.DefaultRequest, webURL string) string {
	var extraFields []TemplateField
	var baseURL string
	if f != nil {
		baseURL = f.sdpBaseURL
		if req != nil && req.Template != nil && len(f.templateFields) > 0 {
			extraFields = f.templateFields[strings.TrimSpace(req.Template.ID)]
		}
	}
	if baseURL == "" && webURL != "" {
		baseURL = extractOrigin(webURL)
	}
	return formatTicketDetailWithBaseURL(req, webURL, baseURL, extraFields...)
}

// FormatButtonLabel produces a single-line ticket button label with default status emoji fallback.
func FormatButtonLabel(req sdp.DefaultRequest) string {
	return (*Formatter)(nil).TicketButtonLabel(req)
}

// FormatListHeader builds the Telegram HTML message text for the ticket list screen.
func FormatListHeader(filterLabel string, page int, count int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "📋 <b>%s</b> — Page %d\n", stdhtml.EscapeString(filterLabel), page)
	if count == 0 {
		b.WriteString("\n<i>No tickets found matching this filter.</i>")
	} else {
		fmt.Fprintf(&b, "<i>Select a ticket below to view details (%d shown):</i>", count)
	}
	return b.String()
}

// FormatTicketDetail renders a single ticket's metadata, optional extra fields, and sanitized description in Telegram HTML.
func FormatTicketDetail(req *sdp.DefaultRequest, webURL string, extraFields ...TemplateField) string {
	return formatTicketDetailWithBaseURL(req, webURL, extractOrigin(webURL), extraFields...)
}

func formatTicketDetailWithBaseURL(req *sdp.DefaultRequest, webURL, sdpBaseURL string, extraFields ...TemplateField) string {
	if req == nil {
		return "<i>Ticket data unavailable.</i>"
	}

	subject := strings.TrimSpace(req.Subject)
	if subject == "" {
		subject = "(no subject)"
	}

	var meta strings.Builder
	if webURL != "" {
		fmt.Fprintf(&meta, "🎫 <a href=\"%s\"><b>#%s</b></a> — <b>%s</b>\n",
			stdhtml.EscapeString(webURL),
			stdhtml.EscapeString(req.ID),
			stdhtml.EscapeString(subject),
		)
	} else {
		fmt.Fprintf(&meta, "🎫 <b>#%s — %s</b>\n",
			stdhtml.EscapeString(req.ID),
			stdhtml.EscapeString(subject),
		)
	}

	meta.WriteString("\n")
	writeField(&meta, "Status", formatStatus(req))
	writeField(&meta, "Priority", formatRef(req.Priority, "—"))
	writeField(&meta, "Group", formatRef(req.Group, "Unassigned"))
	writeField(&meta, "Technician", formatUserRef(req.Technician, "Unassigned"))
	writeField(&meta, "Requester", formatUserRef(req.Requester, "—"))
	writeField(&meta, "Created", formatSDPTime(req.CreatedTime))
	if req.DueByTime != nil {
		writeField(&meta, "Due By", formatSDPTime(req.DueByTime))
	}
	for _, ef := range extraFields {
		val := extractRequestField(req, ef.Field)
		if val == "" {
			continue
		}
		if utf8.RuneCountInString(val) > maxExtraFieldRunes {
			runes := []rune(val)
			val = string(runes[:maxExtraFieldRunes-1]) + "…"
		}
		label := strings.TrimSpace(ef.Label)
		if label == "" {
			label = strings.TrimSpace(ef.Field)
		}
		if utf8.RuneCountInString(meta.String())+utf8.RuneCountInString(label)+utf8.RuneCountInString(val)+16 > maxMetaRunes {
			break
		}
		writeField(&meta, label, val)
	}

	var rawDescHTML string
	if req.Description != nil && strings.TrimSpace(*req.Description) != "" {
		rawDescHTML = *req.Description
	} else if strings.TrimSpace(req.ShortDescription) != "" {
		rawDescHTML = req.ShortDescription
	}

	inlineImgs := DeduplicateInlineImages(req.Attachments, ExtractInlineImages(rawDescHTML, sdpBaseURL))
	if filesSummary := FormatMediaSummary(req.Attachments, inlineImgs); filesSummary != "" {
		writeField(&meta, "Files", filesSummary)
	}

	meta.WriteString("\n<b>Description:</b>\n")
	metaStr := meta.String()

	descBudget := min(maxDetailDescRunes, telegramMaxRunes-utf8.RuneCountInString(metaStr)-32)
	if descBudget < 64 {
		descBudget = 64
	}

	var desc string
	if rawDescHTML != "" {
		desc, _ = SanitizeHTMLWithImages(rawDescHTML, descBudget, sdpBaseURL)
	}
	if desc == "" {
		desc = "<i>No description provided.</i>"
	}

	result := metaStr + desc
	if utf8.RuneCountInString(result) > telegramMaxRunes && rawDescHTML != "" {
		tighter := descBudget - (utf8.RuneCountInString(result) - telegramMaxRunes) - 32
		if tighter < 64 {
			tighter = 64
		}
		desc, _ = SanitizeHTMLWithImages(rawDescHTML, tighter, sdpBaseURL)
		result = metaStr + desc
	}

	return result
}

// DeduplicateInlineImages filters out inline <img> entries whose normalized path already matches
// an explicit attachment's ContentURL so the same resource is not counted or listed twice.
func DeduplicateInlineImages(attachments []sdp.Attachment, inlineImages []InlineImage) []InlineImage {
	if len(inlineImages) == 0 || len(attachments) == 0 {
		return inlineImages
	}
	attPaths := make(map[string]struct{}, len(attachments))
	for _, a := range attachments {
		if p := normalizeURLPathKey(a.ContentURL); p != "" {
			attPaths[p] = struct{}{}
		}
	}
	if len(attPaths) == 0 {
		return inlineImages
	}
	out := make([]InlineImage, 0, len(inlineImages))
	for _, img := range inlineImages {
		if p := normalizeURLPathKey(img.Src); p != "" {
			if _, dup := attPaths[p]; dup {
				continue
			}
		}
		out = append(out, img)
	}
	return out
}

// FormatMediaSummary builds a concise single-line summary of attachments and inline images
// reusable across Ticket, Task, Conversation, and Resolution detail views.
func FormatMediaSummary(attachments []sdp.Attachment, inlineImages []InlineImage) string {
	var parts []string
	if n := len(attachments); n > 0 {
		names := make([]string, 0, min(n, 2))
		for i := 0; i < n && len(names) < 2; i++ {
			name := strings.TrimSpace(attachments[i].Name)
			if name == "" {
				name = fmt.Sprintf("file #%d", i+1)
			}
			if utf8.RuneCountInString(name) > 28 {
				r := []rune(name)
				name = string(r[:27]) + "…"
			}
			if n == 1 && attachments[i].Size != nil && strings.TrimSpace(attachments[i].Size.String()) != "" {
				name = fmt.Sprintf("%s (%s)", name, strings.TrimSpace(attachments[i].Size.String()))
			}
			names = append(names, name)
		}
		if n == 1 {
			parts = append(parts, names[0])
		} else if n > len(names) {
			parts = append(parts, fmt.Sprintf("%d attachments (%s, +%d more)", n, strings.Join(names, ", "), n-len(names)))
		} else {
			parts = append(parts, fmt.Sprintf("%d attachments (%s)", n, strings.Join(names, ", ")))
		}
	}
	if m := len(inlineImages); m > 0 {
		if m == 1 {
			parts = append(parts, "1 inline image")
		} else {
			parts = append(parts, fmt.Sprintf("%d inline images", m))
		}
	}
	return strings.Join(parts, ", ")
}

func extractOrigin(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func normalizeURLPathKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "data:") {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Path == "" {
		return ""
	}
	p := "/" + strings.TrimLeft(u.Path, "/")
	if u.RawQuery != "" {
		p += "?" + u.RawQuery
	}
	return p
}

func writeField(b *strings.Builder, label, value string) {
	if value == "" {
		return
	}
	fmt.Fprintf(b, "<b>%s:</b> %s\n", stdhtml.EscapeString(label), stdhtml.EscapeString(value))
}

func formatStatus(req *sdp.DefaultRequest) string {
	status := formatRef(getStatusRef(req.Status), "Unknown")
	if req.IsOverdue {
		return status + " (Overdue 🔥)"
	}
	return status
}

func getStatusRef(s *sdp.StatusRef) *sdp.Ref {
	if s == nil {
		return nil
	}
	return &s.Ref
}

func formatRef(r *sdp.Ref, fallback string) string {
	if r == nil || strings.TrimSpace(r.Name) == "" {
		return fallback
	}
	return strings.TrimSpace(r.Name)
}

func formatUserRef(u *sdp.UserRef, fallback string) string {
	if u == nil || strings.TrimSpace(u.Name) == "" {
		return fallback
	}
	name := strings.TrimSpace(u.Name)
	if u.IsVIPUser {
		name += " ⭐"
	}
	return name
}

func formatSDPTime(t *sdp.SDPTime) string {
	if s := formatOptionalSDPTime(t); s != "" {
		return s
	}
	return "—"
}

func formatOptionalSDPTime(t *sdp.SDPTime) string {
	if t == nil {
		return ""
	}
	if strings.TrimSpace(t.DisplayValue) != "" {
		return strings.TrimSpace(t.DisplayValue)
	}
	if ms, err := strconv.ParseInt(strings.TrimSpace(t.Value), 10, 64); err == nil && ms > 0 {
		return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04 UTC")
	}
	return ""
}

func extractRequestField(req *sdp.DefaultRequest, field string) string {
	field = strings.TrimSpace(field)
	if req == nil || field == "" {
		return ""
	}
	if req.UDFFields != nil {
		if val, ok := req.UDFFields[field]; ok {
			return formatDynamicValue(val)
		}
	}

	switch strings.ToLower(field) {
	case "template":
		if req.Template != nil {
			return strings.TrimSpace(req.Template.Name)
		}
	case "category":
		return formatRef(req.Category, "")
	case "subcategory":
		return formatRef(req.Subcategory, "")
	case "item":
		return formatRef(req.Item, "")
	case "site":
		return formatRef(req.Site, "")
	case "department":
		if req.Department != nil {
			return strings.TrimSpace(req.Department.Name)
		}
	case "maintenance":
		return formatRef(req.Maintenance, "")
	case "scheduled_start_time":
		return formatOptionalSDPTime(req.ScheduledStartTime)
	case "scheduled_end_time":
		return formatOptionalSDPTime(req.ScheduledEndTime)
	case "assigned_time":
		return formatOptionalSDPTime(req.AssignedTime)
	case "last_updated_time":
		return formatOptionalSDPTime(req.LastUpdatedTime)
	case "tags":
		return strings.Join(req.Tags, ", ")
	}
	return ""
}

func formatDynamicValue(v any) string {
	if v == nil {
		return ""
	}
	switch val := v.(type) {
	case string:
		return strings.TrimSpace(val)
	case bool:
		if val {
			return "Yes"
		}
		return "No"
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64)
	case int:
		return strconv.Itoa(val)
	case int64:
		return strconv.FormatInt(val, 10)
	case map[string]any:
		if dv, ok := val["display_value"].(string); ok && strings.TrimSpace(dv) != "" {
			return strings.TrimSpace(dv)
		}
		if name, ok := val["name"].(string); ok && strings.TrimSpace(name) != "" {
			return strings.TrimSpace(name)
		}
		if raw, ok := val["value"]; ok {
			if _, hasDV := val["display_value"]; hasDV {
				if rawStr, ok := raw.(string); ok {
					if ms, err := strconv.ParseInt(strings.TrimSpace(rawStr), 10, 64); err == nil && ms > 0 {
						return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04 UTC")
					}
				}
			}
			return formatDynamicValue(raw)
		}
		return ""
	case []any:
		parts := make([]string, 0, len(val))
		for _, item := range val {
			if s := formatDynamicValue(item); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	default:
		return strings.TrimSpace(fmt.Sprint(val))
	}
}
