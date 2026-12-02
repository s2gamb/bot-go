package format

import (
	"strings"
	"testing"
	"unicode/utf8"

	botsdp "github.com/s2gamb/bot-go/internal/sdp"
	"github.com/s2gamb/bot-go/pkg/sdp"
)

func testFormatter() *Formatter {
	reg := botsdp.NewStatusRegistry(
		[]botsdp.TicketStatus{
			{Name: "Open", Emoji: "🟢"},
			{Name: "Assigned", Emoji: "🔵"},
			{Name: "In Progress", Emoji: "🔧"},
			{Name: "On Hold", Emoji: "🟡"},
			{Name: "Waiting for customer", Emoji: "⏳"},
			{Name: "Resolved", Emoji: "✅"},
			{Name: "Closed", Emoji: "⚫", Terminal: true},
			{Name: "Cancelled", Emoji: "❌", Terminal: true},
		},
		botsdp.TaskStatusConfig{
			Initial:   "Open",
			Completed: "Completed",
			Options: []botsdp.TaskStatusOption{
				{Code: "op", Name: "Open", Emoji: "🟢"},
				{Code: "ip", Name: "In Progress", Emoji: "🔧"},
				{Code: "cm", Name: "Completed", Emoji: "✅", Terminal: true},
			},
		},
	)
	return NewFormatter(reg, map[string][]TemplateField{
		"301": {
			{Field: "udf_sline_2102", Label: "Order ID"},
		},
	})
}

func TestSanitizeHTMLForTelegram(t *testing.T) {
	raw := `
		<html><head><style>body { color: red; }</style></head>
		<body>
			<p>Hello <strong>World</strong> &amp; &lt;admin&gt;!</p>
			<div>Screenshot attached: <img src="/inline/1.png" alt="pic"/></div>
			<ul><li>First item</li><li>Second <a href="https://example.com/a&b">link</a></li></ul>
			<script>alert("xss")</script>
		</body></html>
	`

	got := SanitizeHTMLForTelegram(raw)

	if strings.Contains(got, "color: red") || strings.Contains(got, "alert(") {
		t.Fatalf("expected style and script content stripped, got: %s", got)
	}
	if !strings.Contains(got, "Hello <b>World</b> &amp; &lt;admin&gt;!") {
		t.Fatalf("expected bold and escaped entities, got: %s", got)
	}
	if !strings.Contains(got, "[Image]") {
		t.Fatalf("expected [Image] placeholder for <img>, got: %s", got)
	}
	if !strings.Contains(got, `• Second <a href="https://example.com/a&amp;b">link</a>`) {
		t.Fatalf("expected list bullet and safe link, got: %s", got)
	}
}

func TestSanitizeAndTruncateHTML_BalancedTags(t *testing.T) {
	raw := `<p><b><i>Very long bold italic text that will be truncated right in the middle</i></b></p>`
	got := SanitizeAndTruncateHTML(raw, 15)

	if !strings.HasSuffix(got, "</i></b>… <i>(truncated)</i>") {
		t.Fatalf("expected open tags closed before truncation suffix, got: %q", got)
	}
}

func TestFormatButtonLabel_And_TicketDetail(t *testing.T) {
	f := testFormatter()
	longDesc := `<p>` + strings.Repeat("Кириллица и ASCII текст с картинкой <img src='x'/> ", 120) + `</p>`
	req := &sdp.DefaultRequest{
		StandardRequest: sdp.StandardRequest{
			ID:          "606",
			Subject:     "Cannot connect to corporate VPN from home laptop when using Wi-Fi",
			Description: &longDesc,
			IsOverdue:   true,
			Status:      &sdp.StatusRef{Ref: sdp.Ref{Name: "Open"}},
			Priority:    &sdp.Ref{Name: "High"},
			Group:       &sdp.Ref{Name: "Network Team"},
			Technician:  &sdp.UserRef{Ref: sdp.Ref{Name: "Alice Tech"}},
			Requester:   &sdp.UserRef{Ref: sdp.Ref{Name: "Bob User"}, IsVIPUser: true},
			CreatedTime: &sdp.SDPTime{DisplayValue: "Nov 14, 2026 10:00 AM"},
		},
	}

	btn := f.TicketButtonLabel(*req)
	if utf8.RuneCountInString(btn) > maxButtonLabelRunes {
		t.Fatalf("button label exceeded max runes (%d): %q", utf8.RuneCountInString(btn), btn)
	}
	if !strings.HasPrefix(btn, "#606 🟢 ") {
		t.Fatalf("expected ticket ID + status prefix on button label, got: %q", btn)
	}

	detail := f.TicketDetail(req, "https://sdp.local/WorkOrder.do?woMode=viewWO&woID=606")
	if utf8.RuneCountInString(detail) > telegramMaxRunes {
		t.Fatalf("detail message exceeded 4096 runes: %d", utf8.RuneCountInString(detail))
	}
	for _, want := range []string{
		`<a href="https://sdp.local/WorkOrder.do?woMode=viewWO&amp;woID=606"><b>#606</b></a>`,
		"Open (Overdue 🔥)",
		"Bob User ⭐",
		"<b>Files:</b> 1 inline image",
		"[Image #1]",
		"(truncated)",
	} {
		if !strings.Contains(detail, want) {
			t.Errorf("detail output missing %q in:\n%s", want, detail)
		}
	}
}

func TestFormatButtonLabel_Padding(t *testing.T) {
	short := FormatButtonLabel(sdp.DefaultRequest{
		StandardRequest: sdp.StandardRequest{
			ID:      "42",
			Subject: "Short",
		},
	})
	if utf8.RuneCountInString(short) != maxButtonLabelRunes {
		t.Fatalf("expected padded length %d, got %d (%q)", maxButtonLabelRunes, utf8.RuneCountInString(short), short)
	}
	if !strings.HasPrefix(short, "#42 ⚪ Short ") || !strings.HasSuffix(short, " .") {
		t.Fatalf("expected trailing spaces and dot for short label, got %q", short)
	}

	// Exact length: "#42 ⚪ " is 6 runes, so 122 runes of subject = 128 runes total (no dot/padding)
	exactSubj := strings.Repeat("a", maxButtonLabelRunes-utf8.RuneCountInString("#42 ⚪ "))
	exact := FormatButtonLabel(sdp.DefaultRequest{
		StandardRequest: sdp.StandardRequest{
			ID:      "42",
			Subject: exactSubj,
		},
	})
	if utf8.RuneCountInString(exact) != maxButtonLabelRunes {
		t.Fatalf("expected exact length %d, got %d (%q)", maxButtonLabelRunes, utf8.RuneCountInString(exact), exact)
	}
	if exact != "#42 ⚪ "+exactSubj {
		t.Fatalf("expected unpadded exact label, got %q", exact)
	}

	// Over length: truncated to maxButtonLabelRunes with trailing ellipsis
	longSubj := strings.Repeat("b", maxButtonLabelRunes)
	truncated := FormatButtonLabel(sdp.DefaultRequest{
		StandardRequest: sdp.StandardRequest{
			ID:      "42",
			Subject: longSubj,
		},
	})
	if utf8.RuneCountInString(truncated) != maxButtonLabelRunes || !strings.HasSuffix(truncated, "…") {
		t.Fatalf("expected truncated label with ellipsis, got %q", truncated)
	}
}

func TestFormatter_StatusEmojiMapping(t *testing.T) {
	f := testFormatter()
	cases := []struct {
		status string
		want   string
	}{
		{"Open", "#1 🟢 Test"},
		{"Assigned", "#1 🔵 Test"},
		{"In Progress", "#1 🔧 Test"},
		{"On Hold", "#1 🟡 Test"},
		{"Waiting for customer", "#1 ⏳ Test"},
		{"Resolved", "#1 ✅ Test"},
		{"Closed", "#1 ⚫ Test"},
		{"Cancelled", "#1 ❌ Test"},
		{"UnconfiguredCustomStatus", "#1 ⚪ Test"},
	}

	for _, tc := range cases {
		got := f.TicketButtonLabel(sdp.DefaultRequest{
			StandardRequest: sdp.StandardRequest{
				ID:      "1",
				Subject: "Test",
				Status:  &sdp.StatusRef{Ref: sdp.Ref{Name: tc.status}},
			},
		})
		if !strings.HasPrefix(got, tc.want) {
			t.Errorf("status %q: expected prefix %q, got %q", tc.status, tc.want, got)
		}
	}

	// Verify NoEmoji status renders cleanly without extra spaces.
	noEmojiReg := botsdp.NewStatusRegistry(
		[]botsdp.TicketStatus{
			{Name: "Выполнена", NoEmoji: true, Terminal: true},
		},
		botsdp.TaskStatusConfig{
			Options: []botsdp.TaskStatusOption{
				{Code: "4", Name: "Выполнена", NoEmoji: true, Terminal: true},
			},
		},
	)
	nf := NewFormatter(noEmojiReg, nil)
	ticketBtn := nf.TicketButtonLabel(sdp.DefaultRequest{
		StandardRequest: sdp.StandardRequest{
			ID:      "10",
			Subject: "Done ticket",
			Status:  &sdp.StatusRef{Ref: sdp.Ref{Name: "Выполнена"}},
		},
	})
	if !strings.HasPrefix(ticketBtn, "#10 Done ticket") {
		t.Fatalf("expected no double space for NoEmoji ticket button, got %q", ticketBtn)
	}
	taskBtn := nf.TaskButtonLabel(sdp.DefaultTask{
		StandardTask: sdp.StandardTask{
			ID:     "20",
			Title:  "Done task",
			Status: &sdp.StatusRef{Ref: sdp.Ref{Name: "Выполнена"}},
		},
	})
	if !strings.HasPrefix(taskBtn, "#20 Done task") {
		t.Fatalf("expected no double space for NoEmoji task button, got %q", taskBtn)
	}
	taskDetail := nf.TaskDetail("10", &sdp.DefaultTask{
		StandardTask: sdp.StandardTask{
			ID:     "20",
			Title:  "Done task",
			Status: &sdp.StatusRef{Ref: sdp.Ref{Name: "Выполнена"}},
		},
	})
	if !strings.Contains(taskDetail, "<b>Status:</b> Выполнена\n") {
		t.Fatalf("expected clean Status line without leading space, got:\n%s", taskDetail)
	}
}

func TestSanitizeHTMLForTelegram_CollapsesWhitespaceAndNbspLines(t *testing.T) {
	raw := `
		<div>Доброе утро, коллеги!</div>
		<div>   </div>
		<div>&nbsp;</div>
		<div>
			&nbsp;
		</div>
		<p>
			Best regards,
		</p>
		<p>     Manvel Margaryan</p>
		<br><br><br><br>
		<p><b>Hello</b> <i>World</i></p>
		<pre>  indented


  code</pre>
	`

	got := SanitizeHTMLForTelegram(raw)
	want := "Доброе утро, коллеги!\n\nBest regards,\n\nManvel Margaryan\n\n<b>Hello</b> <i>World</i>\n<pre>  indented\n\n\n  code</pre>"
	if got != want {
		t.Fatalf("unexpected sanitized output:\ngot:\n%q\nwant:\n%q", got, want)
	}
}

func TestFormatTicketDetail_TemplateExtraFields(t *testing.T) {
	req := &sdp.DefaultRequest{
		StandardRequest: sdp.StandardRequest{
			ID:       "707",
			Subject:  "Template 301 Ticket",
			Template: &sdp.TemplateRef{Ref: sdp.Ref{ID: "301", Name: "Special Request"}},
			Category: &sdp.Ref{Name: "Hardware"},
		},
		UDFFields: map[string]any{
			"udf_sline_2102":       "ACME-9000",
			"udf_pick_1":           map[string]any{"id": "10", "name": "Gold"},
			"udf_multiselect_8191": []any{map[string]any{"name": "Alpha"}, map[string]any{"name": "Beta"}},
			"udf_date_1":           map[string]any{"display_value": "Nov 27, 2026 12:00 PM", "value": "1795694400000"},
			"udf_long_1":           float64(42),
			"udf_bool_1":           true,
			"udf_empty":            nil,
		},
	}

	got := FormatTicketDetail(
		req,
		"",
		TemplateField{Field: "udf_sline_2102", Label: "Order ID"},
		TemplateField{Field: "udf_pick_1", Label: "Tier"},
		TemplateField{Field: "udf_multiselect_8191", Label: "Approvers"},
		TemplateField{Field: "udf_date_1", Label: "Target Date"},
		TemplateField{Field: "udf_long_1", Label: "Count"},
		TemplateField{Field: "udf_bool_1", Label: "Urgent"},
		TemplateField{Field: "udf_empty", Label: "Empty"},
		TemplateField{Field: "udf_missing", Label: "Missing"},
		TemplateField{Field: "category", Label: "Category"},
	)

	for _, want := range []string{
		"<b>Order ID:</b> ACME-9000\n",
		"<b>Tier:</b> Gold\n",
		"<b>Approvers:</b> Alpha, Beta\n",
		"<b>Target Date:</b> Nov 27, 2026 12:00 PM\n",
		"<b>Count:</b> 42\n",
		"<b>Urgent:</b> Yes\n",
		"<b>Category:</b> Hardware\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("expected %q in detail output:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"<b>Empty:</b>", "<b>Missing:</b>"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("did not expect %q in detail output:\n%s", unwanted, got)
		}
	}

	// Formatter.TicketDetail applies template 301 fields automatically and ignores non-matching templates
	f := testFormatter()
	if !strings.Contains(f.TicketDetail(req, ""), "<b>Order ID:</b> ACME-9000\n") {
		t.Fatal("expected Formatter.TicketDetail to render template 301 field")
	}
	reqOther := *req
	reqOther.Template = &sdp.TemplateRef{Ref: sdp.Ref{ID: "999", Name: "Other"}}
	if strings.Contains(f.TicketDetail(&reqOther, ""), "Order ID") {
		t.Fatal("did not expect Formatter.TicketDetail to render template 301 field for template 999")
	}

	// Empty SDPTime on optional timestamp field should be omitted, and epoch-only date UDF should format cleanly
	reqDates := &sdp.DefaultRequest{
		StandardRequest: sdp.StandardRequest{
			ID:                 "708",
			Subject:            "Date & Overflow Test",
			ScheduledStartTime: &sdp.SDPTime{},
			ShortDescription:   strings.Repeat("Short description fallback content ", 110),
		},
		UDFFields: map[string]any{
			"udf_date_epoch": map[string]any{"display_value": "", "value": "1700000000000"},
			"udf_huge_1":     strings.Repeat("A", 1200),
			"udf_huge_2":     strings.Repeat("B", 1200),
			"udf_huge_3":     strings.Repeat("C", 1200),
		},
	}
	gotDates := FormatTicketDetail(
		reqDates,
		"https://sdp.local/WorkOrder.do?woMode=viewWO&woID=708",
		TemplateField{Field: "scheduled_start_time", Label: "Scheduled Start"},
		TemplateField{Field: "udf_date_epoch", Label: "Epoch Date"},
		TemplateField{Field: "udf_huge_1", Label: "Huge 1"},
		TemplateField{Field: "udf_huge_2", Label: "Huge 2"},
		TemplateField{Field: "udf_huge_3", Label: "Huge 3"},
	)
	if strings.Contains(gotDates, "<b>Scheduled Start:</b>") {
		t.Fatalf("expected empty ScheduledStartTime to be omitted, got:\n%s", gotDates)
	}
	if !strings.Contains(gotDates, "<b>Epoch Date:</b> 2023-11-14 22:13 UTC") {
		t.Fatalf("expected epoch date fallback formatting, got:\n%s", gotDates)
	}
	if utf8.RuneCountInString(gotDates) > telegramMaxRunes {
		t.Fatalf("expected detail with large extraFields + ShortDescription <= %d runes, got %d", telegramMaxRunes, utf8.RuneCountInString(gotDates))
	}
}

func TestExtractInlineImages_And_FormatMediaSummary(t *testing.T) {
	rawHTML := `
		<div>
			<p>First: <img src="/inline/WorkOrder/5/err1.png" alt="Error Dialog"/></p>
			<p>Same host: <img src="https://sdp.local/api/v3/requests/images/77" title="Diagram"/></p>
			<p>Duplicate first: <img src="/inline/WorkOrder/5/err1.png"/></p>
			<p>Data URI: <img src="data:image/png;base64,iVBORw0KGgo="/></p>
			<p>External pixel: <img src="https://tracker.external.com/open.gif"/></p>
			<p>CID image: <img src="cid:part1@company.com"/></p>
		</div>
	`

	sanitized, imgs := SanitizeHTMLWithImages(rawHTML, 0, "https://sdp.local")
	if len(imgs) != 3 {
		t.Fatalf("expected 3 unique downloadable inline images, got %d: %+v", len(imgs), imgs)
	}
	if imgs[0].Index != 1 || imgs[0].Alt != "Error Dialog" ||
		imgs[1].Index != 2 || imgs[1].Alt != "Diagram" ||
		imgs[2].Index != 3 {
		t.Fatalf("unexpected extracted image metadata: %+v", imgs)
	}

	for _, want := range []string{
		"First: [Image #1]",
		"Same host: [Image #2]",
		"Duplicate first: [Image #1]",
		"Data URI: [Image #3]",
		"External pixel: [Image]",
		"CID image: [Image]",
	} {
		if !strings.Contains(sanitized, want) {
			t.Errorf("expected %q in sanitized output:\n%s", want, sanitized)
		}
	}

	// Even when truncated early, all 3 inline images are still extracted for the picker.
	truncText, truncImgs := SanitizeHTMLWithImages(rawHTML, 18, "https://sdp.local")
	if len(truncImgs) != 3 || !strings.Contains(truncText, "(truncated)") {
		t.Fatalf("expected full image extraction on truncated HTML, got text=%q imgs=%d", truncText, len(truncImgs))
	}

	// DeduplicateInlineImages omits inline images already listed in attachments by ContentURL.
	atts := []sdp.Attachment{
		{
			ID:         "901",
			Name:       "err1.png",
			Size:       &sdp.AttachmentSize{DisplayValue: "42 KB"},
			ContentURL: "/inline/WorkOrder/5/err1.png",
		},
	}
	deduped := DeduplicateInlineImages(atts, imgs)
	if len(deduped) != 2 {
		t.Fatalf("expected 2 non-duplicate inline images, got %d: %+v", len(deduped), deduped)
	}
	summary := FormatMediaSummary(atts, deduped)
	if summary != "err1.png (42 KB), 2 inline images" {
		t.Fatalf("unexpected FormatMediaSummary: %q", summary)
	}
}
