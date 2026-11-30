package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	netmail "net/mail"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AndrewK4758/aklapper/packages/go/kit/contracts"
	"github.com/AndrewK4758/aklapper/packages/go/kit/httpkit"
	"github.com/AndrewK4758/aklapper/packages/go/kit/mail"
)

const (
	pricingFollowUpMaxBodyBytes        = 8 * 1024
	pricingFollowUpMaxPerIPPerHour     = 3
	pricingFollowUpIPWindow            = time.Hour
	pricingFollowUpRecipientCooldown   = 24 * time.Hour
	pricingFollowUpMaxTrackedKeys      = 4096
	pricingFollowUpMaxEmailLength      = 254
	pricingFollowUpMaxNameLength       = 120
)

type pricingFollowUpRequest struct {
	Email          string `json:"email"`
	Name           string `json:"name,omitempty"`
	ConversationID string `json:"conversationId,omitempty"`
	Website        string `json:"website,omitempty"`
}

type pricingFollowUpResponse struct {
	OK       bool   `json:"ok"`
	Status   string `json:"status"`
	GuideURL string `json:"guideUrl"`
}

type pricingFollowUpLimiter struct {
	mu           sync.Mutex
	ipHits       map[string][]time.Time
	recipientHit map[string]time.Time
}

func newPricingFollowUpLimiter() *pricingFollowUpLimiter {
	return &pricingFollowUpLimiter{
		ipHits:       make(map[string][]time.Time),
		recipientHit: make(map[string]time.Time),
	}
}

// check returns (allowed, reason, retryAfterSeconds).
func (l *pricingFollowUpLimiter) check(ipHash, recipientHash string, now time.Time) (bool, string, int) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if last, ok := l.recipientHit[recipientHash]; ok {
		elapsed := now.Sub(last)
		if elapsed < pricingFollowUpRecipientCooldown {
			retryAfter := int((pricingFollowUpRecipientCooldown - elapsed).Seconds())
			if retryAfter < 1 {
				retryAfter = 1
			}
			return false, "recipient_cooldown", retryAfter
		}
		delete(l.recipientHit, recipientHash)
	}

	cutoff := now.Add(-pricingFollowUpIPWindow)
	hits := l.ipHits[ipHash]
	pruned := hits[:0]
	for _, ts := range hits {
		if ts.After(cutoff) {
			pruned = append(pruned, ts)
		}
	}
	if len(pruned) == 0 {
		delete(l.ipHits, ipHash)
	} else {
		l.ipHits[ipHash] = pruned
	}
	if len(pruned) >= pricingFollowUpMaxPerIPPerHour {
		retryAfter := int(pruned[0].Add(pricingFollowUpIPWindow).Sub(now).Seconds())
		if retryAfter < 1 {
			retryAfter = 1
		}
		return false, "ip_limit", retryAfter
	}

	return true, "", 0
}

func (l *pricingFollowUpLimiter) record(ipHash, recipientHash string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.recipientHit) >= pricingFollowUpMaxTrackedKeys {
		for k, ts := range l.recipientHit {
			if now.Sub(ts) >= pricingFollowUpRecipientCooldown {
				delete(l.recipientHit, k)
			}
		}
	}
	if len(l.ipHits) >= pricingFollowUpMaxTrackedKeys {
		cutoff := now.Add(-pricingFollowUpIPWindow)
		for k, hits := range l.ipHits {
			if len(hits) == 0 || !hits[len(hits)-1].After(cutoff) {
				delete(l.ipHits, k)
			}
		}
	}
	l.recipientHit[recipientHash] = now
	l.ipHits[ipHash] = append(l.ipHits[ipHash], now)
}

type pricingFollowUpDeps struct {
	mailSender     mail.Sender
	fromAddress    string
	replyToAddress string
	limiter        *pricingFollowUpLimiter
	nowFn          func() time.Time
}

func (d pricingFollowUpDeps) now() time.Time {
	if d.nowFn != nil {
		return d.nowFn().UTC()
	}
	return time.Now().UTC()
}

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func extractClientIP(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		first := strings.TrimSpace(strings.Split(xff, ",")[0])
		if first != "" {
			return first
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	if strings.TrimSpace(r.RemoteAddr) != "" {
		return strings.TrimSpace(r.RemoteAddr)
	}
	return "unknown"
}

func validatePricingFollowUpEmail(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > pricingFollowUpMaxEmailLength {
		return "", false
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", false
	}
	parsed, err := netmail.ParseAddress(trimmed)
	if err != nil || parsed.Address != trimmed {
		return "", false
	}
	at := strings.LastIndex(trimmed, "@")
	if at <= 0 || at >= len(trimmed)-1 {
		return "", false
	}
	domain := trimmed[at+1:]
	if !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return "", false
	}
	return trimmed, true
}

func writePricingFollowUpError(w http.ResponseWriter, status int, code, message, action, corrID string) {
	httpkit.WriteJSON(w, status, contracts.PublicAppError{
		Code:          code,
		Status:        status,
		Message:       message,
		Action:        action,
		CorrelationID: corrID,
	})
}

func handlePricingFollowUpPost(deps pricingFollowUpDeps) http.HandlerFunc {
	if deps.limiter == nil {
		deps.limiter = newPricingFollowUpLimiter()
	}
	return func(w http.ResponseWriter, r *http.Request) {
		corrID := strings.TrimSpace(r.Header.Get("X-Correlation-Id"))
		if corrID == "" {
			corrID = "pf-" + sha256Hex(deps.now().Format(time.RFC3339Nano))[:12]
		}
		w.Header().Set("X-Correlation-Id", corrID)

		limitedBody := io.LimitReader(r.Body, pricingFollowUpMaxBodyBytes+1)
		rawBody, err := io.ReadAll(limitedBody)
		if err != nil || len(rawBody) > pricingFollowUpMaxBodyBytes {
			writePricingFollowUpError(w, http.StatusBadRequest, contracts.ErrCodeValidation,
				"Invalid pricing follow-up request.", "Check your email address and try again.", corrID)
			return
		}

		var req pricingFollowUpRequest
		if err := json.Unmarshal(rawBody, &req); err != nil {
			writePricingFollowUpError(w, http.StatusBadRequest, contracts.ErrCodeValidation,
				"Invalid JSON payload.", "Check your email address and try again.", corrID)
			return
		}

		if strings.TrimSpace(req.Website) != "" {
			writePricingFollowUpError(w, http.StatusBadRequest, contracts.ErrCodeValidation,
				"Unable to process pricing guide request.", "Please use the contact page if you need assistance.", corrID)
			return
		}

		emailAddr, ok := validatePricingFollowUpEmail(req.Email)
		if !ok {
			writePricingFollowUpError(w, http.StatusBadRequest, contracts.ErrCodeValidation,
				"Please enter a valid email address.", "Check the email format and try again.", corrID)
			return
		}

		visitorName := strings.TrimSpace(req.Name)
		if len(visitorName) > pricingFollowUpMaxNameLength {
			visitorName = visitorName[:pricingFollowUpMaxNameLength]
		}

		now := deps.now()
		ipHash := sha256Hex(extractClientIP(r))
		recipientHash := sha256Hex(mail.NormalizeRecipientEmail(emailAddr))

		allowed, reason, retryAfter := deps.limiter.check(ipHash, recipientHash, now)
		if !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			logAskEvent("ai_ask.pricing_followup.rate_limited", map[string]any{
				"seam_type":     "BOUNDARY_FAULT",
				"correlationId": corrID,
				"reason":        reason,
				"retryAfterSec": retryAfter,
			})
			writePricingFollowUpError(w, http.StatusTooManyRequests, contracts.ErrCodeRateLimited,
				"A pricing guide was recently sent to this address or network.",
				"Please check your inbox or open the guide directly at andrew-k.us/pricing-guide.", corrID)
			return
		}

		subject, htmlBody, textBody, renderErr := renderStandalonePricingFollowUpEmail(visitorName)
		if renderErr != nil {
			writePricingFollowUpError(w, http.StatusInternalServerError, contracts.ErrCodeInternal,
				"Unable to prepare the pricing guide email.", "Open the guide directly at andrew-k.us/pricing-guide.", corrID)
			return
		}

		fromAddr := deps.fromAddress
		if strings.TrimSpace(fromAddr) == "" {
			fromAddr = mail.DefaultFromAddress
		}
		replyTo := deps.replyToAddress
		if strings.TrimSpace(replyTo) == "" {
			replyTo = defaultContactEmailReplyTo
		}

		sender := deps.mailSender
		if sender == nil {
			sender = mail.NewNoopSender()
		}

		msg := mail.Message{
			From:           fromAddr,
			ReplyTo:        replyTo,
			To:             emailAddr,
			Subject:        subject,
			HTMLBody:       htmlBody,
			TextBody:       textBody,
			IdempotencyKey: "pricing-followup/" + recipientHash[:16] + "/" + now.Format("2006-01-02"),
			Attachments:    []mail.Attachment{pricingGuideAttachment()},
		}

		sendRes, sendErr := sender.Send(r.Context(), msg)
		if sendErr != nil {
			errCode := mail.ErrorCode(sendErr)
			logAskEvent("ai_ask.pricing_followup.provider_failed", map[string]any{
				"seam_type":     "BOUNDARY_FAULT",
				"correlationId": corrID,
				"errorCode":     errCode,
				"retryable":     mail.IsRetryable(sendErr),
			})
			status := http.StatusBadGateway
			if mail.IsRetryable(sendErr) {
				status = http.StatusServiceUnavailable
			}
			writePricingFollowUpError(w, status, contracts.ErrCodeUpstreamUnavailable,
				"Email delivery is temporarily unavailable.",
				"You can still view or download the pricing guide at andrew-k.us/pricing-guide.", corrID)
			return
		}

		deps.limiter.record(ipHash, recipientHash, now)
		outcome := "sent"
		if sendRes.Skipped {
			outcome = sendRes.SkipReason
		}
		logAskEvent("ai_ask.pricing_followup.dispatched", map[string]any{
			"seam_type":     "DELTA_AUDIT_GAP",
			"correlationId": corrID,
			"outcome":       outcome,
			"recipientHash": recipientHash[:16],
		})

		httpkit.WriteJSON(w, http.StatusOK, pricingFollowUpResponse{
			OK:       true,
			Status:   outcome,
			GuideURL: pricingGuidePublicURL,
		})
	}
}
