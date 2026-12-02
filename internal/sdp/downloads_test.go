package sdp

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"

	sdpapi "github.com/s2gamb/bot-go/pkg/sdp"
)

func encodeTestPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	img.Set(0, 0, color.RGBA{R: 10, G: 120, B: 240, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestServiceDownloads_AuthMetadataAndLimits(t *testing.T) {
	ctx := context.Background()
	pngData := encodeTestPNG(t, 64, 48)
	tallPNG := encodeTestPNG(t, 10, 250) // 1:25 ratio (> 20:1 Telegram photo limit)
	pdfData := []byte("%PDF-1.4\n%sample pdf\n")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("authtoken") != "tech-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"response_status":{"status_code":4001,"status":"failed","messages":[{"message":"Invalid authtoken"}]}}`))
			return
		}
		switch r.URL.Path {
		case "/api/v3/requests/606/attachments/901/download":
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("Content-Disposition", `attachment; filename="report.pdf"`)
			_, _ = w.Write(pdfData)
		case "/api/v3/requests/606/tasks/55/attachments/902/download":
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Disposition", `attachment; filename="screen.png"`)
			_, _ = w.Write(pngData)
		case "/inline/WorkOrder/606/tall_capture.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(tallPNG)
		case "/api/v3/requests/images/77":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngData)
		case "/oversized-stream":
			w.Header().Set("Content-Type", "application/octet-stream")
			// Write 1024 bytes when custom round-tripper cap in subtest is 256 bytes
			_, _ = w.Write(bytes.Repeat([]byte("X"), 1024))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	svc, err := NewService(srv.URL, "svc-token", "udf_tg", false)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// 1. Request attachment download + PDF IsPhotoCompatible == false
	reqFile, err := svc.DownloadRequestAttachment(ctx, "tech-secret", "606", sdpapi.Attachment{
		ID:   "901",
		Name: "report.pdf",
	})
	if err != nil {
		t.Fatalf("DownloadRequestAttachment: %v", err)
	}
	if reqFile.Filename != "report.pdf" || !bytes.Equal(reqFile.Data, pdfData) || reqFile.IsPhotoCompatible() {
		t.Fatalf("unexpected PDF file result: name=%q photo=%v", reqFile.Filename, reqFile.IsPhotoCompatible())
	}

	// 2. Task attachment download + normal PNG IsPhotoCompatible == true
	taskFile, err := svc.DownloadTaskAttachment(ctx, "tech-secret", "606", "55", sdpapi.Attachment{
		ID: "902",
	})
	if err != nil {
		t.Fatalf("DownloadTaskAttachment: %v", err)
	}
	if taskFile.Filename != "screen.png" || !taskFile.IsPhotoCompatible() {
		t.Fatalf("expected photo-compatible screen.png, got name=%q type=%q photo=%v", taskFile.Filename, taskFile.ContentType, taskFile.IsPhotoCompatible())
	}

	// 3. Inline image download with URL basename extraction + tall screenshot rejected by IsPhotoCompatible
	inlineTall, err := svc.DownloadInlineImage(ctx, "tech-secret", "/inline/WorkOrder/606/tall_capture.png", 1)
	if err != nil {
		t.Fatalf("DownloadInlineImage(tall): %v", err)
	}
	if inlineTall.Filename != "tall_capture.png" {
		t.Fatalf("expected filename tall_capture.png from URL path, got %q", inlineTall.Filename)
	}
	if inlineTall.IsPhotoCompatible() {
		t.Fatal("expected tall 1:25 screenshot to return IsPhotoCompatible() == false so sendDocument is used")
	}

	// 4. Inline image from numeric ID endpoint synthesizes extension cleanly
	inlineNum, err := svc.DownloadInlineImage(ctx, "tech-secret", "/api/v3/requests/images/77", 2)
	if err != nil {
		t.Fatalf("DownloadInlineImage(numeric): %v", err)
	}
	if inlineNum.Filename != "inline_image_2.png" || !inlineNum.IsPhotoCompatible() {
		t.Fatalf("expected synthesized inline_image_2.png, got %q (photo=%v)", inlineNum.Filename, inlineNum.IsPhotoCompatible())
	}

	// 5. Base64 data:image/png URI decoding
	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngData)
	dataFile, err := svc.DownloadInlineImage(ctx, "tech-secret", dataURI, 3)
	if err != nil {
		t.Fatalf("DownloadInlineImage(data URI): %v", err)
	}
	if dataFile.Filename != "inline_image_3.png" || !dataFile.IsPhotoCompatible() {
		t.Fatalf("unexpected data URI file: name=%q photo=%v", dataFile.Filename, dataFile.IsPhotoCompatible())
	}

	// 6. Pre-check rejects Attachment.Size > 50 MB without hitting HTTP
	_, err = svc.DownloadRequestAttachment(ctx, "tech-secret", "606", sdpapi.Attachment{
		ID:   "999",
		Name: "huge.iso",
		Size: &sdpapi.AttachmentSize{DisplayValue: "60 MB", Value: "62914560"},
	})
	if !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("expected ErrFileTooLarge on pre-check, got: %v", err)
	}

	// 7. Streaming cutoff enforces maxBytes even when Content-Length is chunked/unknown
	smallCapSvc, err := NewService(srv.URL, "svc-token", "udf_tg", false)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	smallCapSvc.downloadClient = &http.Client{
		Transport: &maxBytesRoundTripper{
			base:     http.DefaultTransport,
			maxBytes: 256,
		},
	}
	_, err = smallCapSvc.DownloadURL(ctx, "tech-secret", "/oversized-stream", "dump.bin", "")
	if !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("expected ErrFileTooLarge from streaming limit reader, got: %v", err)
	}

	// 8. Disallowed external origins & non-HTTP schemes are blocked (SSRF protection)
	for _, badURL := range []string{
		"https://evil.example.com/pixel.png",
		"//evil.example.com/pixel.png",
		"cid:image001.png@01DA",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"data:text/html;base64,PHNjcmlwdD4=",
	} {
		if _, err := svc.DownloadInlineImage(ctx, "tech-secret", badURL, 1); !errors.Is(err, ErrDisallowedOrigin) {
			t.Errorf("expected ErrDisallowedOrigin for %q, got %v", badURL, err)
		}
	}

	// 9. Auth error propagates to IsAuthError
	_, err = svc.DownloadRequestAttachment(ctx, "wrong-token", "606", sdpapi.Attachment{ID: "901"})
	if !IsAuthError(err) {
		t.Fatalf("expected IsAuthError=true for invalid authtoken, got: %v", err)
	}
}
