package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/AndrewK4758/aklapper/packages/go/kit/internalauth"
)

// Wire format shared with packages/node/runtime/src/contact-form-token.ts:
// v1.<base64urlNoPad(issuedAtMs + "." + nonceHex)>.<base64urlNoPad(HMAC-SHA256(derivedKey, "v1." + payloadB64))>
// where derivedKey = HMAC-SHA256(rootSecret, contactTokenKeyLabel).
const (
	contactTokenVersion        = "v1"
	contactTokenKeyLabel       = "aklapper:contact-form-token:v1"
	defaultContactTokenTTL     = 1800 * time.Second
	defaultContactMinDwell     = 2500 * time.Millisecond
	contactTokenMaxFutureSkew  = 5 * time.Second
	contactNonceClockSkewSlack = 60 * time.Second
)

var contactTokenPayloadPattern = regexp.MustCompile(`^(\d{1,16})\.([0-9a-f]{32})$`)

// contactTokenError carries the rejection reason logged on the token_rejected seam.
type contactTokenError struct {
	reason string
}

func (e *contactTokenError) Error() string {
	return "contact form token rejected: " + e.reason
}

type contactTokenConfig struct {
	secret   string
	ttl      time.Duration
	minDwell time.Duration
}

// nonceWindow keeps the single-use nonce claim alive past TTL plus clock-skew slack.
func (c contactTokenConfig) nonceWindow() time.Duration {
	return c.ttl + contactNonceClockSkewSlack
}

func parseNonNegativeEnvInt(name string) (int64, bool) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return 0, false
	}
	parsed, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || parsed < 0 {
		return 0, false
	}
	return parsed, true
}

// resolveContactTokenConfig prefers CONTACT_FORM_TOKEN_SECRET, then the internal-auth secret
// (explicit override, INTERNAL_AUTH_SECRET, or development fallback), failing closed in production.
func resolveContactTokenConfig(explicitSecret string) (contactTokenConfig, error) {
	secret := strings.TrimSpace(os.Getenv("CONTACT_FORM_TOKEN_SECRET"))
	if secret == "" {
		resolved, err := internalauth.ResolveSecret(explicitSecret)
		if err != nil {
			return contactTokenConfig{}, err
		}
		secret = resolved
	}
	cfg := contactTokenConfig{secret: secret, ttl: defaultContactTokenTTL, minDwell: defaultContactMinDwell}
	if seconds, ok := parseNonNegativeEnvInt("CONTACT_FORM_TOKEN_TTL_SECONDS"); ok && seconds > 0 {
		cfg.ttl = time.Duration(seconds) * time.Second
	}
	if ms, ok := parseNonNegativeEnvInt("CONTACT_MIN_DWELL_MS"); ok {
		cfg.minDwell = time.Duration(ms) * time.Millisecond
	}
	return cfg, nil
}

func contactTokenMAC(secret, payloadB64 string) []byte {
	keyMAC := hmac.New(sha256.New, []byte(secret))
	keyMAC.Write([]byte(contactTokenKeyLabel))
	mac := hmac.New(sha256.New, keyMAC.Sum(nil))
	mac.Write([]byte(contactTokenVersion + "." + payloadB64))
	return mac.Sum(nil)
}

// verifyContactFormToken validates format, constant-time signature, validity window, and dwell
// floor, returning the nonce hex on success.
func verifyContactFormToken(token string, now time.Time, cfg contactTokenConfig) (string, error) {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return "", &contactTokenError{reason: "missing_token"}
	}
	segments := strings.Split(trimmed, ".")
	if len(segments) != 3 || segments[0] != contactTokenVersion || segments[1] == "" {
		return "", &contactTokenError{reason: "malformed_token"}
	}
	providedMAC, err := base64.RawURLEncoding.Strict().DecodeString(segments[2])
	if err != nil {
		return "", &contactTokenError{reason: "malformed_token"}
	}
	if !hmac.Equal(providedMAC, contactTokenMAC(cfg.secret, segments[1])) {
		return "", &contactTokenError{reason: "invalid_signature"}
	}
	payload, err := base64.RawURLEncoding.Strict().DecodeString(segments[1])
	if err != nil {
		return "", &contactTokenError{reason: "malformed_token"}
	}
	match := contactTokenPayloadPattern.FindStringSubmatch(string(payload))
	if match == nil {
		return "", &contactTokenError{reason: "malformed_token"}
	}
	issuedAtMs, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil {
		return "", &contactTokenError{reason: "malformed_token"}
	}
	elapsed := time.Duration(now.UnixMilli()-issuedAtMs) * time.Millisecond
	if elapsed < -contactTokenMaxFutureSkew || elapsed > cfg.ttl {
		return "", &contactTokenError{reason: "expired_token"}
	}
	if elapsed < cfg.minDwell {
		return "", &contactTokenError{reason: "dwell_too_short"}
	}
	return match[2], nil
}

func buildContactNonceScopeKey(nonceHex string) string {
	sum := sha256.Sum256([]byte(nonceHex))
	return "contact:nonce:" + hex.EncodeToString(sum[:])[:32]
}

func contactTokenRejectionReason(err error) string {
	var tokenErr *contactTokenError
	if errors.As(err, &tokenErr) && tokenErr != nil {
		return tokenErr.reason
	}
	return "unknown"
}
