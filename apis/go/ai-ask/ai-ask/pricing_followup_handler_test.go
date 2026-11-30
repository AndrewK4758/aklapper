package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AndrewK4758/aklapper/packages/go/kit/mail"
)

func TestPricingFollowUpHandler_ValidRequestSendsPDFAndLogsAuditWithoutPII(t *testing.T) {
	now := time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC)
	sender := &stubMailSender{}
	h := handlePricingFollowUpPost(pricingFollowUpDeps{
		mailSender: sender,
		limiter:    newPricingFollowUpLimiter(),
		nowFn:      func() time.Time { return now },
	})

	var logBuf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(prevOut) })

	req := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup",
		strings.NewReader(`{"email":"Prospect.Buyer@example.com","name":"Buyer"}`))
	req.RemoteAddr = "203.0.113.10:54321"
	req.Header.Set("X-Correlation-Id", "corr-pf-1")
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var resp pricingFollowUpResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !resp.OK || resp.Status != "sent" || resp.GuideURL != pricingGuidePublicURL {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("expected 1 email sent, got %d", len(sender.sent))
	}
	msg := sender.sent[0]
	if len(msg.Attachments) != 1 || msg.Attachments[0].Filename != pricingGuidePDFFilename {
		t.Fatalf("expected pricing guide PDF attachment, got %+v", msg.Attachments)
	}
	if !strings.Contains(msg.HTMLBody, pricingGuidePublicURL) {
		t.Fatalf("expected hosted link in HTML body")
	}

	logged := logBuf.String()
	if !strings.Contains(logged, `"event":"ai_ask.pricing_followup.dispatched"`) ||
		!strings.Contains(logged, `"seam_type":"DELTA_AUDIT_GAP"`) {
		t.Fatalf("expected DELTA_AUDIT_GAP audit log, got: %s", logged)
	}
	if strings.Contains(strings.ToLower(logged), "prospect.buyer@example.com") {
		t.Fatalf("raw email PII leaked into structured log: %s", logged)
	}
}

func TestPricingFollowUpHandler_RateLimitsRepeatRecipientAndIP(t *testing.T) {
	now := time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC)
	sender := &stubMailSender{}
	h := handlePricingFollowUpPost(pricingFollowUpDeps{
		mailSender: sender,
		limiter:    newPricingFollowUpLimiter(),
		nowFn:      func() time.Time { return now },
	})

	// First request succeeds.
	req1 := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup",
		strings.NewReader(`{"email":"repeat+tag@example.com"}`))
	req1.RemoteAddr = "203.0.113.11:1000"
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected first request 200, got %d", rec1.Code)
	}

	// Second request for normalized same recipient within 24h returns 429 with Retry-After.
	req2 := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup",
		strings.NewReader(`{"email":"REPEAT@example.com"}`))
	req2.RemoteAddr = "203.0.113.12:2000"
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on repeat recipient, got %d", rec2.Code)
	}
	if rec2.Header().Get("Retry-After") == "" {
		t.Fatalf("expected Retry-After header on 429")
	}
	if len(sender.sent) != 1 {
		t.Fatalf("expected zero additional sends on rate limit, got %d", len(sender.sent))
	}
}

func TestPricingFollowUpHandler_RejectsInvalidEmailAndHoneypotFailClosed(t *testing.T) {
	sender := &stubMailSender{}
	h := handlePricingFollowUpPost(pricingFollowUpDeps{
		mailSender: sender,
		limiter:    newPricingFollowUpLimiter(),
	})

	cases := []struct {
		name string
		body string
	}{
		{name: "malformed email", body: `{"email":"not-an-email"}`},
		{name: "crlf injection", body: `{"email":"bad@example.com\r\nBcc:evil@x.com"}`},
		{name: "honeypot populated", body: `{"email":"good@example.com","website":"https://spam.example"}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
	if len(sender.sent) != 0 {
		t.Fatalf("expected zero emails sent on invalid/honeypot payloads, got %d", len(sender.sent))
	}
}

func TestPricingFollowUpHandler_ProviderFailureReturns503WithoutRecordingCooldown(t *testing.T) {
	sender := &stubMailSender{
		sendFn: func(context.Context, mail.Message) (mail.SendResult, error) {
			return mail.SendResult{}, &mail.SendError{Err: mail.ErrTransient, Code: "resend_http_503", StatusCode: 503}
		},
	}
	limiter := newPricingFollowUpLimiter()
	h := handlePricingFollowUpPost(pricingFollowUpDeps{
		mailSender: sender,
		limiter:    limiter,
	})

	req := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup",
		strings.NewReader(`{"email":"retry@example.com"}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on transient Resend failure, got %d", rec.Code)
	}
	if len(limiter.recipientHit) != 0 {
		t.Fatalf("expected failed dispatch not to lock out recipient cooldown")
	}

	// Permanent error returns 502.
	sender.sendFn = func(context.Context, mail.Message) (mail.SendResult, error) {
		return mail.SendResult{}, errors.Join(mail.ErrPermanent, errors.New("bad request"))
	}
	req2 := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup",
		strings.NewReader(`{"email":"retry@example.com"}`))
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on permanent Resend failure, got %d", rec2.Code)
	}
}
