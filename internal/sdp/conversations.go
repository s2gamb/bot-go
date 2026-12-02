package sdp

import (
	"context"
	"errors"
	"fmt"
	stdhtml "html"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/s2gamb/bot-go/pkg/sdp"
)

// TimelineKind identifies whether a unified timeline entry comes from /notes or /conversations.
type TimelineKind byte

const (
	TimelineKindNote         TimelineKind = 'n'
	TimelineKindConversation TimelineKind = 'c'

	maxTimelineSourceRows = 300
	timelineFetchRowCount = 100
)

// TimelineEntry is a normalized summary row in a ticket's chronological Notes & Conversations timeline.
type TimelineEntry struct {
	Kind           TimelineKind
	ID             string
	Type           string // "note", "reply", "request_reply", "conversation", "notification", etc.
	TimeMillis     int64
	TimeDisplay    string
	Author         string
	Public         bool
	Subject        string
	PreviewHTML    string
	HasAttachments bool
	ContentURL     string
}

// TimelineListResult holds the merged, newest-first timeline entries and whether either source hit its cap.
type TimelineListResult struct {
	Entries []TimelineEntry
	Capped  bool
}

// TimelineDetail holds the full body, recipients, and attachments for a single note or conversation entry.
type TimelineDetail struct {
	Entry       TimelineEntry
	BodyHTML    string
	To          []string
	CC          []string
	Attachments []sdp.Attachment
}

// ListTimeline fetches notes and conversations in parallel using start_index pagination
// (up to maxTimelineSourceRows per source), deduplicates any note-typed conversations,
// and returns entries sorted newest-first.
func (s *Service) ListTimeline(ctx context.Context, userToken, ticketID string) (*TimelineListResult, error) {
	cli, err := s.ClientForToken(userToken)
	if err != nil {
		return nil, err
	}

	var (
		wg            sync.WaitGroup
		notes         []sdp.Note
		notesCapped   bool
		notesErr      error
		convs         []sdp.Conversation
		convsCapped   bool
		convsErr      error
	)

	wg.Add(2)
	go func() {
		defer wg.Done()
		notes, notesCapped, notesErr = listAllNotes(ctx, cli, ticketID)
	}()
	go func() {
		defer wg.Done()
		convs, convsCapped, convsErr = listAllConversations(ctx, cli, ticketID)
	}()
	wg.Wait()

	if notesErr != nil {
		return nil, notesErr
	}
	if convsErr != nil {
		return nil, convsErr
	}

	entries := make([]TimelineEntry, 0, len(notes)+len(convs))
	for _, n := range notes {
		if strings.TrimSpace(n.ID) == "" {
			continue
		}
		entries = append(entries, noteToTimelineEntry(n))
	}
	for _, c := range convs {
		if strings.TrimSpace(c.ID) == "" {
			continue
		}
		tLower := strings.ToLower(strings.TrimSpace(c.Type))
		if tLower == "note" || tLower == "notes" {
			// Some SDP builds echo notes inside /conversations; /notes is the canonical source.
			continue
		}
		entries = append(entries, conversationToTimelineEntry(c))
	}

	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].TimeMillis != entries[j].TimeMillis {
			return entries[i].TimeMillis > entries[j].TimeMillis
		}
		return compareIDsDesc(entries[i].ID, entries[j].ID)
	})

	return &TimelineListResult{
		Entries: entries,
		Capped:  notesCapped || convsCapped,
	}, nil
}

func listAllNotes(ctx context.Context, cli *sdp.Client, ticketID string) ([]sdp.Note, bool, error) {
	var (
		all        []sdp.Note
		startIndex = 1
		capped     bool
	)
	for len(all) < maxTimelineSourceRows {
		remaining := maxTimelineSourceRows - len(all)
		rowCount := min(timelineFetchRowCount, remaining)
		resp, err := cli.Requests.ListNotes(ctx, ticketID, &sdp.ListOptions{
			StartIndex: startIndex,
			RowCount:   rowCount,
		})
		if err != nil {
			return nil, false, err
		}
		if len(resp.Notes) == 0 {
			break
		}
		all = append(all, resp.Notes...)
		if !resp.ListInfo.HasMoreRows {
			break
		}
		startIndex += len(resp.Notes)
		if len(all) >= maxTimelineSourceRows {
			capped = true
			break
		}
	}
	return all, capped, nil
}

func listAllConversations(ctx context.Context, cli *sdp.Client, ticketID string) ([]sdp.Conversation, bool, error) {
	var (
		all        []sdp.Conversation
		startIndex = 1
		capped     bool
	)
	for len(all) < maxTimelineSourceRows {
		remaining := maxTimelineSourceRows - len(all)
		rowCount := min(timelineFetchRowCount, remaining)
		resp, err := cli.Requests.ListConversations(ctx, ticketID, &sdp.ListOptions{
			StartIndex: startIndex,
			RowCount:   rowCount,
		})
		if err != nil {
			return nil, false, err
		}
		if len(resp.Conversations) == 0 {
			break
		}
		all = append(all, resp.Conversations...)
		if !resp.ListInfo.HasMoreRows {
			break
		}
		startIndex += len(resp.Conversations)
		if len(all) >= maxTimelineSourceRows {
			capped = true
			break
		}
	}
	return all, capped, nil
}

// GetTimelineDetail loads the full body, recipients, and attachments for a single note or conversation.
func (s *Service) GetTimelineDetail(
	ctx context.Context,
	userToken string,
	ticketID string,
	kind TimelineKind,
	entryID string,
	knownContentURL string,
) (*TimelineDetail, error) {
	cli, err := s.ClientForToken(userToken)
	if err != nil {
		return nil, err
	}

	switch kind {
	case TimelineKindNote:
		note, err := cli.Requests.GetNote(ctx, ticketID, entryID)
		if err != nil {
			return nil, err
		}
		entry := noteToTimelineEntry(*note)
		var body string
		if note.Description != nil {
			body = *note.Description
		}
		return &TimelineDetail{
			Entry:       entry,
			BodyHTML:    body,
			Attachments: note.Attachments,
		}, nil

	case TimelineKindConversation:
		// 1. Prefer cached content_url when available, or construct the canonical /notifications/{id}
		// endpoint directly so opening conversations works statelessly even after TimelineCache expires.
		candidateURL := strings.TrimSpace(knownContentURL)
		if candidateURL == "" {
			candidateURL = fmt.Sprintf("/api/v3/requests/%s/notifications/%s", url.PathEscape(ticketID), url.PathEscape(entryID))
		}
		if safeURL, err := s.resolveSafeDownloadURL(candidateURL); err == nil {
			content, err := cli.Requests.GetConversationContent(ctx, safeURL)
			if err == nil && (content.Notification != nil || content.Conversation != nil) {
				return buildConversationDetailFromContent(entryID, candidateURL, content), nil
			}
			if err != nil && IsAuthError(err) {
				return nil, err
			}
		}

		// 2. Fallback to GET /conversations/{id} for SDP builds that serve entries directly there.
		conv, err := cli.Requests.GetConversation(ctx, ticketID, entryID)
		if err != nil {
			return nil, err
		}
		if (conv.Description == nil || strings.TrimSpace(*conv.Description) == "") &&
			conv.Notification == nil &&
			strings.TrimSpace(conv.ContentURL) != "" {
			if safeURL, urlErr := s.resolveSafeDownloadURL(conv.ContentURL); urlErr == nil {
				if content, cErr := cli.Requests.GetConversationContent(ctx, safeURL); cErr == nil && (content.Notification != nil || content.Conversation != nil) {
					detail := buildConversationDetailFromContent(entryID, conv.ContentURL, content)
					mergeConversationFallback(detail, conv)
					return detail, nil
				}
			}
		}
		return buildConversationDetail(conv), nil

	default:
		return nil, fmt.Errorf("sdp: unknown timeline kind %q", kind)
	}
}

// AddNote creates a private or public note on a request using the technician's own authtoken.
func (s *Service) AddNote(
	ctx context.Context,
	userToken string,
	ticketID string,
	plainText string,
	public bool,
) (*sdp.Note, error) {
	cli, err := s.ClientForToken(userToken)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"description":       PlainTextToHTML(plainText),
		"show_to_requester": public,
	}
	return cli.Requests.AddNote(ctx, ticketID, payload)
}

// ReplyToRequester sends an email reply on a request via POST /api/v3/requests/{id}/notifications
// with type "reply" using the technician's own authtoken.
func (s *Service) ReplyToRequester(
	ctx context.Context,
	userToken string,
	ticketID string,
	subject string,
	plainText string,
	toEmails []string,
	ccEmails []string,
) (*sdp.Notification, error) {
	toObjs := buildEmailRefList(toEmails)
	if len(toObjs) == 0 {
		return nil, errors.New("sdp: at least one recipient email is required")
	}

	cli, err := s.ClientForToken(userToken)
	if err != nil {
		return nil, err
	}

	payload := map[string]any{
		"subject":     strings.TrimSpace(subject),
		"description": PlainTextToHTML(plainText),
		"to":          toObjs,
		"type":        "reply",
	}
	if ccObjs := buildEmailRefList(ccEmails); len(ccObjs) > 0 {
		payload["cc"] = ccObjs
	}

	return cli.Requests.SendNotification(ctx, ticketID, payload)
}

// FormatReplySubject formats a SupportCenter mail-threading reply subject using delimiter
// (e.g. "^@" -> "Re: [Request ID :^@619^@] : Subject", default "##").
func FormatReplySubject(ticketID, subject, delimiter string) string {
	id := strings.TrimSpace(ticketID)
	subj := strings.TrimSpace(subject)
	delim := strings.TrimSpace(delimiter)
	if delim == "" {
		delim = "##"
	}

	token := delim + id + delim
	if id != "" && strings.Contains(subj, token) {
		if strings.HasPrefix(strings.ToLower(subj), "re:") {
			return subj
		}
		return "Re: " + subj
	}

	tag := fmt.Sprintf("[Request ID :%s]", token)
	if subj == "" {
		return "Re: " + tag
	}
	return fmt.Sprintf("Re: %s : %s", tag, subj)
}

var plainURLPattern = regexp.MustCompile(`https?://[^\s<>"]+`)

// PlainTextToHTML escapes user-entered plain text, auto-links http(s) URLs, and converts newlines to <br>.
func PlainTextToHTML(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")

	var out strings.Builder
	last := 0
	for _, loc := range plainURLPattern.FindAllStringIndex(s, -1) {
		start, end := loc[0], loc[1]
		out.WriteString(escapeNewlines(s[last:start]))

		rawURL := s[start:end]
		trimmedURL, trailing := trimTrailingURLPunct(rawURL)
		escapedURL := stdhtml.EscapeString(trimmedURL)
		out.WriteString(`<a href="`)
		out.WriteString(escapedURL)
		out.WriteString(`">`)
		out.WriteString(escapedURL)
		out.WriteString(`</a>`)
		if trailing != "" {
			out.WriteString(escapeNewlines(trailing))
		}
		last = end
	}
	out.WriteString(escapeNewlines(s[last:]))
	return out.String()
}

func escapeNewlines(s string) string {
	return strings.ReplaceAll(stdhtml.EscapeString(s), "\n", "<br>")
}

func trimTrailingURLPunct(raw string) (string, string) {
	end := len(raw)
	for end > 0 {
		switch raw[end-1] {
		case '.', ',', ';', ':', '!', '?', ')', ']':
			end--
		default:
			return raw[:end], raw[end:]
		}
	}
	return raw, ""
}

func buildEmailRefList(emails []string) []map[string]any {
	seen := make(map[string]struct{}, len(emails))
	out := make([]map[string]any, 0, len(emails))
	for _, raw := range emails {
		addr := strings.TrimSpace(raw)
		if addr == "" {
			continue
		}
		lower := strings.ToLower(addr)
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		out = append(out, map[string]any{"email_id": addr})
	}
	return out
}

func noteToTimelineEntry(n sdp.Note) TimelineEntry {
	author := firstUserName(n.AddedBy, n.CreatedBy)
	t := firstSDPTime(n.AddedTime, n.CreatedTime)
	var preview string
	if n.Description != nil {
		preview = *n.Description
	}
	return TimelineEntry{
		Kind:           TimelineKindNote,
		ID:             strings.TrimSpace(n.ID),
		Type:           "note",
		TimeMillis:     parseSDPTimeMillis(t),
		TimeDisplay:    formatSDPTimeDisplay(t),
		Author:         author,
		Public:         n.ShowToRequester,
		PreviewHTML:    preview,
		HasAttachments: n.HasAttachments || len(n.Attachments) > 0,
	}
}

func conversationToTimelineEntry(c sdp.Conversation) TimelineEntry {
	var (
		notifSender *sdp.UserRef
		notifTime   *sdp.SDPTime
		notifSubj   string
		notifDesc   string
		notifAtts   bool
		notifType   string
	)
	if c.Notification != nil {
		notifSender = c.Notification.Sender
		notifTime = c.Notification.SentTime
		notifSubj = strings.TrimSpace(c.Notification.Subject)
		if c.Notification.Description != nil {
			notifDesc = *c.Notification.Description
		}
		notifAtts = c.Notification.HasAttachments || len(c.Notification.Attachments) > 0
		notifType = strings.TrimSpace(c.Notification.Type)
	}

	author := firstUserName(c.Sender, c.CreatedBy, notifSender)
	t := firstSDPTime(c.SentTime, c.CreatedTime, notifTime)
	subj := strings.TrimSpace(c.Subject)
	if subj == "" {
		subj = notifSubj
	}
	var preview string
	if c.Description != nil && strings.TrimSpace(*c.Description) != "" {
		preview = *c.Description
	} else {
		preview = notifDesc
	}
	convType := strings.TrimSpace(c.Type)
	if convType == "" {
		convType = notifType
	}
	return TimelineEntry{
		Kind:           TimelineKindConversation,
		ID:             strings.TrimSpace(c.ID),
		Type:           convType,
		TimeMillis:     parseSDPTimeMillis(t),
		TimeDisplay:    formatSDPTimeDisplay(t),
		Author:         author,
		Public:         c.ShowToRequester || (c.Notification != nil && c.Notification.ShowToRequester),
		Subject:        subj,
		PreviewHTML:    preview,
		HasAttachments: c.HasAttachments || len(c.Attachments) > 0 || notifAtts,
		ContentURL:     strings.TrimSpace(c.ContentURL),
	}
}

func buildConversationDetail(c *sdp.Conversation) *TimelineDetail {
	if c == nil {
		return &TimelineDetail{}
	}
	entry := conversationToTimelineEntry(*c)
	detail := &TimelineDetail{
		Entry:       entry,
		BodyHTML:    entry.PreviewHTML,
		To:          extractUserEmails(c.To),
		CC:          extractUserEmails(c.CC),
		Attachments: c.Attachments,
	}
	if c.Notification != nil {
		if c.Notification.Description != nil && strings.TrimSpace(*c.Notification.Description) != "" {
			detail.BodyHTML = *c.Notification.Description
		}
		if len(detail.To) == 0 {
			detail.To = extractUserEmails(c.Notification.To)
		}
		if len(detail.CC) == 0 {
			detail.CC = extractUserEmails(c.Notification.CC)
		}
		if len(detail.Attachments) == 0 {
			detail.Attachments = c.Notification.Attachments
		}
	}
	return detail
}

func buildConversationDetailFromContent(entryID, contentURL string, resp *sdp.SingleNotificationResponse) *TimelineDetail {
	if resp.Notification != nil {
		n := resp.Notification
		id := strings.TrimSpace(n.ID)
		if id == "" {
			id = strings.TrimSpace(entryID)
		}
		var body string
		if n.Description != nil {
			body = *n.Description
		}
		return &TimelineDetail{
			Entry: TimelineEntry{
				Kind:           TimelineKindConversation,
				ID:             id,
				Type:           strings.TrimSpace(n.Type),
				TimeMillis:     parseSDPTimeMillis(n.SentTime),
				TimeDisplay:    formatSDPTimeDisplay(n.SentTime),
				Author:         firstUserName(n.Sender),
				Public:         n.ShowToRequester,
				Subject:        strings.TrimSpace(n.Subject),
				PreviewHTML:    body,
				HasAttachments: n.HasAttachments || len(n.Attachments) > 0,
				ContentURL:     strings.TrimSpace(contentURL),
			},
			BodyHTML:    body,
			To:          extractUserEmails(n.To),
			CC:          extractUserEmails(n.CC),
			Attachments: n.Attachments,
		}
	}
	if resp.Conversation != nil {
		d := buildConversationDetail(resp.Conversation)
		if d.Entry.ID == "" {
			d.Entry.ID = strings.TrimSpace(entryID)
		}
		if d.Entry.ContentURL == "" {
			d.Entry.ContentURL = strings.TrimSpace(contentURL)
		}
		return d
	}
	return &TimelineDetail{
		Entry: TimelineEntry{
			Kind:       TimelineKindConversation,
			ID:         strings.TrimSpace(entryID),
			ContentURL: strings.TrimSpace(contentURL),
		},
	}
}

func mergeConversationFallback(detail *TimelineDetail, conv *sdp.Conversation) {
	if detail == nil || conv == nil {
		return
	}
	fb := buildConversationDetail(conv)
	if detail.Entry.Type == "" {
		detail.Entry.Type = fb.Entry.Type
	}
	if detail.Entry.Author == "" {
		detail.Entry.Author = fb.Entry.Author
	}
	if detail.Entry.TimeMillis == 0 {
		detail.Entry.TimeMillis = fb.Entry.TimeMillis
	}
	if detail.Entry.TimeDisplay == "" {
		detail.Entry.TimeDisplay = fb.Entry.TimeDisplay
	}
	if detail.Entry.Subject == "" {
		detail.Entry.Subject = fb.Entry.Subject
	}
	if detail.BodyHTML == "" {
		detail.BodyHTML = fb.BodyHTML
	}
	if len(detail.To) == 0 {
		detail.To = fb.To
	}
	if len(detail.CC) == 0 {
		detail.CC = fb.CC
	}
	if len(detail.Attachments) == 0 {
		detail.Attachments = fb.Attachments
	}
}

func firstUserName(users ...*sdp.UserRef) string {
	for _, u := range users {
		if u == nil {
			continue
		}
		if name := strings.TrimSpace(u.Name); name != "" {
			return name
		}
		if u.EmailID != nil && strings.TrimSpace(*u.EmailID) != "" {
			return strings.TrimSpace(*u.EmailID)
		}
	}
	return ""
}

func firstSDPTime(times ...*sdp.SDPTime) *sdp.SDPTime {
	for _, t := range times {
		if t != nil && (strings.TrimSpace(t.Value) != "" || strings.TrimSpace(t.DisplayValue) != "") {
			return t
		}
	}
	return nil
}

func parseSDPTimeMillis(t *sdp.SDPTime) int64 {
	if t == nil {
		return 0
	}
	if ms, err := strconv.ParseInt(strings.TrimSpace(t.Value), 10, 64); err == nil {
		return ms
	}
	return 0
}

func formatSDPTimeDisplay(t *sdp.SDPTime) string {
	if t == nil {
		return ""
	}
	if dv := strings.TrimSpace(t.DisplayValue); dv != "" {
		return dv
	}
	if ms := parseSDPTimeMillis(t); ms > 0 {
		return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04 UTC")
	}
	return ""
}

func extractUserEmails(users []sdp.UserRef) []string {
	seen := make(map[string]struct{}, len(users))
	var out []string
	for _, u := range users {
		var addr string
		if u.EmailID != nil && strings.TrimSpace(*u.EmailID) != "" {
			addr = strings.TrimSpace(*u.EmailID)
		} else if strings.Contains(u.Name, "@") {
			addr = strings.TrimSpace(u.Name)
		}
		if addr == "" {
			continue
		}
		lower := strings.ToLower(addr)
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		out = append(out, addr)
	}
	return out
}

func compareIDsDesc(a, b string) bool {
	ai, errA := strconv.ParseInt(a, 10, 64)
	bi, errB := strconv.ParseInt(b, 10, 64)
	if errA == nil && errB == nil {
		return ai > bi
	}
	return a > b
}
