package format

import (
	"fmt"
	stdhtml "html"
	"strings"
	"unicode/utf8"

	"github.com/s2gamb/bot-go/pkg/sdp"
)

// TaskButtonLabel produces a concise single-line label for a task inline button using configured task status emojis.
func (f *Formatter) TaskButtonLabel(task sdp.DefaultTask) string {
	title := strings.TrimSpace(task.Title)
	if title == "" {
		title = "(no title)"
	}
	title = strings.Join(strings.Fields(title), " ")

	var statusName string
	if task.Status != nil {
		statusName = task.Status.Name
	}
	emoji := f.TaskStatusEmoji(statusName)
	var full string
	if emoji != "" {
		full = fmt.Sprintf("#%s %s %s", task.ID, emoji, title)
	} else {
		full = fmt.Sprintf("#%s %s", task.ID, title)
	}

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

// TaskDetail renders a single task's metadata and sanitized description in Telegram HTML using configured task status emojis.
func (f *Formatter) TaskDetail(ticketID string, task *sdp.DefaultTask) string {
	if task == nil {
		return "<i>Task data unavailable.</i>"
	}

	title := strings.TrimSpace(task.Title)
	if title == "" {
		title = "(no title)"
	}

	var meta strings.Builder
	fmt.Fprintf(&meta, "✅ <b>Task #%s</b> (Ticket #%s)\n<b>%s</b>\n\n",
		stdhtml.EscapeString(task.ID),
		stdhtml.EscapeString(ticketID),
		stdhtml.EscapeString(title),
	)

	statusStr := formatRef(getStatusRef(task.Status), "Unknown")
	if task.IsCancelled {
		statusStr += " (Cancelled)"
	}
	var statusName string
	if task.Status != nil {
		statusName = task.Status.Name
	}
	statusValue := statusStr
	if emoji := f.TaskStatusEmoji(statusName); emoji != "" {
		statusValue = fmt.Sprintf("%s %s", emoji, statusStr)
	}
	writeField(&meta, "Status", statusValue)
	writeField(&meta, "Owner", formatUserRef(task.Owner, "Unassigned"))
	if task.Group != nil && strings.TrimSpace(task.Group.Name) != "" {
		writeField(&meta, "Group", formatRef(task.Group, ""))
	}
	if task.Priority != nil && strings.TrimSpace(task.Priority.Name) != "" {
		writeField(&meta, "Priority", formatRef(task.Priority, ""))
	}
	if task.TaskType != nil && strings.TrimSpace(task.TaskType.Name) != "" {
		writeField(&meta, "Type", formatRef(task.TaskType, ""))
	}
	if task.PercentComplete > 0 {
		writeField(&meta, "Progress", fmt.Sprintf("%d%%", task.PercentComplete))
	}
	if task.CreatedTime != nil {
		writeField(&meta, "Created", formatSDPTime(task.CreatedTime))
	}
	if task.ScheduledStartTime != nil {
		writeField(&meta, "Scheduled Start", formatSDPTime(task.ScheduledStartTime))
	}
	if task.ScheduledEndTime != nil {
		writeField(&meta, "Scheduled End", formatSDPTime(task.ScheduledEndTime))
	}
	if task.ActualStartTime != nil {
		writeField(&meta, "Actual Start", formatSDPTime(task.ActualStartTime))
	}
	if task.ActualEndTime != nil {
		writeField(&meta, "Actual End", formatSDPTime(task.ActualEndTime))
	}

	var baseURL string
	if f != nil {
		baseURL = f.sdpBaseURL
	}
	var rawDescHTML string
	if task.Description != nil && strings.TrimSpace(*task.Description) != "" {
		rawDescHTML = *task.Description
	}
	inlineImgs := DeduplicateInlineImages(task.Attachments, ExtractInlineImages(rawDescHTML, baseURL))
	if filesSummary := FormatMediaSummary(task.Attachments, inlineImgs); filesSummary != "" {
		writeField(&meta, "Files", filesSummary)
	}

	meta.WriteString("\n<b>Description:</b>\n")

	var desc string
	if rawDescHTML != "" {
		desc, _ = SanitizeHTMLWithImages(rawDescHTML, maxDetailDescRunes, baseURL)
	}
	if desc == "" {
		desc = "<i>No description provided.</i>"
	}

	result := meta.String() + desc
	if utf8.RuneCountInString(result) > telegramMaxRunes {
		budget := maxDetailDescRunes - (utf8.RuneCountInString(result) - telegramMaxRunes) - 100
		if budget < 200 {
			budget = 200
		}
		if rawDescHTML != "" {
			desc, _ = SanitizeHTMLWithImages(rawDescHTML, budget, baseURL)
		}
		result = meta.String() + desc
	}

	return result
}

// FormatTaskButtonLabel produces a single-line task button label with default status emoji fallback.
func FormatTaskButtonLabel(task sdp.DefaultTask) string {
	return (*Formatter)(nil).TaskButtonLabel(task)
}

// FormatTaskListHeader builds the Telegram HTML message text for a ticket's task list screen.
func FormatTaskListHeader(ticketID string, page int, count int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "✅ <b>Tasks for Ticket #%s</b> — Page %d\n", stdhtml.EscapeString(ticketID), page)
	if count == 0 {
		b.WriteString("\n<i>No tasks found for this ticket.</i>")
	} else {
		fmt.Fprintf(&b, "<i>Select a task below to view details (%d shown):</i>", count)
	}
	return b.String()
}

// FormatTaskDetail renders a single task's metadata and description with default status emoji fallback.
func FormatTaskDetail(ticketID string, task *sdp.DefaultTask) string {
	return (*Formatter)(nil).TaskDetail(ticketID, task)
}
