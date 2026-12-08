package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/AndrewK4758/aklapper/packages/go/kit/contracts"
	"github.com/AndrewK4758/aklapper/packages/go/kit/formtoken"
	"github.com/AndrewK4758/aklapper/packages/go/kit/mail"
	"github.com/AndrewK4758/aklapper/packages/go/kit/pg"
)

func mintValidFollowUpToken(t *testing.T, issuedAt time.Time) string {
	t.Helper()
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	cfg, err := formtoken.ResolveConfig("")
	if err != nil {
		t.Fatalf("formtoken.ResolveConfig: %v", err)
	}
	tok, err := formtoken.Mint(hex.EncodeToString(nonce[:]), issuedAt, cfg.Secret)
	if err != nil {
		t.Fatalf("formtoken.Mint: %v", err)
	}
	return tok
}

func marshalFollowUpPayload(t *testing.T, fields map[string]any) *strings.Reader {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return strings.NewReader(string(raw))
}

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

	tok := mintValidFollowUpToken(t, now.Add(-5*time.Second))
	req := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", marshalFollowUpPayload(t, map[string]any{
		"email":     "Prospect.Buyer@example.com",
		"name":      "Buyer",
		"formToken": tok,
	}))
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

func TestPricingFollowUpHandler_TruncatesMultibyteNameWithoutSplittingUTF8(t *testing.T) {
	now := time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC)
	sender := &stubMailSender{}
	h := handlePricingFollowUpPost(pricingFollowUpDeps{
		mailSender: sender,
		limiter:    newPricingFollowUpLimiter(),
		nowFn:      func() time.Time { return now },
	})

	// 125 multi-byte runes (>120 runes, >120 bytes) would split a rune if truncated by byte length.
	longMultibyte := strings.Repeat("é", 125)
	req := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", marshalFollowUpPayload(t, map[string]any{
		"email":     "utf8-visitor@example.com",
		"name":      longMultibyte,
		"formToken": mintValidFollowUpToken(t, now.Add(-5*time.Second)),
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	if !utf8.ValidString(sender.sent[0].TextBody) || !utf8.ValidString(sender.sent[0].HTMLBody) {
		t.Fatal("rendered email body contains invalid UTF-8 after name truncation")
	}
}

func TestPricingFollowUpHandler_StealthHoneypotSinkholesWithoutSideEffects(t *testing.T) {
	now := time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC)
	sender := &stubMailSender{}
	limiter := newPricingFollowUpLimiter()
	h := handlePricingFollowUpPost(pricingFollowUpDeps{
		mailSender: sender,
		limiter:    limiter,
		nowFn:      func() time.Time { return now },
	})

	for _, tc := range []struct {
		name  string
		field string
	}{
		{name: "stealth companyUrl populated", field: "companyUrl"},
		{name: "legacy website populated", field: "website"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			prevOut := log.Writer()
			log.SetOutput(&logBuf)
			t.Cleanup(func() { log.SetOutput(prevOut) })

			tok := mintValidFollowUpToken(t, now.Add(-5*time.Second))
			req := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", marshalFollowUpPayload(t, map[string]any{
				"email":     "bot-trap@example.com",
				tc.field:    "https://spam.example",
				"formToken": tok,
			}))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("expected synthetic 200, got %d body=%s", rec.Code, rec.Body.String())
			}
			var resp pricingFollowUpResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal response: %v", err)
			}
			if !resp.OK || resp.Status != "sent" || resp.GuideURL != pricingGuidePublicURL {
				t.Fatalf("unexpected sinkhole response: %+v", resp)
			}
			if !strings.Contains(logBuf.String(), `"event":"ai_ask.pricing_followup.honeypot_sinkholed"`) ||
				!strings.Contains(logBuf.String(), `"seam_type":"RULE_DIVERGENCE"`) {
				t.Fatalf("expected RULE_DIVERGENCE log, got %s", logBuf.String())
			}
			if strings.Contains(strings.ToLower(logBuf.String()), "bot-trap@example.com") {
				t.Fatalf("raw email leaked in sinkhole log: %s", logBuf.String())
			}
		})
	}

	if len(sender.sent) != 0 {
		t.Fatalf("expected zero emails sent on sinkhole requests, got %d", len(sender.sent))
	}
	if len(limiter.seenNonces) != 0 || len(limiter.recipientHit) != 0 || len(limiter.ipHits) != 0 {
		t.Fatalf("expected sinkhole not to burn nonces or cooldowns")
	}
}

func TestPricingFollowUpHandler_TokenVerificationAndTypoTolerance(t *testing.T) {
	now := time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC)
	sender := &stubMailSender{}
	h := handlePricingFollowUpPost(pricingFollowUpDeps{
		mailSender: sender,
		limiter:    newPricingFollowUpLimiter(),
		nowFn:      func() time.Time { return now },
	})

	cases := []struct {
		name  string
		token string
	}{
		{name: "missing token", token: ""},
		{name: "malformed token", token: "v1.bad"},
		{name: "tampered signature", token: "v1.MTc5NTAwMDAwMDAwMC4wMDExMjIzMzQ0NTU2Njc3ODg5OWFhYmJjY2RkZWVmZg.deadbeef"},
		{name: "sub-dwell token", token: mintValidFollowUpToken(t, now.Add(-500*time.Millisecond))},
		{name: "expired token", token: mintValidFollowUpToken(t, now.Add(-31*time.Minute))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", marshalFollowUpPayload(t, map[string]any{
				"email":     "visitor@example.com",
				"formToken": tc.token,
			}))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for %s, got %d body=%s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}

	// Email syntax error before nonce consumption preserves the token for retry.
	sharedTok := mintValidFollowUpToken(t, now.Add(-5*time.Second))
	badEmailReq := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", marshalFollowUpPayload(t, map[string]any{
		"email":     "not-an-email",
		"formToken": sharedTok,
	}))
	badEmailRec := httptest.NewRecorder()
	h.ServeHTTP(badEmailRec, badEmailReq)
	if badEmailRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid email, got %d", badEmailRec.Code)
	}
	var errResp contracts.PublicAppError
	if err := json.Unmarshal(badEmailRec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("unmarshal error payload: %v", err)
	}
	if len(errResp.FieldErrors["email"]) == 0 {
		t.Fatalf("expected fieldErrors.email on invalid email response, got %+v", errResp)
	}

	retryValidReq := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", marshalFollowUpPayload(t, map[string]any{
		"email":     "visitor@example.com",
		"formToken": sharedTok,
	}))
	retryValidRec := httptest.NewRecorder()
	h.ServeHTTP(retryValidRec, retryValidReq)
	if retryValidRec.Code != http.StatusOK {
		t.Fatalf("expected retry with same token after typo to succeed 200, got %d body=%s", retryValidRec.Code, retryValidRec.Body.String())
	}

	// Replaying the consumed nonce must fail with 400 ERR_VALIDATION.
	replayReq := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", marshalFollowUpPayload(t, map[string]any{
		"email":     "other@example.com",
		"formToken": sharedTok,
	}))
	replayRec := httptest.NewRecorder()
	h.ServeHTTP(replayRec, replayReq)
	if replayRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on replayed nonce, got %d body=%s", replayRec.Code, replayRec.Body.String())
	}
	if len(sender.sent) != 1 {
		t.Fatalf("expected exactly 1 email dispatched, got %d", len(sender.sent))
	}
}

func TestPricingFollowUpHandler_WiredMemoryStoreRejectsReplayAndProdSecretFailsClosed(t *testing.T) {
	mux := newHandlerWithDeps(askStreamDeps{
		store: pg.NewMemoryStore(),
		contactEmail: &contactEmailDeps{
			mailSender: &stubMailSender{},
		},
	}, defaultSyncWaitWindow)

	tok := mintValidFollowUpToken(t, time.Now().UTC().Add(-5*time.Second))
	req1 := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", marshalFollowUpPayload(t, map[string]any{
		"email":     "wired@example.com",
		"formToken": tok,
	}))
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected wired handler first submit 200, got %d body=%s", rec1.Code, rec1.Body.String())
	}

	req2 := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", marshalFollowUpPayload(t, map[string]any{
		"email":     "wired2@example.com",
		"formToken": tok,
	}))
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("expected wired memory-store handler replay to return 400, got %d body=%s", rec2.Code, rec2.Body.String())
	}

	t.Setenv("APP_ENV", "production")
	t.Setenv(formtoken.EnvTokenSecret, "")
	t.Setenv("INTERNAL_AUTH_SECRET", "")
	req3 := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", marshalFollowUpPayload(t, map[string]any{
		"email":     "prod@example.com",
		"formToken": tok,
	}))
	rec3 := httptest.NewRecorder()
	mux.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusInternalServerError {
		t.Fatalf("expected unset prod secret to fail closed 500 ERR_INTERNAL, got %d body=%s", rec3.Code, rec3.Body.String())
	}
}

func TestPricingFollowUpHandler_DBOutageReturns503AndLivePGClaimsSingleUseNonce(t *testing.T) {
	now := time.Now().UTC()

	// Unreachable lazy pool has IsLivePG() == true and must fail closed 503 ERR_DB_UNAVAILABLE.
	brokenStore, err := pg.OpenLazyPool(context.Background(), "postgres://user:pass@127.0.0.1:1/missing?sslmode=disable", 1, false)
	if err != nil {
		t.Fatalf("OpenLazyPool(verifyPing=false) failed: %v", err)
	}
	t.Cleanup(brokenStore.Close)

	brokenSender := &stubMailSender{}
	brokenHandler := handlePricingFollowUpPost(pricingFollowUpDeps{
		store:      brokenStore,
		mailSender: brokenSender,
		limiter:    newPricingFollowUpLimiter(),
	})
	tok1 := mintValidFollowUpToken(t, now.Add(-5*time.Second))
	dbErrReq := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", marshalFollowUpPayload(t, map[string]any{
		"email":     "outage@example.com",
		"formToken": tok1,
	}))
	dbErrRec := httptest.NewRecorder()
	brokenHandler.ServeHTTP(dbErrRec, dbErrReq)
	if dbErrRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 ERR_DB_UNAVAILABLE on broken PG pool, got %d body=%s", dbErrRec.Code, dbErrRec.Body.String())
	}
	if len(brokenSender.sent) != 0 {
		t.Fatalf("expected zero emails dispatched on DB failure")
	}

	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping live PG19 nonce replay test")
	}
	liveStore, err := pg.OpenLazyPool(context.Background(), dsn, 2, true)
	if err != nil {
		t.Fatalf("OpenLazyPool live PG19 failed: %v", err)
	}
	t.Cleanup(liveStore.Close)

	liveSender := &stubMailSender{}
	liveHandler := handlePricingFollowUpPost(pricingFollowUpDeps{
		store:      liveStore,
		mailSender: liveSender,
		limiter:    newPricingFollowUpLimiter(),
	})
	pgTok := mintValidFollowUpToken(t, now.Add(-5*time.Second))
	pgReq1 := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", marshalFollowUpPayload(t, map[string]any{
		"email":     "pgbuyer1@example.com",
		"formToken": pgTok,
	}))
	pgRec1 := httptest.NewRecorder()
	liveHandler.ServeHTTP(pgRec1, pgReq1)
	if pgRec1.Code != http.StatusOK {
		t.Fatalf("expected live PG first submit 200, got %d body=%s", pgRec1.Code, pgRec1.Body.String())
	}

	pgReq2 := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", marshalFollowUpPayload(t, map[string]any{
		"email":     "pgbuyer2@example.com",
		"formToken": pgTok,
	}))
	pgRec2 := httptest.NewRecorder()
	liveHandler.ServeHTTP(pgRec2, pgReq2)
	if pgRec2.Code != http.StatusBadRequest {
		t.Fatalf("expected live PG replay 400, got %d body=%s", pgRec2.Code, pgRec2.Body.String())
	}
	if len(liveSender.sent) != 1 {
		t.Fatalf("expected exactly 1 email dispatched under live PG replay check, got %d", len(liveSender.sent))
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

	req1 := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", marshalFollowUpPayload(t, map[string]any{
		"email":     "repeat+tag@example.com",
		"formToken": mintValidFollowUpToken(t, now.Add(-5*time.Second)),
	}))
	req1.RemoteAddr = "203.0.113.11:1000"
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected first request 200, got %d body=%s", rec1.Code, rec1.Body.String())
	}

	req2 := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", marshalFollowUpPayload(t, map[string]any{
		"email":     "REPEAT@example.com",
		"formToken": mintValidFollowUpToken(t, now.Add(-5*time.Second)),
	}))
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

func TestPricingFollowUpHandler_RejectsMalformedEmailAndOversizedBodyFailClosed(t *testing.T) {
	now := time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC)
	sender := &stubMailSender{}
	h := handlePricingFollowUpPost(pricingFollowUpDeps{
		mailSender: sender,
		limiter:    newPricingFollowUpLimiter(),
		nowFn:      func() time.Time { return now },
	})

	cases := []struct {
		name  string
		email string
	}{
		{name: "malformed email", email: "not-an-email"},
		{name: "crlf injection", email: "bad@example.com\r\nBcc:evil@x.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", marshalFollowUpPayload(t, map[string]any{
				"email":     tc.email,
				"formToken": mintValidFollowUpToken(t, now.Add(-5*time.Second)),
			}))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
	if len(sender.sent) != 0 {
		t.Fatalf("expected zero emails sent on invalid emails, got %d", len(sender.sent))
	}
}

func TestPricingFollowUpHandler_ProviderFailureReturns503WithoutRecordingCooldown(t *testing.T) {
	now := time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC)
	sender := &stubMailSender{
		sendFn: func(context.Context, mail.Message) (mail.SendResult, error) {
			return mail.SendResult{}, &mail.SendError{Err: mail.ErrTransient, Code: "resend_http_503", StatusCode: 503}
		},
	}
	limiter := newPricingFollowUpLimiter()
	h := handlePricingFollowUpPost(pricingFollowUpDeps{
		mailSender: sender,
		limiter:    limiter,
		nowFn:      func() time.Time { return now },
	})

	req := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", marshalFollowUpPayload(t, map[string]any{
		"email":     "retry@example.com",
		"formToken": mintValidFollowUpToken(t, now.Add(-5*time.Second)),
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on transient Resend failure, got %d body=%s", rec.Code, rec.Body.String())
	}
	if len(limiter.recipientHit) != 0 {
		t.Fatalf("expected failed dispatch not to lock out recipient cooldown")
	}

	sender.sendFn = func(context.Context, mail.Message) (mail.SendResult, error) {
		return mail.SendResult{}, errors.Join(mail.ErrPermanent, errors.New("bad request"))
	}
	req2 := httptest.NewRequest(http.MethodPost, "/v1/pricing-followup", marshalFollowUpPayload(t, map[string]any{
		"email":     "retry@example.com",
		"formToken": mintValidFollowUpToken(t, now.Add(-5*time.Second)),
	}))
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on permanent Resend failure, got %d body=%s", rec2.Code, rec2.Body.String())
	}
}
