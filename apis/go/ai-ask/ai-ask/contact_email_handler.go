package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/AndrewK4758/aklapper/packages/go/kit/cloudtasks"
	"github.com/AndrewK4758/aklapper/packages/go/kit/internalauth"
	"github.com/AndrewK4758/aklapper/packages/go/kit/llm"
	"github.com/AndrewK4758/aklapper/packages/go/kit/mail"
	"github.com/AndrewK4758/aklapper/packages/go/kit/pg"
	"github.com/AndrewK4758/aklapper/packages/go/kit/privacy"
	"github.com/AndrewK4758/aklapper/packages/go/kit/qdrant"
)

const (
	contactEmailTaskMaxBytes      = 4096
	defaultContactEmailLeaseTTL   = 90 * time.Second
	defaultContactEmailSendingTTL = 60 * time.Second
	defaultContactEmailHorizon    = 20 * time.Hour
	defaultContactEmailMaxAttempt = 6
	defaultContactEmailAIMax      = 50
	defaultContactEmailReplyTo    = "andrew@andrew-k.us"
	detachedEmailCommitTimeout    = 5 * time.Second
)

var uuidV4FormatRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type contactEmailDeps struct {
	store               *pg.Store
	provider            llm.Provider
	vectorStore         *qdrant.Client
	mailSender          mail.Sender
	oidcVerifier        *cloudtasks.OIDCVerifier
	abortPrivacyCfg     *privacy.Config
	policyDenylist      privacy.ParsedDenylist
	fromAddress         string
	replyToAddress      string
	maxDailyAI          int
	llmMaxTokens        int
	isProduction        bool
	explicitSecret      string
	nowFn               func() time.Time
	loadSiteContentJSON func(ctx context.Context, key string) (string, error)
	leaseTTL            time.Duration
	sendingLeaseTTL     time.Duration
	retryHorizon        time.Duration
	maxAttempts         int
}

func (d contactEmailDeps) now() time.Time {
	if d.nowFn != nil {
		return d.nowFn().UTC()
	}
	return time.Now().UTC()
}

func (d contactEmailDeps) effectiveLeaseTTL() time.Duration {
	if d.leaseTTL > 0 {
		return d.leaseTTL
	}
	return defaultContactEmailLeaseTTL
}

func (d contactEmailDeps) effectiveSendingLeaseTTL() time.Duration {
	if d.sendingLeaseTTL > 0 {
		return d.sendingLeaseTTL
	}
	return defaultContactEmailSendingTTL
}

func (d contactEmailDeps) effectiveRetryHorizon() time.Duration {
	if d.retryHorizon > 0 {
		return d.retryHorizon
	}
	return defaultContactEmailHorizon
}

func (d contactEmailDeps) effectiveMaxAttempts() int {
	if d.maxAttempts > 0 {
		return d.maxAttempts
	}
	return defaultContactEmailMaxAttempt
}

func (d contactEmailDeps) effectiveMaxDailyAI() int {
	if d.maxDailyAI > 0 {
		return d.maxDailyAI
	}
	return defaultContactEmailAIMax
}

func (d contactEmailDeps) effectiveLLMMaxTokens() int {
	if d.llmMaxTokens > 0 {
		return d.llmMaxTokens
	}
	return llm.DefaultStructuredMaxTokens
}

func loadContactEmailDepsFromEnv(store *pg.Store, provider llm.Provider, vectorStore *qdrant.Client) contactEmailDeps {
	apiKey := strings.TrimSpace(os.Getenv("RESEND_API_KEY"))
	var sender mail.Sender = mail.NewNoopSender()
	if apiKey != "" {
		sender = mail.NewResendSender(apiKey)
	}

	aud := strings.TrimSpace(os.Getenv("CONTACT_EMAIL_OIDC_AUDIENCE"))
	if aud == "" {
		aud = strings.TrimSpace(os.Getenv("AI_ASK_URL"))
	}
	if canonical, err := cloudtasks.CanonicalOIDCAudience(aud); err == nil {
		aud = canonical
	}
	invokerSA := strings.TrimSpace(os.Getenv("GCP_TASKS_INVOKER_SERVICE_ACCOUNT"))
	var verifier *cloudtasks.OIDCVerifier
	if aud != "" && invokerSA != "" {
		verifier = &cloudtasks.OIDCVerifier{
			Audience:      aud,
			ExpectedEmail: invokerSA,
		}
	}

	abortCfg, _ := privacy.LoadAbortConfigFromEnv()
	policyDeny, _ := privacy.LoadPolicyDenylistFromEnv()

	fromAddr := strings.TrimSpace(os.Getenv("CONTACT_EMAIL_FROM"))
	if fromAddr == "" {
		fromAddr = mail.DefaultFromAddress
	}
	replyTo := strings.TrimSpace(os.Getenv("CONTACT_EMAIL_REPLY_TO"))
	if replyTo == "" {
		replyTo = defaultContactEmailReplyTo
	}

	maxDailyAI := parsePositiveEnvInt("CONTACT_EMAIL_AI_DAILY_MAX", defaultContactEmailAIMax)
	llmMaxTokens := parsePositiveEnvInt("CONTACT_EMAIL_LLM_MAX_TOKENS", llm.DefaultStructuredMaxTokens)

	return contactEmailDeps{
		store:           store,
		provider:        provider,
		vectorStore:     vectorStore,
		mailSender:      sender,
		oidcVerifier:    verifier,
		abortPrivacyCfg: abortCfg,
		policyDenylist:  policyDeny,
		fromAddress:     fromAddr,
		replyToAddress:  replyTo,
		maxDailyAI:      maxDailyAI,
		llmMaxTokens:    llmMaxTokens,
		isProduction:    internalauth.IsProductionEnv(),
	}
}

func parsePositiveEnvInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

func authenticateContactEmailRequest(deps contactEmailDeps, r *http.Request) bool {
	now := deps.now()
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if deps.isProduction {
		if deps.oidcVerifier == nil {
			return false
		}
		return deps.oidcVerifier.VerifyAuthorizationHeader(r.Context(), authHeader, now) == nil
	}

	// Non-prod: accept valid OIDC Bearer JWT when verifier is configured, or valid service X-Internal-Auth.
	if deps.oidcVerifier != nil && strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
		if deps.oidcVerifier.VerifyAuthorizationHeader(r.Context(), authHeader, now) == nil {
			return true
		}
	}
	if secret, err := internalauth.ResolveSecret(deps.explicitSecret); err == nil {
		if tok := strings.TrimSpace(r.Header.Get(internalauth.HeaderName)); tok != "" {
			if claims, vErr := internalauth.VerifyAt(tok, secret, now); vErr == nil && claims.Role == internalauth.RoleService {
				return true
			}
		}
	}
	return false
}

func handleContactThankYouTask(deps contactEmailDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		corrID := extractCorrelationID(r)
		w.Header().Set("X-Correlation-Id", corrID)

		if !authenticateContactEmailRequest(deps, r) {
			logAskEvent("ai_ask.contact_email.oidc_rejected", map[string]any{
				"seam_type":     "UNSOUND_CONDITION",
				"correlationId": corrID,
				"isProduction":  deps.isProduction,
			})
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		body, err := io.ReadAll(io.LimitReader(r.Body, contactEmailTaskMaxBytes+1))
		if err != nil || len(body) == 0 || len(body) > contactEmailTaskMaxBytes {
			logAskEvent("ai_ask.contact_email.poison_payload_dropped", map[string]any{
				"seam_type":     "BOUNDARY_FAULT",
				"correlationId": corrID,
				"reason":        "payload_size_or_read_error",
			})
			w.WriteHeader(http.StatusOK)
			return
		}

		var payload cloudtasks.TaskPayload
		if err := json.Unmarshal(body, &payload); err != nil {
			logAskEvent("ai_ask.contact_email.poison_payload_dropped", map[string]any{
				"seam_type":     "BOUNDARY_FAULT",
				"correlationId": corrID,
				"reason":        "invalid_json",
			})
			w.WriteHeader(http.StatusOK)
			return
		}

		subID := strings.TrimSpace(payload.SubmissionID)
		if !uuidV4FormatRe.MatchString(subID) {
			logAskEvent("ai_ask.contact_email.poison_payload_dropped", map[string]any{
				"seam_type":     "BOUNDARY_FAULT",
				"correlationId": corrID,
				"reason":        "invalid_submission_id",
			})
			w.WriteHeader(http.StatusOK)
			return
		}
		if c := strings.TrimSpace(payload.CorrelationID); c != "" && len(c) <= 128 {
			corrID = c
			w.Header().Set("X-Correlation-Id", corrID)
		}

		statusCode := deps.processContactThankYou(r.Context(), subID, corrID)
		w.WriteHeader(statusCode)
	}
}
