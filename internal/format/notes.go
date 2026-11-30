package format

import (
	"fmt"
	stdhtml "html"
	"strings"
	"time"
	"unicode/utf8"

	botsdp "github.com/s2gamb/bot-go/internal/sdp"
)

// TimelineEntryBadge returns the display emoji and human-readable kind label for a timeline entry.
func TimelineEntryBadge(e botsdp.TimelineEntry) (emoji, kindLabel string) {
	if e.Kind == botsdp.TimelineKindNote {
		if e.Public {
			return "🌐", "Public Note"
		}
		return "🔒", "Private Note"
	}
	switch strings.ToLower(strings.TrimSpace(e.Type)) {
	case "reply", "request_reply":
		return "📧", "Reply"
	case "conversation":
		return "📩", "Email"
	default:
		return "📨", "Notification"
	}
}

// TimelineButtonLabel formats a single-line 128-rune inline keyboard button label for a timeline entry.
func TimelineButtonLabel(e botsdp.TimelineEntry) string {
	emoji, kindLabel := TimelineEntryBadge(e)

	var parts []string
	if ts := compactTimelineTime(e.TimeDisplay, e.TimeMillis); ts != "" {
		parts = append(parts, ts)
	}
	if author := strings.Join(strings.Fields(strings.TrimSpace(e.Author)), " "); author != "" {
		parts = append(parts, author)
	}

	head := emoji
	if e.HasAttachments {
		head += " 📎"
	}
	if len(parts) > 0 {
		head += " " + strings.Join(parts, " · ")
	} else {
		head += " " + kindLabel
	}

	snippet := timelinePreviewSnippet(e)
	if snippet != "" {
		head += ": " + snippet
	} else if e.Kind == botsdp.TimelineKindNote && len(parts) == 0 && e.ID != "" {
		head += " #" + e.ID
	}

	runeLen := utf8.RuneCountInString(head)
	if runeLen < maxButtonLabelRunes {
		return head + strings.Repeat(" ", maxButtonLabelRunes-runeLen-1) + "."
	}
	if runeLen == maxButtonLabelRunes {
		return head
	}
	runes := []rune(head)
	return string(runes[:maxButtonLabelRunes-1]) + "…"
}

// FormatTimelineHeader builds the Telegram HTML header for the unified Conversation timeline screen.
func FormatTimelineHeader(ticketID string, page, shown, total int, capped bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "💬 <b>Conversation for Ticket #%s</b> — Page %d\n", stdhtml.EscapeString(ticketID), page)
	if total == 0 {
		b.WriteString("\n<i>No notes or conversations yet.</i>")
		return b.String()
	}
	if capped {
		fmt.Fprintf(&b, "<i>Select a message below to view details (%d of %d shown; capped at latest 300 per source):</i>", shown, total)
	} else {
		fmt.Fprintf(&b, "<i>Select a message below to view details (%d of %d shown):</i>", shown, total)
	}
	return b.String()
}

// FormatTimelineDetail renders a single note or conversation entry in Telegram HTML (strictly <= 4096 runes).
func FormatTimelineDetail(ticketID string, detail *botsdp.TimelineDetail, sdpBaseURL string) string {
	if detail == nil {
		return "<i>Entry data unavailable.</i>"
	}
	e := detail.Entry
	emoji, kindLabel := TimelineEntryBadge(e)

	var meta strings.Builder
	if e.ID != "" {
		fmt.Fprintf(&meta, "%s <b>%s #%s</b> (Ticket #%s)\n\n",
			emoji,
			stdhtml.EscapeString(kindLabel),
			stdhtml.EscapeString(e.ID),
			stdhtml.EscapeString(ticketID),
		)
	} else {
		fmt.Fprintf(&meta, "%s <b>%s</b> (Ticket #%s)\n\n",
			emoji,
			stdhtml.EscapeString(kindLabel),
			stdhtml.EscapeString(ticketID),
		)
	}

	if author := strings.TrimSpace(e.Author); author != "" {
		writeField(&meta, "From", author)
	}
	if ts := strings.TrimSpace(e.TimeDisplay); ts != "" {
		writeField(&meta, "Time", ts)
	}
	if e.Kind == botsdp.TimelineKindNote {
		if e.Public {
			writeField(&meta, "Visibility", "🌐 Public (visible to requester)")
		} else {
			writeField(&meta, "Visibility", "🔒 Private (internal)")
		}
	} else {
		if subj := strings.TrimSpace(e.Subject); subj != "" {
			writeField(&meta, "Subject", subj)
		}
		if len(detail.To) > 0 {
			writeField(&meta, "To", strings.Join(detail.To, ", "))
		}
		if len(detail.CC) > 0 {
			writeField(&meta, "CC", strings.Join(detail.CC, ", "))
		}
	}

	inlineImgs := DeduplicateInlineImages(detail.Attachments, ExtractInlineImages(detail.BodyHTML, sdpBaseURL))
	if filesSummary := FormatMediaSummary(detail.Attachments, inlineImgs); filesSummary != "" {
		writeField(&meta, "Files", filesSummary)
	}

	meta.WriteString("\n<b>Message:</b>\n")
	metaStr := meta.String()

	descBudget := min(maxDetailDescRunes, telegramMaxRunes-utf8.RuneCountInString(metaStr)-32)
	if descBudget < 64 {
		descBudget = 64
	}

	var body string
	if strings.TrimSpace(detail.BodyHTML) != "" {
		body, _ = SanitizeHTMLWithImages(detail.BodyHTML, descBudget, sdpBaseURL)
	}
	if body == "" {
		body = "<i>No message body.</i>"
	}

	result := metaStr + body
	if utf8.RuneCountInString(result) > telegramMaxRunes && strings.TrimSpace(detail.BodyHTML) != "" {
		tighter := descBudget - (utf8.RuneCountInString(result) - telegramMaxRunes) - 32
		if tighter < 64 {
			tighter = 64
		}
		body, _ = SanitizeHTMLWithImages(detail.BodyHTML, tighter, sdpBaseURL)
		result = metaStr + body
	}
	return result
}

// FormatNotePrompt builds the Telegram HTML prompt for entering a new note.
func FormatNotePrompt(ticketID string, public bool, validationErr string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "➕ <b>Add Note — Ticket #%s</b>\n\n", stdhtml.EscapeString(ticketID))
	if validationErr != "" {
		fmt.Fprintf(&b, "%s\n\n", stdhtml.EscapeString(validationErr))
	}
	if public {
		b.WriteString("<b>Visibility:</b> 🌐 Public (visible to requester)\n\n")
	} else {
		b.WriteString("<b>Visibility:</b> 🔒 Private (internal only)\n\n")
	}
	b.WriteString("Send the note text as a message below.\n")
	b.WriteString("<i>Use the button below to switch visibility, or click Cancel / send /cancel to abort.</i>")
	return b.String()
}

// FormatReplyPrompt builds the Telegram HTML prompt for entering a reply to the requester.
func FormatReplyPrompt(ticketID, subject string, to, cc []string, draft, validationErr string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "📧 <b>Reply — Ticket #%s</b>\n\n", stdhtml.EscapeString(ticketID))
	if validationErr != "" {
		fmt.Fprintf(&b, "%s\n\n", stdhtml.EscapeString(validationErr))
	}
	if len(to) > 0 {
		writeField(&b, "To", strings.Join(to, ", "))
	}
	if len(cc) > 0 {
		writeField(&b, "CC", strings.Join(cc, ", "))
	}
	if strings.TrimSpace(subject) != "" {
		writeField(&b, "Subject", subject)
	}
	if strings.TrimSpace(draft) != "" {
		b.WriteString("\n<b>Current draft:</b>\n")
		preview := draft
		if utf8.RuneCountInString(preview) > 500 {
			r := []rune(preview)
			preview = string(r[:499]) + "…"
		}
		b.WriteString(stdhtml.EscapeString(preview))
		b.WriteString("\n")
	}
	b.WriteString("\nSend your reply text as a message below.\n")
	b.WriteString("<i>Click Cancel or send /cancel to abort.</i>")
	return b.String()
}

// FormatReplyPreview builds the Telegram HTML confirmation screen before sending an email reply.
func FormatReplyPreview(ticketID, subject string, to, cc []string, text string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "📧 <b>Confirm Reply — Ticket #%s</b>\n\n", stdhtml.EscapeString(ticketID))
	if len(to) > 0 {
		writeField(&b, "To", strings.Join(to, ", "))
	}
	if len(cc) > 0 {
		writeField(&b, "CC", strings.Join(cc, ", "))
	}
	if strings.TrimSpace(subject) != "" {
		writeField(&b, "Subject", subject)
	}
	b.WriteString("\n<b>Message:</b>\n")

	metaLen := utf8.RuneCountInString(b.String())
	maxBody := telegramMaxRunes - metaLen - 96
	if maxBody < 128 {
		maxBody = 128
	}
	body := strings.TrimSpace(text)
	if utf8.RuneCountInString(body) > maxBody {
		r := []rune(body)
		body = string(r[:maxBody-1]) + "…"
	}
	b.WriteString(stdhtml.EscapeString(body))
	b.WriteString("\n\n<i>This will email the recipients above.</i>")
	return b.String()
}

func timelinePreviewSnippet(e botsdp.TimelineEntry) string {
	if strings.TrimSpace(e.PreviewHTML) != "" {
		plain := SanitizeAndTruncateHTML(e.PreviewHTML, 80)
		plain = stripSimpleHTMLTags(plain)
		plain = strings.Join(strings.Fields(plain), " ")
		if plain != "" {
			return plain
		}
	}
	if subj := strings.Join(strings.Fields(strings.TrimSpace(e.Subject)), " "); subj != "" {
		return subj
	}
	return ""
}

func stripSimpleHTMLTags(s string) string {
	var b strings.Builder
	inTag := false
	for _, r := range s {
		switch r {
		case '<':
			inTag = true
		case '>':
			inTag = false
		default:
			if !inTag {
				b.WriteRune(r)
			}
		}
	}
	return stdhtml.UnescapeString(b.String())
}

func compactTimelineTime(display string, millis int64) string {
	display = strings.TrimSpace(display)
	if display != "" {
		// Shorten common "30/11/2026 17:18" or "Nov 30, 2026 05:18 PM" nicely without losing date/time.
		if utf8.RuneCountInString(display) <= 17 {
			return display
		}
		r := []rune(display)
		return string(r[:16])
	}
	if millis > 0 {
		return time.UnixMilli(millis).UTC().Format("02/01 15:04")
	}
	return ""
}
