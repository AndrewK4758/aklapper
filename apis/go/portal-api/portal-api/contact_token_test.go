package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Shared cross-language vector (mirrored in packages/node/runtime/tests/contact-form-token.spec.ts).
const (
	vectorSecret     = "contact-token-vector-secret"
	vectorIssuedAtMs = int64(1_795_000_000_000)
	vectorNonceHex   = "00112233445566778899aabbccddeeff"
	vectorToken      = "v1.MTc5NTAwMDAwMDAwMC4wMDExMjIzMzQ0NTU2Njc3ODg5OWFhYmJjY2RkZWVmZg.I2ei0hzp7Dc5SRceFhYWEXHU4NLDHO46vwK_7Knnkzg"
)

func mintTestContactFormToken(secret string, issuedAt time.Time, nonceHex string) string {
	payloadB64 := base64.RawURLEncoding.EncodeToString(
		[]byte(strconv.FormatInt(issuedAt.UnixMilli(), 10) + "." + nonceHex),
	)
	macB64 := base64.RawURLEncoding.EncodeToString(contactTokenMAC(secret, payloadB64))
	return contactTokenVersion + "." + payloadB64 + "." + macB64
}

func randomTestNonceHex(t *testing.T) string {
	t.Helper()
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return hex.EncodeToString(buf)
}

func vectorConfig() contactTokenConfig {
	return contactTokenConfig{secret: vectorSecret, ttl: defaultContactTokenTTL, minDwell: defaultContactMinDwell}
}

func TestContactFormTokenSharedVectorParity(t *testing.T) {
	issuedAt := time.UnixMilli(vectorIssuedAtMs)
	if got := mintTestContactFormToken(vectorSecret, issuedAt, vectorNonceHex); got != vectorToken {
		t.Fatalf("Go mint diverged from shared vector:\n got %s\nwant %s", got, vectorToken)
	}
	nonce, err := verifyContactFormToken(vectorToken, issuedAt.Add(3*time.Second), vectorConfig())
	if err != nil || nonce != vectorNonceHex {
		t.Fatalf("expected shared vector to verify, nonce=%q err=%v", nonce, err)
	}
}

func TestContactFormTokenRejectionReasons(t *testing.T) {
	issuedAt := time.UnixMilli(vectorIssuedAtMs)
	parts := strings.Split(vectorToken, ".")
	flipped := parts[2][:len(parts[2])-1] + "A"
	if strings.HasSuffix(parts[2], "A") {
		flipped = parts[2][:len(parts[2])-1] + "B"
	}
	cases := []struct {
		name   string
		token  string
		now    time.Time
		cfg    contactTokenConfig
		reason string
	}{
		{"missing", "  ", issuedAt.Add(3 * time.Second), vectorConfig(), "missing_token"},
		{"two segments", "v1.only", issuedAt.Add(3 * time.Second), vectorConfig(), "malformed_token"},
		{"unknown version", "v2." + parts[1] + "." + parts[2], issuedAt.Add(3 * time.Second), vectorConfig(), "malformed_token"},
		{"tampered mac", "v1." + parts[1] + "." + flipped, issuedAt.Add(3 * time.Second), vectorConfig(), "invalid_signature"},
		{"tampered payload", "v1." + parts[1] + "x." + parts[2], issuedAt.Add(3 * time.Second), vectorConfig(), "invalid_signature"},
		{"wrong secret", vectorToken, issuedAt.Add(3 * time.Second), contactTokenConfig{secret: "other", ttl: defaultContactTokenTTL, minDwell: defaultContactMinDwell}, "invalid_signature"},
		{"too fast", vectorToken, issuedAt.Add(900 * time.Millisecond), vectorConfig(), "dwell_too_short"},
		{"expired", vectorToken, issuedAt.Add(31 * time.Minute), vectorConfig(), "expired_token"},
		{"future beyond skew", vectorToken, issuedAt.Add(-6 * time.Second), vectorConfig(), "expired_token"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := verifyContactFormToken(tc.token, tc.now, tc.cfg)
			if got := contactTokenRejectionReason(err); got != tc.reason {
				t.Fatalf("reason = %q, want %q (err=%v)", got, tc.reason, err)
			}
		})
	}

	zeroDwell := vectorConfig()
	zeroDwell.minDwell = 0
	if _, err := verifyContactFormToken(vectorToken, issuedAt.Add(100*time.Millisecond), zeroDwell); err != nil {
		t.Fatalf("zero dwell must still accept a valid signed token: %v", err)
	}
}

func TestResolveContactTokenConfigDefaultsAndOverrides(t *testing.T) {
	t.Setenv("CONTACT_FORM_TOKEN_SECRET", "")
	t.Setenv("CONTACT_FORM_TOKEN_TTL_SECONDS", "")
	t.Setenv("CONTACT_MIN_DWELL_MS", "")
	cfg, err := resolveContactTokenConfig("explicit-secret")
	if err != nil || cfg.secret != "explicit-secret" || cfg.ttl != 1800*time.Second || cfg.minDwell != 2500*time.Millisecond {
		t.Fatalf("unexpected defaults: %+v err=%v", cfg, err)
	}
	if cfg.nonceWindow() != 1860*time.Second {
		t.Fatalf("nonce window = %v, want 1860s", cfg.nonceWindow())
	}

	t.Setenv("CONTACT_FORM_TOKEN_SECRET", "dedicated")
	t.Setenv("CONTACT_FORM_TOKEN_TTL_SECONDS", "60")
	t.Setenv("CONTACT_MIN_DWELL_MS", "0")
	cfg, err = resolveContactTokenConfig("explicit-secret")
	if err != nil || cfg.secret != "dedicated" || cfg.ttl != time.Minute || cfg.minDwell != 0 {
		t.Fatalf("unexpected overrides: %+v err=%v", cfg, err)
	}

	t.Setenv("CONTACT_FORM_TOKEN_SECRET", "")
	t.Setenv("INTERNAL_AUTH_SECRET", "")
	t.Setenv("NODE_ENV", "production")
	if _, err := resolveContactTokenConfig(""); err == nil {
		t.Fatal("expected production to fail closed without a signing secret")
	}
}
