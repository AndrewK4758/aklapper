package formtoken

import (
	"strings"
	"testing"
	"time"
)

// Shared cross-language vector mirrored in packages/node/runtime/tests/contact-form-token.spec.ts.
const (
	vectorSecret     = "contact-token-vector-secret"
	vectorIssuedAtMs = int64(1_795_000_000_000)
	vectorNonceHex   = "00112233445566778899aabbccddeeff"
	vectorToken      = "v1.MTc5NTAwMDAwMDAwMC4wMDExMjIzMzQ0NTU2Njc3ODg5OWFhYmJjY2RkZWVmZg.I2ei0hzp7Dc5SRceFhYWEXHU4NLDHO46vwK_7Knnkzg"
)

func vectorConfig() Config {
	return Config{Secret: vectorSecret, TTL: DefaultTTL, MinDwell: DefaultMinDwell}
}

func TestMintAndVerifyCrossLanguageParity(t *testing.T) {
	issuedAt := time.UnixMilli(vectorIssuedAtMs)
	minted, err := Mint(vectorNonceHex, issuedAt, vectorSecret)
	if err != nil {
		t.Fatalf("Mint returned error: %v", err)
	}
	if minted != vectorToken {
		t.Fatalf("Mint diverged from shared vector:\n got %s\nwant %s", minted, vectorToken)
	}
	nonce, err := Verify(vectorToken, issuedAt.Add(3*time.Second), vectorConfig())
	if err != nil || nonce != vectorNonceHex {
		t.Fatalf("Verify shared vector failed: nonce=%q err=%v", nonce, err)
	}
	scopeKey := NonceScopeKey(nonce)
	if !strings.HasPrefix(scopeKey, "contact:nonce:") || len(scopeKey) != len("contact:nonce:")+NonceHexLength {
		t.Fatalf("unexpected NonceScopeKey %q", scopeKey)
	}
}

func TestMintRejectsInvalidNonce(t *testing.T) {
	if _, err := Mint("not-hex", time.Now(), vectorSecret); err == nil {
		t.Fatal("expected Mint to reject invalid nonce hex")
	}
}

func TestVerifyRejectionReasons(t *testing.T) {
	issuedAt := time.UnixMilli(vectorIssuedAtMs)
	parts := strings.Split(vectorToken, ".")
	flipped := parts[2][:len(parts[2])-1] + "A"
	if strings.HasSuffix(parts[2], "A") {
		flipped = parts[2][:len(parts[2])-1] + "B"
	}
	oversized := vectorToken + strings.Repeat("a", MaxTokenLength)

	cases := []struct {
		name   string
		token  string
		now    time.Time
		cfg    Config
		reason string
	}{
		{"missing", "  ", issuedAt.Add(3 * time.Second), vectorConfig(), "missing_token"},
		{"oversized", oversized, issuedAt.Add(3 * time.Second), vectorConfig(), "malformed_token"},
		{"crlf in mac", "v1." + parts[1] + "." + parts[2][:4] + "\n" + parts[2][4:], issuedAt.Add(3 * time.Second), vectorConfig(), "malformed_token"},
		{"cr in payload", "v1." + parts[1][:4] + "\r" + parts[1][4:] + "." + parts[2], issuedAt.Add(3 * time.Second), vectorConfig(), "malformed_token"},
		{"two segments", "v1.only", issuedAt.Add(3 * time.Second), vectorConfig(), "malformed_token"},
		{"unknown version", "v2." + parts[1] + "." + parts[2], issuedAt.Add(3 * time.Second), vectorConfig(), "malformed_token"},
		{"tampered mac", "v1." + parts[1] + "." + flipped, issuedAt.Add(3 * time.Second), vectorConfig(), "invalid_signature"},
		{"tampered payload", "v1." + parts[1] + "x." + parts[2], issuedAt.Add(3 * time.Second), vectorConfig(), "invalid_signature"},
		{"wrong secret", vectorToken, issuedAt.Add(3 * time.Second), Config{Secret: "other", TTL: DefaultTTL, MinDwell: DefaultMinDwell}, "invalid_signature"},
		{"too fast", vectorToken, issuedAt.Add(900 * time.Millisecond), vectorConfig(), "dwell_too_short"},
		{"expired", vectorToken, issuedAt.Add(31 * time.Minute), vectorConfig(), "expired_token"},
		{"future beyond skew", vectorToken, issuedAt.Add(-6 * time.Second), vectorConfig(), "expired_token"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Verify(tc.token, tc.now, tc.cfg)
			if got := RejectionReason(err); got != tc.reason {
				t.Fatalf("RejectionReason = %q, want %q (err=%v)", got, tc.reason, err)
			}
		})
	}
}

func TestResolveConfigDefaultsOverridesAndProdFailClosed(t *testing.T) {
	t.Setenv(EnvTokenSecret, "")
	t.Setenv(EnvTTLSeconds, "")
	t.Setenv(EnvMinDwellMs, "")
	cfg, err := ResolveConfig("explicit-secret")
	if err != nil || cfg.Secret != "explicit-secret" || cfg.TTL != DefaultTTL || cfg.MinDwell != DefaultMinDwell {
		t.Fatalf("unexpected defaults: %+v err=%v", cfg, err)
	}
	if cfg.NonceWindow() != 1860*time.Second {
		t.Fatalf("NonceWindow = %v, want 1860s", cfg.NonceWindow())
	}

	t.Setenv(EnvTokenSecret, "dedicated")
	t.Setenv(EnvTTLSeconds, "60")
	t.Setenv(EnvMinDwellMs, "0")
	cfg, err = ResolveConfig("explicit-secret")
	if err != nil || cfg.Secret != "dedicated" || cfg.TTL != time.Minute || cfg.MinDwell != 0 {
		t.Fatalf("unexpected overrides: %+v err=%v", cfg, err)
	}

	t.Setenv(EnvTokenSecret, "")
	t.Setenv("INTERNAL_AUTH_SECRET", "")
	t.Setenv("APP_ENV", "production")
	if _, err := ResolveConfig(""); err == nil {
		t.Fatal("expected production mode to fail closed without signing secret")
	}
}
