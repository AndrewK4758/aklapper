package mail

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestResendSender_ValidPDFAttachmentSerialized(t *testing.T) {
	var captured map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"re_att_123"}`))
	}))
	defer srv.Close()

	sender := NewResendSender("re_test_valid_key")
	sender.Endpoint = srv.URL

	pdfBytes := []byte("%PDF-1.4\n%fake-pdf-payload")
	res, err := sender.Send(context.Background(), Message{
		From:     DefaultFromAddress,
		To:       "client@example.com",
		Subject:  "Pricing Guide",
		HTMLBody: "<p>Attached.</p>",
		TextBody: "Attached.",
		Attachments: []Attachment{
			{
				Filename:    "andrew-klapper-pricing-guide.pdf",
				ContentType: "application/pdf",
				Content:     pdfBytes,
			},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ProviderMessageID != "re_att_123" {
		t.Fatalf("expected provider id re_att_123, got %q", res.ProviderMessageID)
	}

	rawAtts, ok := captured["attachments"].([]any)
	if !ok || len(rawAtts) != 1 {
		t.Fatalf("expected 1 attachment in payload, got %#v", captured["attachments"])
	}
	att := rawAtts[0].(map[string]any)
	if att["filename"] != "andrew-klapper-pricing-guide.pdf" {
		t.Fatalf("unexpected filename: %v", att["filename"])
	}
	if att["content_type"] != "application/pdf" {
		t.Fatalf("unexpected content_type: %v", att["content_type"])
	}
	decoded, err := base64.StdEncoding.DecodeString(att["content"].(string))
	if err != nil || !bytes.Equal(decoded, pdfBytes) {
		t.Fatalf("decoded attachment mismatch: err=%v bytes=%q", err, decoded)
	}
}

func TestResendSender_NilAttachmentsOmitsKey(t *testing.T) {
	var captured map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"re_no_att"}`))
	}))
	defer srv.Close()

	sender := NewResendSender("re_test_valid_key")
	sender.Endpoint = srv.URL

	_, err := sender.Send(context.Background(), Message{
		From:     DefaultFromAddress,
		To:       "client@example.com",
		Subject:  "Hello",
		HTMLBody: "<p>Hi</p>",
		TextBody: "Hi",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, exists := captured["attachments"]; exists {
		t.Fatalf("expected attachments key omitted when nil, got %#v", captured["attachments"])
	}
}

func TestResendSender_InvalidAttachmentsRejectedFailClosedWithSeamLog(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"should_not_run"}`))
	}))
	defer srv.Close()

	sender := NewResendSender("re_test_valid_key")
	sender.Endpoint = srv.URL

	oversized := make([]byte, MaxAttachmentBytes+1)
	cases := []struct {
		name string
		att  Attachment
	}{
		{name: "empty content", att: Attachment{Filename: "guide.pdf", ContentType: "application/pdf", Content: nil}},
		{name: "oversized", att: Attachment{Filename: "guide.pdf", ContentType: "application/pdf", Content: oversized}},
		{name: "path traversal", att: Attachment{Filename: "../secret.pdf", ContentType: "application/pdf", Content: []byte("%PDF")}},
		{name: "crlf filename", att: Attachment{Filename: "guide.pdf\r\nX-Bad: 1", ContentType: "application/pdf", Content: []byte("%PDF")}},
		{name: "wrong mime", att: Attachment{Filename: "guide.html", ContentType: "text/html", Content: []byte("<html>")}},
	}

	var logBuf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logBuf.Reset()
			_, err := sender.Send(context.Background(), Message{
				From:        DefaultFromAddress,
				To:          "client@example.com",
				Subject:     "Pricing",
				HTMLBody:    "<p>Body</p>",
				TextBody:    "Body",
				Attachments: []Attachment{tc.att},
			})
			if !errors.Is(err, ErrPermanent) {
				t.Fatalf("expected ErrPermanent, got %v", err)
			}
			if ErrorCode(err) != "invalid_attachment" {
				t.Fatalf("expected invalid_attachment code, got %q", ErrorCode(err))
			}
			logged := logBuf.String()
			if !strings.Contains(logged, `"seam_type":"UNSOUND_CONDITION"`) || !strings.Contains(logged, `"event":"mail.resend.invalid_attachment"`) {
				t.Fatalf("expected UNSOUND_CONDITION seam log, got: %s", logged)
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatalf("expected zero outbound HTTP requests on invalid attachments, got %d", calls.Load())
	}
}
