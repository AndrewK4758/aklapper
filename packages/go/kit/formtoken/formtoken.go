package formtoken

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/AndrewK4758/aklapper/packages/go/kit/internalauth"
)

// Wire format shared with packages/node/runtime/src/contact-form-token.ts:
// v1.<base64urlNoPad(issuedAtMs + "." + nonceHex)>.<base64urlNoPad(HMAC-SHA256(derivedKey, "v1." + payloadB64))>
// where derivedKey = HMAC-SHA256(rootSecret, DomainLabel).
const (
	TokenVersion    = "v1"
	DomainLabel     = "aklapper:contact-form-token:v1"
	DefaultTTL      = 1800 * time.Second
	DefaultMinDwell = 2500 * time.Millisecond
	MaxFutureSkew   = 5 * time.Second
	MaxTokenLength  = 256
	NonceHexLength  = 32
	NonceSlack      = 60 * time.Second
	EnvTokenSecret  = "CONTACT_FORM_TOKEN_SECRET"
	EnvTTLSeconds   = "CONTACT_FORM_TOKEN_TTL_SECONDS"
	EnvMinDwellMs   = "CONTACT_MIN_DWELL_MS"
)

var (
	payloadPattern  = regexp.MustCompile(`^(\d{1,16})\.([0-9a-f]{32})$`)
	nonceHexPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// TokenError carries the typed rejection reason logged on token_rejected seams.
type TokenError struct {
	Reason string
}

func (e *TokenError) Error() string {
	return "contact form token rejected: " + e.Reason
}

// Config holds the resolved signing secret, token validity TTL, and minimum human dwell time.
type Config struct {
	Secret   string
	TTL      time.Duration
	MinDwell time.Duration
}

// NonceWindow keeps the single-use nonce claim alive past TTL plus clock-skew slack.
func (c Config) NonceWindow() time.Duration {
	return c.TTL + NonceSlack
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

// ResolveConfig prefers CONTACT_FORM_TOKEN_SECRET, then internalauth.ResolveSecret (explicit
// override, INTERNAL_AUTH_SECRET, or development fallback), failing closed in production.
func ResolveConfig(explicitSecret string) (Config, error) {
	secret := strings.TrimSpace(os.Getenv(EnvTokenSecret))
	if secret == "" {
		resolved, err := internalauth.ResolveSecret(explicitSecret)
		if err != nil {
			return Config{}, err
		}
		secret = resolved
	}
	cfg := Config{Secret: secret, TTL: DefaultTTL, MinDwell: DefaultMinDwell}
	if seconds, ok := parseNonNegativeEnvInt(EnvTTLSeconds); ok && seconds > 0 {
		cfg.TTL = time.Duration(seconds) * time.Second
	}
	if ms, ok := parseNonNegativeEnvInt(EnvMinDwellMs); ok {
		cfg.MinDwell = time.Duration(ms) * time.Millisecond
	}
	return cfg, nil
}

// MAC computes the domain-separated HMAC-SHA256 digest over v1.<payloadB64>.
func MAC(secret, payloadB64 string) []byte {
	keyMAC := hmac.New(sha256.New, []byte(secret))
	keyMAC.Write([]byte(DomainLabel))
	mac := hmac.New(sha256.New, keyMAC.Sum(nil))
	mac.Write([]byte(TokenVersion + "." + payloadB64))
	return mac.Sum(nil)
}

// Mint produces a deterministic v1 signed form token matching Node mintContactFormToken.
func Mint(nonceHex string, issuedAt time.Time, secret string) (string, error) {
	if !nonceHexPattern.MatchString(nonceHex) {
		return "", fmt.Errorf("nonceHex must be %d lowercase hex characters", NonceHexLength)
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(
		[]byte(strconv.FormatInt(issuedAt.UnixMilli(), 10) + "." + nonceHex),
	)
	macB64 := base64.RawURLEncoding.EncodeToString(MAC(secret, payloadB64))
	return TokenVersion + "." + payloadB64 + "." + macB64, nil
}

// Verify validates format, length, constant-time HMAC signature, validity TTL, and dwell floor,
// returning the 32-character lowercase hex nonce on success.
func Verify(token string, now time.Time, cfg Config) (string, error) {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return "", &TokenError{Reason: "missing_token"}
	}
	if len(trimmed) > MaxTokenLength || strings.ContainsAny(trimmed, "\r\n") {
		return "", &TokenError{Reason: "malformed_token"}
	}
	segments := strings.Split(trimmed, ".")
	if len(segments) != 3 || segments[0] != TokenVersion || segments[1] == "" {
		return "", &TokenError{Reason: "malformed_token"}
	}
	providedMAC, err := base64.RawURLEncoding.Strict().DecodeString(segments[2])
	if err != nil {
		return "", &TokenError{Reason: "malformed_token"}
	}
	if !hmac.Equal(providedMAC, MAC(cfg.Secret, segments[1])) {
		return "", &TokenError{Reason: "invalid_signature"}
	}
	payload, err := base64.RawURLEncoding.Strict().DecodeString(segments[1])
	if err != nil {
		return "", &TokenError{Reason: "malformed_token"}
	}
	match := payloadPattern.FindStringSubmatch(string(payload))
	if match == nil {
		return "", &TokenError{Reason: "malformed_token"}
	}
	issuedAtMs, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil {
		return "", &TokenError{Reason: "malformed_token"}
	}
	elapsedMs := now.UnixMilli() - issuedAtMs
	if elapsedMs < -MaxFutureSkew.Milliseconds() || elapsedMs > cfg.TTL.Milliseconds() {
		return "", &TokenError{Reason: "expired_token"}
	}
	if elapsedMs < cfg.MinDwell.Milliseconds() {
		return "", &TokenError{Reason: "dwell_too_short"}
	}
	return match[2], nil
}

// NonceScopeKey derives the shared PostgreSQL rate_limit_buckets scope key for single-use nonces.
func NonceScopeKey(nonceHex string) string {
	sum := sha256.Sum256([]byte(nonceHex))
	return "contact:nonce:" + hex.EncodeToString(sum[:])[:NonceHexLength]
}

// RejectionReason extracts the structured rejection reason from Verify errors.
func RejectionReason(err error) string {
	var tokenErr *TokenError
	if errors.As(err, &tokenErr) && tokenErr != nil {
		return tokenErr.Reason
	}
	return "unknown"
}
