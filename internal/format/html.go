package format

import (
	"fmt"
	stdhtml "html"
	"io"
	"net/url"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// InlineImage represents a downloadable <img> element extracted from SupportCenter HTML.
type InlineImage struct {
	Index int    // 1-based index matching [Image #1], [Image #2], ...
	Src   string // Raw downloadable src attribute (SDP relative/same-host URL or data:image/* URI)
	Alt   string // Optional cleaned alt/title text
}

// SanitizeHTMLForTelegram converts SupportCenter HTML into safe, balanced Telegram HTML
// and replaces <img> elements with [Image] placeholders.
func SanitizeHTMLForTelegram(rawHTML string) string {
	return SanitizeAndTruncateHTML(rawHTML, 0)
}

// SanitizeAndTruncateHTML converts SupportCenter HTML into balanced Telegram HTML,
// replacing <img> tags with [Image], and truncating visible text to maxRunes (if maxRunes > 0)
// while closing any open HTML tags so Telegram ParseModeHTML never fails.
func SanitizeAndTruncateHTML(rawHTML string, maxRunes int) string {
	text, _ := sanitizeHTMLInternal(rawHTML, maxRunes, "", false)
	return text
}

// SanitizeHTMLWithImages converts SupportCenter HTML into balanced Telegram HTML while
// replacing downloadable <img> elements with numbered [Image #N] markers (and non-downloadable
// <img> elements with [Image]), returning the full list of downloadable inline images in rawHTML
// even when the rendered text is truncated at maxRunes.
func SanitizeHTMLWithImages(rawHTML string, maxRunes int, sdpBaseURL string) (string, []InlineImage) {
	allImages := ExtractInlineImages(rawHTML, sdpBaseURL)
	text, _ := sanitizeHTMLInternal(rawHTML, maxRunes, sdpBaseURL, true)
	return text, allImages
}

// ExtractInlineImages scans rawHTML and returns all unique downloadable inline <img> sources
// in document order with 1-based indices.
func ExtractInlineImages(rawHTML string, sdpBaseURL string) []InlineImage {
	if strings.TrimSpace(rawHTML) == "" {
		return nil
	}

	tokenizer := html.NewTokenizer(strings.NewReader(rawHTML))
	var (
		images    []InlineImage
		seenBySrc = make(map[string]int)
		skipDepth int
	)

	for {
		tt := tokenizer.Next()
		switch tt {
		case html.ErrorToken:
			return images

		case html.StartTagToken, html.SelfClosingTagToken:
			tn, hasAttr := tokenizer.TagName()
			tag := strings.ToLower(string(tn))

			if skipDepth > 0 {
				if tt == html.StartTagToken && isSkippedContainer(tag) {
					skipDepth++
				}
				continue
			}
			if isSkippedContainer(tag) {
				if tt == html.StartTagToken {
					skipDepth = 1
				}
				continue
			}
			if tag == "img" {
				src, alt := extractImgAttrs(tokenizer, hasAttr)
				if !IsDownloadableImageSrc(src, sdpBaseURL) {
					continue
				}
				if _, exists := seenBySrc[src]; exists {
					continue
				}
				idx := len(images) + 1
				seenBySrc[src] = idx
				images = append(images, InlineImage{
					Index: idx,
					Src:   src,
					Alt:   alt,
				})
			}

		case html.EndTagToken:
			tn, _ := tokenizer.TagName()
			tag := strings.ToLower(string(tn))
			if skipDepth > 0 && isSkippedContainer(tag) {
				skipDepth--
			}
		}
	}
}

// IsDownloadableImageSrc reports whether rawSrc is a downloadable SupportCenter inline image
// (either a data:image/* URI, a relative SDP path, or an http(s) URL matching sdpBaseURL's host).
func IsDownloadableImageSrc(rawSrc string, sdpBaseURL string) bool {
	trimmed := strings.TrimSpace(rawSrc)
	if trimmed == "" || strings.HasPrefix(trimmed, "//") {
		return false
	}

	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "data:") {
		comma := strings.IndexByte(lower, ',')
		if comma < 5 {
			return false
		}
		meta := lower[5:comma]
		if semi := strings.IndexByte(meta, ';'); semi >= 0 {
			meta = meta[:semi]
		}
		return strings.HasPrefix(strings.TrimSpace(meta), "image/")
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	if parsed.Scheme != "" || parsed.Host != "" {
		scheme := strings.ToLower(parsed.Scheme)
		if (scheme != "http" && scheme != "https") || strings.TrimSpace(sdpBaseURL) == "" {
			return false
		}
		baseParsed, err := url.Parse(strings.TrimSpace(sdpBaseURL))
		if err != nil || baseParsed.Hostname() == "" {
			return false
		}
		return strings.EqualFold(parsed.Hostname(), baseParsed.Hostname())
	}

	return true
}

func sanitizeHTMLInternal(rawHTML string, maxRunes int, sdpBaseURL string, numberImages bool) (string, []InlineImage) {
	if strings.TrimSpace(rawHTML) == "" {
		return "", nil
	}

	tokenizer := html.NewTokenizer(strings.NewReader(rawHTML))
	var (
		out          strings.Builder
		openTags     []string
		skipDepth    int
		preDepth     int
		visibleRunes int
		truncated    bool
		images       []InlineImage
		seenBySrc    = make(map[string]int)
	)

	appendVisible := func(s string) bool {
		if s == "" {
			return true
		}
		if maxRunes > 0 {
			rCount := utf8.RuneCountInString(s)
			if visibleRunes+rCount > maxRunes {
				remaining := maxRunes - visibleRunes
				if remaining > 0 {
					runes := []rune(s)
					out.WriteString(stdhtml.EscapeString(string(runes[:remaining])))
					visibleRunes += remaining
				}
				truncated = true
				return false
			}
			visibleRunes += rCount
		}
		out.WriteString(stdhtml.EscapeString(s))
		return true
	}

	ensureTrailingNewline := func() {
		str := out.String()
		if str != "" && !strings.HasSuffix(str, "\n") {
			out.WriteByte('\n')
		}
	}

loop:
	for {
		tt := tokenizer.Next()
		switch tt {
		case html.ErrorToken:
			if tokenizer.Err() == io.EOF {
				break loop
			}
			break loop

		case html.TextToken:
			if skipDepth > 0 {
				continue
			}
			txt := string(tokenizer.Text())
			// Normalize CRLF to LF
			txt = strings.ReplaceAll(txt, "\r\n", "\n")
			txt = strings.ReplaceAll(txt, "\r", "\n")
			if preDepth == 0 && strings.TrimSpace(txt) == "" {
				if out.Len() == 0 || strings.HasSuffix(out.String(), "\n") {
					continue
				}
				if strings.Contains(txt, "\n") {
					txt = "\n"
				} else if strings.HasSuffix(out.String(), " ") {
					continue
				} else {
					txt = " "
				}
			}
			if !appendVisible(txt) {
				break loop
			}

		case html.StartTagToken, html.SelfClosingTagToken:
			tn, hasAttr := tokenizer.TagName()
			tag := strings.ToLower(string(tn))

			if skipDepth > 0 {
				if tt == html.StartTagToken && isSkippedContainer(tag) {
					skipDepth++
				}
				continue
			}

			if isSkippedContainer(tag) {
				if tt == html.StartTagToken {
					skipDepth = 1
				}
				continue
			}

			switch tag {
			case "img":
				marker := "[Image]"
				if numberImages {
					src, alt := extractImgAttrs(tokenizer, hasAttr)
					if IsDownloadableImageSrc(src, sdpBaseURL) {
						idx, exists := seenBySrc[src]
						if !exists {
							idx = len(images) + 1
							seenBySrc[src] = idx
							images = append(images, InlineImage{
								Index: idx,
								Src:   src,
								Alt:   alt,
							})
						}
						marker = fmt.Sprintf("[Image #%d]", idx)
					}
				}
				if !appendVisible(marker) {
					break loop
				}
			case "br":
				if !appendVisible("\n") {
					break loop
				}
			case "p", "div", "tr", "h1", "h2", "h3", "h4", "h5", "h6", "blockquote":
				ensureTrailingNewline()
			case "li":
				ensureTrailingNewline()
				if !appendVisible("• ") {
					break loop
				}
			case "b", "strong":
				if tt == html.StartTagToken {
					out.WriteString("<b>")
					openTags = append(openTags, "b")
				}
			case "i", "em":
				if tt == html.StartTagToken {
					out.WriteString("<i>")
					openTags = append(openTags, "i")
				}
			case "u":
				if tt == html.StartTagToken {
					out.WriteString("<u>")
					openTags = append(openTags, "u")
				}
			case "s", "strike", "del":
				if tt == html.StartTagToken {
					out.WriteString("<s>")
					openTags = append(openTags, "s")
				}
			case "code":
				if tt == html.StartTagToken {
					out.WriteString("<code>")
					openTags = append(openTags, "code")
				}
			case "pre":
				if tt == html.StartTagToken {
					ensureTrailingNewline()
					out.WriteString("<pre>")
					openTags = append(openTags, "pre")
					preDepth++
				}
			case "a":
				if tt == html.StartTagToken {
					href := extractSafeHref(tokenizer, hasAttr)
					if href != "" {
						out.WriteString(`<a href="`)
						out.WriteString(stdhtml.EscapeString(href))
						out.WriteString(`">`)
						openTags = append(openTags, "a")
					}
				}
			}

		case html.EndTagToken:
			tn, _ := tokenizer.TagName()
			tag := strings.ToLower(string(tn))

			if skipDepth > 0 {
				if isSkippedContainer(tag) {
					skipDepth--
				}
				continue
			}

			switch tag {
			case "p", "div", "tr", "li", "h1", "h2", "h3", "h4", "h5", "h6", "blockquote":
				ensureTrailingNewline()
			case "b", "strong":
				openTags = closeMatchingTag(&out, openTags, "b")
			case "i", "em":
				openTags = closeMatchingTag(&out, openTags, "i")
			case "u":
				openTags = closeMatchingTag(&out, openTags, "u")
			case "s", "strike", "del":
				openTags = closeMatchingTag(&out, openTags, "s")
			case "code":
				openTags = closeMatchingTag(&out, openTags, "code")
			case "pre":
				openTags = closeMatchingTag(&out, openTags, "pre")
				if preDepth > 0 {
					preDepth--
				}
				ensureTrailingNewline()
			case "a":
				openTags = closeMatchingTag(&out, openTags, "a")
			}
		}
	}

	// Close any remaining open tags in reverse order.
	for i := len(openTags) - 1; i >= 0; i-- {
		out.WriteString("</")
		out.WriteString(openTags[i])
		out.WriteByte('>')
	}

	if truncated {
		out.WriteString("… <i>(truncated)</i>")
	}

	return strings.TrimSpace(cleanSanitizedHTML(out.String())), images
}

func isSkippedContainer(tag string) bool {
	return tag == "script" || tag == "style" || tag == "head"
}

func extractImgAttrs(z *html.Tokenizer, hasAttr bool) (src, alt string) {
	var title string
	for hasAttr {
		var key, val []byte
		key, val, hasAttr = z.TagAttr()
		k := strings.ToLower(string(key))
		switch k {
		case "src":
			src = strings.TrimSpace(string(val))
		case "alt":
			alt = strings.Join(strings.Fields(string(val)), " ")
		case "title":
			title = strings.Join(strings.Fields(string(val)), " ")
		}
	}
	if alt == "" {
		alt = title
	}
	return src, alt
}

func extractSafeHref(z *html.Tokenizer, hasAttr bool) string {
	for hasAttr {
		var key, val []byte
		key, val, hasAttr = z.TagAttr()
		if strings.EqualFold(string(key), "href") {
			href := strings.TrimSpace(string(val))
			lower := strings.ToLower(href)
			if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") {
				return href
			}
		}
	}
	return ""
}

func closeMatchingTag(out *strings.Builder, stack []string, target string) []string {
	idx := -1
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i] == target {
			idx = i
			break
		}
	}
	if idx == -1 {
		return stack
	}
	// Close any inner tags first, then target, then reopen inner tags if needed, or simply close down to idx.
	for i := len(stack) - 1; i >= idx; i-- {
		out.WriteString("</")
		out.WriteString(stack[i])
		out.WriteByte('>')
	}
	return stack[:idx]
}

func cleanSanitizedHTML(s string) string {
	if !strings.Contains(s, "<pre>") {
		return cleanTextBlock(s)
	}
	var b strings.Builder
	for {
		start := strings.Index(s, "<pre>")
		if start == -1 {
			b.WriteString(cleanTextBlock(s))
			break
		}
		b.WriteString(cleanTextBlock(s[:start]))
		rest := s[start:]
		end := strings.Index(rest, "</pre>")
		if end == -1 {
			b.WriteString(rest)
			break
		}
		end += len("</pre>")
		b.WriteString(rest[:end])
		s = rest[end:]
	}
	return b.String()
}

func cleanTextBlock(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.Trim(line, " \t\u00a0")
	}
	return collapseExcessNewlines(strings.Join(lines, "\n"))
}

func collapseExcessNewlines(s string) string {
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	return s
}
