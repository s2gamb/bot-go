package sdp

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/s2gamb/bot-go/pkg/sdp"
)

const (
	// MaxTelegramPhotoBytes is Telegram Bot API's 10 MB upload limit for sendPhoto.
	MaxTelegramPhotoBytes = 10 << 20
	// MaxTelegramDocumentBytes is Telegram Bot API's 50 MB upload limit for sendDocument.
	MaxTelegramDocumentBytes = 50 << 20

	maxPhotoDimensionSum = 10000
	maxPhotoAspectRatio  = 20
	downloadTimeout      = 60 * time.Second
)

var (
	// ErrFileTooLarge is returned when an attachment or inline image exceeds MaxTelegramDocumentBytes.
	ErrFileTooLarge = errors.New("sdp: file exceeds Telegram 50 MB limit")
	// ErrDisallowedOrigin is returned when a resource URL points outside the configured SupportCenter host.
	ErrDisallowedOrigin = errors.New("sdp: resource URL is not hosted on the configured SupportCenter instance")
)

// DownloadedFile holds a bounded binary payload and normalized metadata ready for Telegram upload.
type DownloadedFile struct {
	Data        []byte
	Filename    string
	ContentType string
}

// IsPhotoCompatible reports whether the file can be sent via Telegram's sendPhoto API
// (JPEG, PNG, or WebP <= 10 MB with valid dimensions and aspect ratio <= 20:1).
func (f *DownloadedFile) IsPhotoCompatible() bool {
	if f == nil || len(f.Data) == 0 || len(f.Data) > MaxTelegramPhotoBytes {
		return false
	}

	mediaType := normalizeMediaType(f.ContentType)
	sniffed := normalizeMediaType(http.DetectContentType(f.Data))
	switch sniffed {
	case "image/jpeg", "image/png", "image/webp":
		mediaType = sniffed
	case "application/octet-stream":
		// Keep declared mediaType if HTTP sniffing was inconclusive.
	default:
		// If actual bytes sniff as PDF, GIF, HTML, SVG/XML, etc., do not attempt sendPhoto.
		return false
	}

	switch mediaType {
	case "image/jpeg", "image/png":
		cfg, _, err := image.DecodeConfig(bytes.NewReader(f.Data))
		if err != nil {
			return false
		}
		return validTelegramPhotoDimensions(cfg.Width, cfg.Height)
	case "image/webp":
		if w, h, ok := parseWebPDimensions(f.Data); ok {
			return validTelegramPhotoDimensions(w, h)
		}
		// Allow sendPhoto attempt; caller automatically falls back to sendDocument if rejected.
		return true
	default:
		return false
	}
}

func validTelegramPhotoDimensions(width, height int) bool {
	if width <= 0 || height <= 0 {
		return false
	}
	if width+height > maxPhotoDimensionSum {
		return false
	}
	if width > height*maxPhotoAspectRatio || height > width*maxPhotoAspectRatio {
		return false
	}
	return true
}

// parseWebPDimensions extracts width and height from RIFF WEBP headers (VP8X, VP8L, VP8).
func parseWebPDimensions(data []byte) (int, int, bool) {
	if len(data) < 30 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 0, 0, false
	}
	chunk := string(data[12:16])
	switch chunk {
	case "VP8X":
		w := 1 + int(data[24]) | int(data[25])<<8 | int(data[26])<<16
		h := 1 + int(data[27]) | int(data[28])<<8 | int(data[29])<<16
		return w, h, true
	case "VP8 ":
		if data[23] != 0x9d || data[24] != 0x01 || data[25] != 0x2a {
			return 0, 0, false
		}
		w := int(uint16(data[26])|uint16(data[27])<<8) & 0x3fff
		h := int(uint16(data[28])|uint16(data[29])<<8) & 0x3fff
		return w, h, true
	case "VP8L":
		if data[20] != 0x2f {
			return 0, 0, false
		}
		b0, b1, b2, b3 := uint32(data[21]), uint32(data[22]), uint32(data[23]), uint32(data[24])
		bits := b0 | b1<<8 | b2<<16 | b3<<24
		w := int(bits&0x3fff) + 1
		h := int((bits>>14)&0x3fff) + 1
		return w, h, true
	default:
		return 0, 0, false
	}
}

func (s *Service) downloadClientForToken(userToken string) (*sdp.Client, error) {
	hc := s.downloadClient
	if hc == nil {
		hc = s.httpClient
	}
	return sdp.NewClient(
		s.baseURL,
		sdp.WithAuthToken(userToken),
		sdp.WithHTTPClient(hc),
	)
}

// CheckAttachmentSizeLimit returns ErrFileTooLarge if att carries a numeric byte size > MaxTelegramDocumentBytes.
func CheckAttachmentSizeLimit(att sdp.Attachment) error {
	if att.Size == nil {
		return nil
	}
	raw := strings.TrimSpace(att.Size.Value)
	if raw == "" {
		return nil
	}
	if sz, err := strconv.ParseInt(raw, 10, 64); err == nil && sz > MaxTelegramDocumentBytes {
		return fmt.Errorf("%w (%s)", ErrFileTooLarge, att.Size.String())
	}
	return nil
}

// DownloadRequestAttachment downloads an attachment belonging to a ticket using the technician's authtoken.
func (s *Service) DownloadRequestAttachment(
	ctx context.Context,
	userToken string,
	ticketID string,
	att sdp.Attachment,
) (*DownloadedFile, error) {
	if err := CheckAttachmentSizeLimit(att); err != nil {
		return nil, err
	}

	if strings.TrimSpace(att.ContentURL) != "" {
		if safeURL, err := s.resolveSafeDownloadURL(att.ContentURL); err == nil {
			return s.downloadViaClient(ctx, userToken, safeURL, att.Name, att.ContentType, fallbackAttachmentName(att.ID))
		}
	}

	if strings.TrimSpace(ticketID) == "" || strings.TrimSpace(att.ID) == "" {
		return nil, errors.New("sdp: ticketID and attachment ID are required")
	}
	cli, err := s.downloadClientForToken(userToken)
	if err != nil {
		return nil, err
	}
	resp, err := cli.Requests.DownloadAttachment(ctx, ticketID, att.ID)
	if err != nil {
		return nil, err
	}
	return buildDownloadedFile(resp, att.Name, att.ContentType, "", fallbackAttachmentName(att.ID)), nil
}

// DownloadTaskAttachment downloads an attachment belonging to a request task using the technician's authtoken.
func (s *Service) DownloadTaskAttachment(
	ctx context.Context,
	userToken string,
	ticketID string,
	taskID string,
	att sdp.Attachment,
) (*DownloadedFile, error) {
	if err := CheckAttachmentSizeLimit(att); err != nil {
		return nil, err
	}

	if strings.TrimSpace(att.ContentURL) != "" {
		if safeURL, err := s.resolveSafeDownloadURL(att.ContentURL); err == nil {
			return s.downloadViaClient(ctx, userToken, safeURL, att.Name, att.ContentType, fallbackAttachmentName(att.ID))
		}
	}

	if strings.TrimSpace(ticketID) == "" || strings.TrimSpace(taskID) == "" || strings.TrimSpace(att.ID) == "" {
		return nil, errors.New("sdp: ticketID, taskID, and attachment ID are required")
	}
	cli, err := s.downloadClientForToken(userToken)
	if err != nil {
		return nil, err
	}
	resp, err := cli.Requests.DownloadTaskAttachment(ctx, ticketID, taskID, att.ID)
	if err != nil {
		return nil, err
	}
	return buildDownloadedFile(resp, att.Name, att.ContentType, "", fallbackAttachmentName(att.ID)), nil
}

// DownloadURL downloads a SupportCenter-hosted binary resource by relative path or same-host URL
// (reusable for Conversation/Notification content_url attachments and Resolution attachments).
func (s *Service) DownloadURL(
	ctx context.Context,
	userToken string,
	rawURL string,
	preferredName string,
	fallbackContentType string,
) (*DownloadedFile, error) {
	safeURL, err := s.resolveSafeDownloadURL(rawURL)
	if err != nil {
		return nil, err
	}
	return s.downloadViaClient(ctx, userToken, safeURL, preferredName, fallbackContentType, "attachment")
}

// DownloadInlineImage downloads an inline HTML <img> source (either a data:image/* URI or
// a SupportCenter-hosted relative/same-host image path) using the technician's authtoken.
func (s *Service) DownloadInlineImage(
	ctx context.Context,
	userToken string,
	rawSrc string,
	imageIndex int,
) (*DownloadedFile, error) {
	trimmed := strings.TrimSpace(rawSrc)
	if trimmed == "" {
		return nil, errors.New("sdp: image source is empty")
	}
	if imageIndex < 1 {
		imageIndex = 1
	}
	defaultStem := fmt.Sprintf("inline_image_%d", imageIndex)

	if strings.HasPrefix(strings.ToLower(trimmed), "data:") {
		return decodeDataImageURI(trimmed, defaultStem)
	}

	safeURL, err := s.resolveSafeDownloadURL(trimmed)
	if err != nil {
		return nil, err
	}
	return s.downloadViaClient(ctx, userToken, safeURL, "", "", defaultStem)
}

func (s *Service) downloadViaClient(
	ctx context.Context,
	userToken string,
	safeURL string,
	preferredName string,
	fallbackContentType string,
	defaultStem string,
) (*DownloadedFile, error) {
	cli, err := s.downloadClientForToken(userToken)
	if err != nil {
		return nil, err
	}
	resp, err := cli.Download(ctx, safeURL)
	if err != nil {
		return nil, err
	}
	return buildDownloadedFile(resp, preferredName, fallbackContentType, safeURL, defaultStem), nil
}

// resolveSafeDownloadURL verifies that rawURL is either a relative path on the SupportCenter host
// or an http(s) URL matching s.baseURL's hostname, rewriting scheme/host to s.baseURL so credentials
// and network requests never leave the configured SupportCenter instance.
func (s *Service) resolveSafeDownloadURL(rawURL string) (string, error) {
	if s == nil || s.baseURL == "" {
		return "", errors.New("sdp: service baseURL is not configured")
	}
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || strings.HasPrefix(trimmed, "//") {
		return "", ErrDisallowedOrigin
	}

	baseParsed, err := url.Parse(s.baseURL)
	if err != nil || baseParsed.Host == "" {
		return "", errors.New("sdp: invalid configured baseURL")
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", ErrDisallowedOrigin
	}

	if parsed.Scheme != "" || parsed.Host != "" {
		scheme := strings.ToLower(parsed.Scheme)
		if scheme != "http" && scheme != "https" {
			return "", ErrDisallowedOrigin
		}
		if !strings.EqualFold(parsed.Hostname(), baseParsed.Hostname()) {
			return "", ErrDisallowedOrigin
		}
		rewritten := *parsed
		rewritten.Scheme = baseParsed.Scheme
		rewritten.Host = baseParsed.Host
		return rewritten.String(), nil
	}

	resolved := baseParsed.ResolveReference(parsed)
	if !strings.EqualFold(resolved.Host, baseParsed.Host) {
		return "", ErrDisallowedOrigin
	}
	return resolved.String(), nil
}

func decodeDataImageURI(rawURI string, defaultStem string) (*DownloadedFile, error) {
	commaIdx := strings.IndexByte(rawURI, ',')
	if commaIdx < 5 {
		return nil, ErrDisallowedOrigin
	}
	meta := rawURI[5:commaIdx]
	payload := rawURI[commaIdx+1:]

	parts := strings.Split(meta, ";")
	mediaType := strings.ToLower(strings.TrimSpace(parts[0]))
	if mediaType == "" || !strings.HasPrefix(mediaType, "image/") {
		return nil, ErrDisallowedOrigin
	}

	isBase64 := false
	for _, p := range parts[1:] {
		if strings.EqualFold(strings.TrimSpace(p), "base64") {
			isBase64 = true
			break
		}
	}

	var data []byte
	if isBase64 {
		cleaned := strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				return -1
			}
			return r
		}, payload)
		// Base64 encodes 3 bytes in 4 chars; guard against huge allocations upfront.
		if int64(len(cleaned))*3/4 > MaxTelegramDocumentBytes+1024 {
			return nil, ErrFileTooLarge
		}
		var err error
		data, err = base64.StdEncoding.DecodeString(cleaned)
		if err != nil {
			data, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(cleaned, "="))
			if err != nil {
				return nil, fmt.Errorf("sdp: invalid base64 data image: %w", err)
			}
		}
	} else {
		unescaped, err := url.PathUnescape(payload)
		if err != nil {
			return nil, fmt.Errorf("sdp: invalid data image encoding: %w", err)
		}
		data = []byte(unescaped)
	}

	if int64(len(data)) > MaxTelegramDocumentBytes {
		return nil, ErrFileTooLarge
	}
	if len(data) == 0 {
		return nil, errors.New("sdp: data image is empty")
	}

	filename := ensureExtension(defaultStem, mediaType)
	return &DownloadedFile{
		Data:        data,
		Filename:    filename,
		ContentType: mediaType,
	}, nil
}

func buildDownloadedFile(
	resp *sdp.DownloadResponse,
	preferredName string,
	fallbackContentType string,
	sourceURL string,
	defaultStem string,
) *DownloadedFile {
	if resp == nil {
		return &DownloadedFile{Filename: sanitizeFilename(defaultStem)}
	}

	contentType := normalizeMediaType(resp.ContentType)
	if contentType == "" || contentType == "application/octet-stream" {
		if fb := normalizeMediaType(fallbackContentType); fb != "" && fb != "application/octet-stream" {
			contentType = fb
		} else if len(resp.Data) > 0 {
			contentType = normalizeMediaType(http.DetectContentType(resp.Data))
		}
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	name := sanitizeFilename(preferredName)
	if name == "" {
		name = sanitizeFilename(resp.Filename)
	}
	if name == "" && sourceURL != "" {
		name = filenameFromURL(sourceURL)
	}
	if name == "" {
		if defaultStem == "" {
			defaultStem = "file"
		}
		name = ensureExtension(sanitizeFilename(defaultStem), contentType)
	} else if path.Ext(name) == "" {
		name = ensureExtension(name, contentType)
	}

	return &DownloadedFile{
		Data:        resp.Data,
		Filename:    name,
		ContentType: contentType,
	}
}

func fallbackAttachmentName(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return "attachment"
	}
	return "attachment_" + sanitizeFilename(id)
}

func filenameFromURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	base := sanitizeFilename(path.Base(u.Path))
	if base == "" || base == "." || base == "/" || strings.EqualFold(base, "download") || strings.EqualFold(base, "images") {
		return ""
	}
	if _, err := strconv.ParseInt(base, 10, 64); err == nil {
		return ""
	}
	return base
}

func sanitizeFilename(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = strings.ReplaceAll(raw, "\\", "/")
	base := path.Base(raw)
	var b strings.Builder
	for _, r := range base {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' || r == ':' || r == '"' {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.Trim(strings.TrimSpace(b.String()), ".")
	if cleaned == "" {
		return ""
	}
	return cleaned
}

func ensureExtension(stem string, mediaType string) string {
	ext := extensionForMediaType(mediaType)
	if ext == "" || strings.HasSuffix(strings.ToLower(stem), ext) {
		return stem
	}
	return stem + ext
}

func extensionForMediaType(mediaType string) string {
	switch normalizeMediaType(mediaType) {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "image/svg+xml":
		return ".svg"
	case "image/bmp":
		return ".bmp"
	case "application/pdf":
		return ".pdf"
	case "text/plain":
		return ".txt"
	case "text/csv":
		return ".csv"
	case "application/json":
		return ".json"
	case "application/zip":
		return ".zip"
	default:
		if exts, err := mime.ExtensionsByType(mediaType); err == nil && len(exts) > 0 {
			return exts[0]
		}
		return ""
	}
}

func normalizeMediaType(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if mt, _, err := mime.ParseMediaType(raw); err == nil {
		return strings.ToLower(strings.TrimSpace(mt))
	}
	if idx := strings.IndexByte(raw, ';'); idx >= 0 {
		raw = raw[:idx]
	}
	return strings.ToLower(strings.TrimSpace(raw))
}

type maxBytesRoundTripper struct {
	base     http.RoundTripper
	maxBytes int64
}

func (rt *maxBytesRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	base := rt.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if rt.maxBytes > 0 && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if resp.ContentLength > rt.maxBytes {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("%w (%d bytes)", ErrFileTooLarge, resp.ContentLength)
		}
		resp.Body = &maxBytesReadCloser{
			rc:  resp.Body,
			max: rt.maxBytes,
		}
	}
	return resp, nil
}

type maxBytesReadCloser struct {
	rc    io.ReadCloser
	max   int64
	total int64
}

func (r *maxBytesReadCloser) Read(p []byte) (int, error) {
	if r.total > r.max {
		return 0, ErrFileTooLarge
	}
	remaining := r.max - r.total + 1
	if int64(len(p)) > remaining {
		p = p[:remaining]
	}
	n, err := r.rc.Read(p)
	r.total += int64(n)
	if r.total > r.max {
		return 0, ErrFileTooLarge
	}
	return n, err
}

func (r *maxBytesReadCloser) Close() error {
	return r.rc.Close()
}
