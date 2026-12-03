package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/AndrewK4758/aklapper/packages/go/kit/contracts"
)

const (
	defaultContactRateLimitMax           = 2
	defaultContactRateLimitHourMax       = 3
	defaultContactRateLimitDayMax        = 6
	defaultContactRateLimitGlobalHourMax = 25
	contactGlobalHourScopeKey            = "contact:global:1h"
)

type contactRateLimitWindow struct {
	label    string
	scopeKey string
	max      int
	window   time.Duration
}

func resolvePositiveEnvInt(name string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func hashContactClientIP(clientIP string) string {
	sum := sha256.Sum256([]byte(clientIP))
	return hex.EncodeToString(sum[:])[:32]
}

// resolveContactRateLimitWindows returns per-IP windows before the site-wide breaker so an
// individual abuser exhausts its own buckets before consuming global capacity.
func resolveContactRateLimitWindows(clientIP string) []contactRateLimitWindow {
	ipHash := hashContactClientIP(clientIP)
	return []contactRateLimitWindow{
		{"1m_ip", "contact:ip:" + ipHash, resolvePositiveEnvInt("CONTACT_RATE_LIMIT_MAX", defaultContactRateLimitMax), time.Minute},
		{"1h_ip", "contact:ip:1h:" + ipHash, resolvePositiveEnvInt("CONTACT_RATE_LIMIT_HOUR_MAX", defaultContactRateLimitHourMax), time.Hour},
		{"24h_ip", "contact:ip:24h:" + ipHash, resolvePositiveEnvInt("CONTACT_RATE_LIMIT_DAY_MAX", defaultContactRateLimitDayMax), 24 * time.Hour},
		{"1h_global", contactGlobalHourScopeKey, resolvePositiveEnvInt("CONTACT_RATE_LIMIT_GLOBAL_HOUR_MAX", defaultContactRateLimitGlobalHourMax), time.Hour},
	}
}

func logContactStoreError(corrID, stage string) {
	logPortalSeam("DELTA_AUDIT_GAP", "portal.contact.rate_limit_store_error", map[string]any{
		"correlationId": corrID,
		"stage":         stage,
	})
}

func newContactTokenRejectedError(corrID, reason, message string) error {
	logPortalSeam("BOUNDARY_FAULT", "portal.contact.token_rejected", map[string]any{
		"correlationId": corrID,
		"reason":        reason,
		"branch":        "token_rejected",
	})
	return newPortalError(
		connect.CodeInvalidArgument,
		contracts.ErrCodeValidation,
		http.StatusBadRequest,
		message,
		"Review highlighted fields and retry.",
		corrID,
		nil,
		nil,
	)
}

// enforceContactFormToken verifies the signed token and atomically claims its single-use nonce in
// PostgreSQL before any rate-limit, persistence, or email side effect.
func (s *contactServiceServer) enforceContactFormToken(ctx context.Context, token, corrID string) error {
	cfg, err := resolveContactTokenConfig(s.deps.explicitSecret)
	if err != nil {
		logPortalSeam("UNSOUND_CONDITION", "portal.contact.token_secret_missing", map[string]any{
			"correlationId": corrID,
		})
		return newPortalError(
			connect.CodeInternal,
			contracts.ErrCodeInternal,
			http.StatusInternalServerError,
			"Unexpected server error.",
			"Retry or share the reference ID.",
			corrID,
			nil,
			nil,
		)
	}
	nonceHex, verifyErr := verifyContactFormToken(token, s.deps.now(), cfg)
	if verifyErr != nil {
		return newContactTokenRejectedError(
			corrID,
			contactTokenRejectionReason(verifyErr),
			"This contact form session is invalid or expired. Please refresh and try again.",
		)
	}
	decision, claimErr := s.deps.store.ConsumePortalRateLimit(ctx, buildContactNonceScopeKey(nonceHex), 1, cfg.nonceWindow())
	if claimErr != nil {
		logContactStoreError(corrID, "nonce_claim")
		return mapStoreErrorToConnect(claimErr, corrID)
	}
	if !decision.Allowed {
		return newContactTokenRejectedError(
			corrID,
			"nonce_replayed",
			"This contact form session has already been submitted. Please refresh and try again.",
		)
	}
	return nil
}

// enforceContactRateLimits consumes each durable window in order and fails closed on the first
// exhausted bucket or store error.
func (s *contactServiceServer) enforceContactRateLimits(ctx context.Context, clientIP, corrID string) error {
	for _, w := range resolveContactRateLimitWindows(clientIP) {
		decision, err := s.deps.store.ConsumePortalRateLimit(ctx, w.scopeKey, w.max, w.window)
		if err != nil {
			logContactStoreError(corrID, w.label)
			return mapStoreErrorToConnect(err, corrID)
		}
		if decision.Allowed {
			continue
		}
		logPortalSeam("BOUNDARY_FAULT", "portal.contact.rate_limited", map[string]any{
			"correlationId": corrID,
			"window":        w.label,
			"branch":        "rate_limited",
		})
		retrySec := int32(decision.RetryAfterSeconds)
		return newPortalError(
			connect.CodeResourceExhausted,
			contracts.ErrCodeRateLimited,
			http.StatusTooManyRequests,
			"Too many contact submissions right now. Please wait and retry later.",
			"Wait a moment and submit again.",
			corrID,
			nil,
			&retrySec,
		)
	}
	return nil
}

const (
	contactAbuseMaxFailures = 5
	contactAbuseWindow      = 10 * time.Minute
	contactAbuseAutoBanTTL  = 24 * time.Hour
)

// recordContactAbuseFailure tracks repeated validation/token failures per IP and auto-blocks
// automated contact-form spam loops for 24 hours after exceeding contactAbuseMaxFailures.
func (s *contactServiceServer) recordContactAbuseFailure(ctx context.Context, clientIP, reason, corrID string) {
	trimmedIP := strings.TrimSpace(clientIP)
	if trimmedIP == "" || trimmedIP == "unknown" {
		return
	}
	scopeKey := "contact:abuse:ip:" + trimmedIP
	decision, err := s.deps.store.ConsumePortalRateLimit(ctx, scopeKey, contactAbuseMaxFailures, contactAbuseWindow)
	if err != nil || decision.Allowed {
		return
	}
	banReason := "Auto-blocked: repeated contact form " + reason + " failures"
	if banErr := s.deps.store.AutoBlockIPOnAbuse(ctx, trimmedIP, banReason, contactAbuseAutoBanTTL); banErr == nil {
		logPortalSeam("RULE_DIVERGENCE", "portal.contact.auto_blocked_ip", map[string]any{
			"correlationId": corrID,
			"reason":        reason,
			"ttlHours":      int(contactAbuseAutoBanTTL / time.Hour),
		})
	}
}
