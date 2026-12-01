package main

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/AndrewK4758/aklapper/packages/go/kit/pg"
)

const contactUnitSecret = "unit-portal-api-contact-secret-0123456789"

func captureSeamLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(orig) })
	return &buf
}

func TestSubmitContactRejectsMissingTamperedAndFastFormTokens(t *testing.T) {
	t.Setenv("CONTACT_FORM_TOKEN_SECRET", "")
	t.Setenv("CONTACT_MIN_DWELL_MS", "")
	logs := captureSeamLogs(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	srv := newContactServiceServer(portalServiceDeps{
		store:          pg.NewMemoryStore(),
		explicitSecret: contactUnitSecret,
		nowFn:          func() time.Time { return now },
	})

	valid := mintTestContactFormToken(contactUnitSecret, now.Add(-3*time.Second), randomTestNonceHex(t))
	cases := map[string]string{
		"missing_token":     "",
		"invalid_signature": valid[:len(valid)-2] + "AA",
		"dwell_too_short":   mintTestContactFormToken(contactUnitSecret, now.Add(-900*time.Millisecond), randomTestNonceHex(t)),
		"expired_token":     mintTestContactFormToken(contactUnitSecret, now.Add(-31*time.Minute), randomTestNonceHex(t)),
	}
	for reason, token := range cases {
		err := srv.enforceContactFormToken(context.Background(), token, "corr-unit-token")
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("%s: expected CodeInvalidArgument, got %v", reason, err)
		}
		if !strings.Contains(logs.String(), `"reason":"`+reason+`"`) {
			t.Fatalf("%s: expected token_rejected seam with reason, logs=%s", reason, logs.String())
		}
	}
	if !strings.Contains(logs.String(), `"event":"portal.contact.token_rejected"`) ||
		!strings.Contains(logs.String(), `"seam_type":"BOUNDARY_FAULT"`) {
		t.Fatalf("expected BOUNDARY_FAULT token_rejected seam, logs=%s", logs.String())
	}
	if strings.Contains(logs.String(), "198.51.100.23") {
		t.Fatal("seam logs must never contain the raw client IP")
	}
}

func TestEnforceContactFormTokenFailsClosedOnNonceClaimStoreError(t *testing.T) {
	t.Setenv("CONTACT_FORM_TOKEN_SECRET", "")
	t.Setenv("CONTACT_MIN_DWELL_MS", "")
	logs := captureSeamLogs(t)
	deadStore, err := pg.OpenLazyPool(context.Background(), "postgres://portal_app:x@127.0.0.1:1/aklapper?sslmode=disable&connect_timeout=1", 1, false)
	if err != nil {
		t.Fatalf("open lazy pool: %v", err)
	}
	now := time.Now().UTC()
	srv := &contactServiceServer{deps: portalServiceDeps{
		store:          deadStore,
		explicitSecret: contactUnitSecret,
		nowFn:          func() time.Time { return now },
	}}
	token := mintTestContactFormToken(contactUnitSecret, now.Add(-3*time.Second), randomTestNonceHex(t))
	submitErr := srv.enforceContactFormToken(context.Background(), token, "corr-unit-store")
	if submitErr == nil {
		t.Fatal("expected the nonce claim to fail closed when the store errors")
	}
	if !strings.Contains(logs.String(), `"event":"portal.contact.rate_limit_store_error"`) ||
		!strings.Contains(logs.String(), `"seam_type":"DELTA_AUDIT_GAP"`) {
		t.Fatalf("expected DELTA_AUDIT_GAP store error seam, logs=%s", logs.String())
	}
}

func TestEnforceContactRateLimitsFailsClosedOnStoreError(t *testing.T) {
	logs := captureSeamLogs(t)
	deadStore, err := pg.OpenLazyPool(context.Background(), "postgres://portal_app:x@127.0.0.1:1/aklapper?sslmode=disable&connect_timeout=1", 1, false)
	if err != nil {
		t.Fatalf("open lazy pool: %v", err)
	}
	srv := &contactServiceServer{deps: portalServiceDeps{store: deadStore, explicitSecret: contactUnitSecret}}
	if err := srv.enforceContactRateLimits(context.Background(), "198.51.100.25", "corr-unit-windows"); err == nil {
		t.Fatal("expected rate-limit windows to fail closed when the store errors")
	}
	if !strings.Contains(logs.String(), `"event":"portal.contact.rate_limit_store_error"`) ||
		!strings.Contains(logs.String(), `"stage":"1m_ip"`) {
		t.Fatalf("expected DELTA_AUDIT_GAP store error seam for the first window, logs=%s", logs.String())
	}
}

func TestResolveContactRateLimitWindowDefaults(t *testing.T) {
	for _, name := range []string{
		"CONTACT_RATE_LIMIT_MAX",
		"CONTACT_RATE_LIMIT_HOUR_MAX",
		"CONTACT_RATE_LIMIT_DAY_MAX",
		"CONTACT_RATE_LIMIT_GLOBAL_HOUR_MAX",
	} {
		t.Setenv(name, "")
	}
	windows := resolveContactRateLimitWindows("203.0.113.9")
	want := []struct {
		label  string
		prefix string
		max    int
		window time.Duration
	}{
		{"1m_ip", "contact:ip:", 2, time.Minute},
		{"1h_ip", "contact:ip:1h:", 3, time.Hour},
		{"24h_ip", "contact:ip:24h:", 6, 24 * time.Hour},
		{"1h_global", "contact:global:1h", 25, time.Hour},
	}
	if len(windows) != len(want) {
		t.Fatalf("expected %d windows, got %d", len(want), len(windows))
	}
	for i, w := range want {
		got := windows[i]
		if got.label != w.label || !strings.HasPrefix(got.scopeKey, w.prefix) || got.max != w.max || got.window != w.window {
			t.Fatalf("window %d = %+v, want %+v", i, got, w)
		}
		if strings.Contains(got.scopeKey, "203.0.113.9") {
			t.Fatalf("scope key must hash the client IP: %s", got.scopeKey)
		}
	}

	t.Setenv("CONTACT_RATE_LIMIT_HOUR_MAX", "-1")
	t.Setenv("CONTACT_RATE_LIMIT_GLOBAL_HOUR_MAX", "7")
	windows = resolveContactRateLimitWindows("203.0.113.9")
	if windows[1].max != 3 || windows[3].max != 7 {
		t.Fatalf("expected invalid override to fall back and valid override to apply: %+v", windows)
	}
}
