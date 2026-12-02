package format

import (
	"strings"
	"testing"
	"unicode/utf8"

	botsdp "github.com/s2gamb/bot-go/internal/sdp"
	"github.com/s2gamb/bot-go/pkg/sdp"
)

func TestTimelineButtonLabel_BadgesAndPadding(t *testing.T) {
	cases := []struct {
		entry      botsdp.TimelineEntry
		wantPrefix string
		wantAttach bool
	}{
		{
			entry:      botsdp.TimelineEntry{Kind: botsdp.TimelineKindNote, ID: "9601", Public: false, Author: "administrator", TimeDisplay: "30/11/2026 17:18"},
			wantPrefix: "🔒 30/11/2026 17:18 · administrator",
		},
		{
			entry:      botsdp.TimelineEntry{Kind: botsdp.TimelineKindNote, ID: "9602", Public: true, Author: "Alice", PreviewHTML: "<p>Restarted <b>service</b></p>"},
			wantPrefix: "🌐 Alice: Restarted service",
		},
		{
			entry:      botsdp.TimelineEntry{Kind: botsdp.TimelineKindConversation, ID: "1028", Type: "reply", Author: "Tech", Subject: "Re: VPN", HasAttachments: true},
			wantPrefix: "📧 📎 Tech: Re: VPN",
			wantAttach: true,
		},
		{
			entry:      botsdp.TimelineEntry{Kind: botsdp.TimelineKindConversation, ID: "1029", Type: "conversation", TimeDisplay: "29.10.2026 16:43", HasAttachments: true},
			wantPrefix: "📩 📎 29.10.2026 16:43",
			wantAttach: true,
		},
		{
			entry:      botsdp.TimelineEntry{Kind: botsdp.TimelineKindConversation, ID: "1015", Type: "conversation", Author: "Customer", Subject: "Help!"},
			wantPrefix: "📩 Customer: Help!",
		},
		{
			entry:      botsdp.TimelineEntry{Kind: botsdp.TimelineKindConversation, ID: "1016", Type: "notification", Author: "System"},
			wantPrefix: "📨 System",
		},
	}

	for _, tc := range cases {
		got := TimelineButtonLabel(tc.entry)
		if utf8.RuneCountInString(got) != maxButtonLabelRunes {
			t.Fatalf("expected length %d, got %d (%q)", maxButtonLabelRunes, utf8.RuneCountInString(got), got)
		}
		if !strings.HasPrefix(got, tc.wantPrefix) {
			t.Errorf("expected prefix %q, got %q", tc.wantPrefix, got)
		}
		if strings.Contains(got, "📎  ") {
			t.Errorf("attachment emoji must not precede padding spaces (breaks tdesktop alignment): %q", got)
		}
	}
}

func TestFormatTimelineDetail_And_4096Budget(t *testing.T) {
	detail := &botsdp.TimelineDetail{
		Entry: botsdp.TimelineEntry{
			Kind:        botsdp.TimelineKindConversation,
			ID:          "1028",
			Type:        "reply",
			Author:      "Alice Tech",
			TimeDisplay: "30/11/2026 17:20",
			Subject:     "Re: [Request ID :^@619^@] : VPN issue",
		},
		BodyHTML: `<p>See screenshot <img src="/inline/619/s1.png"/> and ` + strings.Repeat("details ", 700) + `</p>`,
		To:       []string{"cust@example.com"},
		CC:       []string{"boss@example.com"},
		Attachments: []sdp.Attachment{
			{ID: "88", Name: "guide.pdf", Size: &sdp.AttachmentSize{DisplayValue: "20 KB"}},
		},
	}

	out := FormatTimelineDetail("619", detail, "https://sdp.local")
	if utf8.RuneCountInString(out) > telegramMaxRunes {
		t.Fatalf("FormatTimelineDetail exceeded 4096 runes: %d", utf8.RuneCountInString(out))
	}
	for _, want := range []string{
		"📧 <b>Reply #1028</b> (Ticket #619)",
		"<b>From:</b> Alice Tech",
		"<b>To:</b> cust@example.com",
		"<b>CC:</b> boss@example.com",
		"<b>Files:</b> guide.pdf (20 KB), 1 inline image",
		"[Image #1]",
		"(truncated)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}

	// Reply preview escapes HTML safely
	prev := FormatReplyPreview("619", "Re: [Request ID :^@619^@] : <Urgent>", []string{"a@b.com"}, nil, "Check <tag> & retry")
	if !strings.Contains(prev, "&lt;Urgent&gt;") || !strings.Contains(prev, "Check &lt;tag&gt; &amp; retry") {
		t.Fatalf("expected escaped HTML in reply preview, got:\n%s", prev)
	}
}
