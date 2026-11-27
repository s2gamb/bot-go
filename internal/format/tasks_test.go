package format

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/s2gamb/sdp-go"
)

func TestFormatTaskButtonLabel(t *testing.T) {
	shortTask := sdp.DefaultTask{
		StandardTask: sdp.StandardTask{
			ID:     "101",
			Title:  "Replace toner",
			Status: &sdp.StatusRef{Ref: sdp.Ref{Name: "Открыта"}},
		},
	}
	label := FormatTaskButtonLabel(shortTask)
	if utf8.RuneCountInString(label) != maxButtonLabelRunes {
		t.Fatalf("expected padded length %d, got %d (%q)", maxButtonLabelRunes, utf8.RuneCountInString(label), label)
	}
	if !strings.HasPrefix(label, "#101 🟢 Replace toner") || !strings.HasSuffix(label, ".") {
		t.Fatalf("unexpected short task label: %q", label)
	}

	longTask := sdp.DefaultTask{
		StandardTask: sdp.StandardTask{
			ID:     "102",
			Title:  "Very long task title that definitely exceeds the seventy-eight rune Telegram button limit",
			Status: &sdp.StatusRef{Ref: sdp.Ref{Name: "Выполнена"}},
		},
	}
	longLabel := FormatTaskButtonLabel(longTask)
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
	desc := "<p>Check <b>cartridge</b> &amp; <img src='/inline/1.png'/></p>"
	task := &sdp.DefaultTask{
		StandardTask: sdp.StandardTask{
			ID:              "501",
			Title:           "Inspect printer",
			Description:     &desc,
			Status:          &sdp.StatusRef{Ref: sdp.Ref{Name: "В работе"}},
			Owner:           &sdp.UserRef{Ref: sdp.Ref{Name: "Alice Tech"}},
			PercentComplete: 50,
		},
	}

	out := FormatTaskDetail("606", task)
	for _, want := range []string{
		"Task #501",
		"Ticket #606",
		"Inspect printer",
		"🔧 В работе",
		"Alice Tech",
		"50%",
		"<b>cartridge</b>",
		"[Image]",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in task detail output:\n%s", want, out)
		}
	}
}
