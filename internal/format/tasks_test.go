package format

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/s2gamb/bot-go/pkg/sdp"
)

func TestFormatTaskButtonLabel(t *testing.T) {
	f := testFormatter()

	shortTask := sdp.DefaultTask{
		StandardTask: sdp.StandardTask{
			ID:     "101",
			Title:  "Replace toner",
			Status: &sdp.StatusRef{Ref: sdp.Ref{Name: "Open"}},
		},
	}
	label := f.TaskButtonLabel(shortTask)
	if utf8.RuneCountInString(label) != maxButtonLabelRunes {
		t.Fatalf("expected padded length %d, got %d (%q)", maxButtonLabelRunes, utf8.RuneCountInString(label), label)
	}
	if !strings.HasPrefix(label, "#101 🟢 Replace toner") || !strings.HasSuffix(label, ".") {
		t.Fatalf("unexpected short task label: %q", label)
	}

	longTask := sdp.DefaultTask{
		StandardTask: sdp.StandardTask{
			ID:     "102",
			Title:  "Very long task title that definitely exceeds the one hundred and twenty-eight rune Telegram inline button label width limit so it gets truncated",
			Status: &sdp.StatusRef{Ref: sdp.Ref{Name: "Completed"}},
		},
	}
	longLabel := f.TaskButtonLabel(longTask)
	if utf8.RuneCountInString(longLabel) != maxButtonLabelRunes {
		t.Fatalf("expected truncated length %d, got %d (%q)", maxButtonLabelRunes, utf8.RuneCountInString(longLabel), longLabel)
	}
	if !strings.HasPrefix(longLabel, "#102 ✅ ") || !strings.HasSuffix(longLabel, "…") {
		t.Fatalf("unexpected long task label: %q", longLabel)
	}
}

func TestFormatTaskListHeader(t *testing.T) {
	empty := FormatTaskListHeader("606", 1, 0)
	if !strings.Contains(empty, "Ticket #606") || !strings.Contains(empty, "No tasks found for this ticket.") {
		t.Fatalf("unexpected empty header: %q", empty)
	}

	populated := FormatTaskListHeader("606", 2, 3)
	if !strings.Contains(populated, "Page 2") || !strings.Contains(populated, "3 shown") {
		t.Fatalf("unexpected populated header: %q", populated)
	}
}

func TestFormatTaskDetail(t *testing.T) {
	f := testFormatter()
	desc := "<p>Check <b>cartridge</b> &amp; <img src='/inline/1.png'/></p>"
	task := &sdp.DefaultTask{
		StandardTask: sdp.StandardTask{
			ID:              "501",
			Title:           "Inspect printer",
			Description:     &desc,
			Status:          &sdp.StatusRef{Ref: sdp.Ref{Name: "In Progress"}},
			Owner:           &sdp.UserRef{Ref: sdp.Ref{Name: "Alice Tech"}},
			PercentComplete: 50,
			Attachments: []sdp.Attachment{
				{ID: "12", Name: "checklist.pdf", Size: &sdp.AttachmentSize{DisplayValue: "18 KB"}},
			},
		},
	}

	out := f.TaskDetail("606", task)
	for _, want := range []string{
		"Task #501",
		"Ticket #606",
		"Inspect printer",
		"🔧 In Progress",
		"Alice Tech",
		"50%",
		"<b>Files:</b> checklist.pdf (18 KB), 1 inline image",
		"<b>cartridge</b>",
		"[Image #1]",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in task detail output:\n%s", want, out)
		}
	}
}
