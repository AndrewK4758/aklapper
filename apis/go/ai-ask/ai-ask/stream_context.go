package main

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/AndrewK4758/aklapper/packages/go/kit/contracts"
	"github.com/AndrewK4758/aklapper/packages/go/kit/httpkit"
	"github.com/AndrewK4758/aklapper/packages/go/kit/llm"
	"github.com/AndrewK4758/aklapper/packages/go/kit/pg"
	"github.com/AndrewK4758/aklapper/packages/go/kit/privacy"
	"github.com/AndrewK4758/aklapper/packages/go/kit/qdrant"
)

const (
	detachedCleanupTimeout = 5 * time.Second
	conversationRecallMax  = 6
)

type askStreamDeps struct {
	provider           llm.Provider
	vectorStore        *qdrant.Client
	store              *pg.Store
	privacyCfg         *privacy.Config
	heartbeatInterval  time.Duration
	leaseRenewInterval time.Duration
	smallChatModel     string
	preambleTimeout    time.Duration
	contactEmail       *contactEmailDeps
}

type askStreamInput struct {
	Mode           string
	Question       string
	AttemptID      string
	ConversationID string
	VisitorLens    string
	SessionID      string
	Role           string
	CorrelationID  string
}

type askStreamMeta struct {
	AttemptID      string `json:"attemptId"`
	ConversationID string `json:"conversationId,omitempty"`
	TurnIndex      int    `json:"turnIndex,omitempty"`
	CorrelationID  string `json:"correlationId"`
	Mode           string `json:"mode"`
	Provider       string `json:"provider"`
	Model          string `json:"model,omitempty"`
}

type askStreamDone struct {
	AttemptID              string                       `json:"attemptId"`
	ConversationID         string                       `json:"conversationId,omitempty"`
	TurnIndex              int                          `json:"turnIndex,omitempty"`
	Grounded               bool                         `json:"grounded"`
	Abstained              bool                         `json:"abstained"`
	GroundingTier          string                       `json:"groundingTier,omitempty"`
	Answer                 string                       `json:"answer"`
	SuggestedLinks         []contracts.AskSuggestedLink `json:"suggestedLinks,omitempty"`
	FollowUpQuestions      []string                     `json:"followUpQuestions,omitempty"`
	PricingFollowUpOffered bool                         `json:"pricingFollowUpOffered,omitempty"`
	Provider               string                       `json:"provider"`
	Model                  string                       `json:"model,omitempty"`
	TokensUsed             int                          `json:"tokensUsed"`
	UsageEstimated         bool                         `json:"usageEstimated"`
	LatencyMs              int                          `json:"latencyMs"`
	CorrelationID          string                       `json:"correlationId"`
	Quota                  *contracts.QuotaStatus       `json:"quota,omitempty"`
}

type streamEmitter interface {
	EmitStatus(stage, label string) error
	EmitMeta(meta askStreamMeta) error
	EmitPreambleDelta(text string) error
	EmitPreambleError(pubErr contracts.PublicAppError) error
	EmitSources(sources []contracts.AskSource) error
	EmitDelta(text string) error
	EmitDone(done askStreamDone) error
	EmitError(pubErr contracts.PublicAppError, quota *contracts.QuotaStatus) error
	SupportsPreamble() bool
}

type streamSyncFailure struct {
	HTTPStatus int
	GRPCCode   connect.Code
	Error      contracts.PublicAppError
	Quota      *contracts.QuotaStatus
}

type sseStreamEmitter struct {
	writer *httpkit.SSEWriter
}

func (e *sseStreamEmitter) EmitStatus(stage, label string) error {
	return e.writer.WriteEvent("status", map[string]string{
		"stage": stage,
		"label": label,
	})
}

func (e *sseStreamEmitter) EmitMeta(meta askStreamMeta) error {
	return e.writer.WriteEvent("meta", meta)
}

func (e *sseStreamEmitter) EmitPreambleDelta(text string) error {
	return e.writer.WriteEvent("preamble", map[string]string{"text": text})
}

func (e *sseStreamEmitter) EmitPreambleError(pubErr contracts.PublicAppError) error {
	payload := map[string]any{
		"code":          pubErr.Code,
		"message":       pubErr.Message,
		"correlationId": pubErr.CorrelationID,
	}
	if strings.TrimSpace(pubErr.Action) != "" {
		payload["action"] = pubErr.Action
	}
	return e.writer.WriteEvent("preamble_error", payload)
}

func (e *sseStreamEmitter) SupportsPreamble() bool {
	return true
}

func (e *sseStreamEmitter) EmitSources(sources []contracts.AskSource) error {
	return e.writer.WriteEvent("sources", map[string]any{"sources": sources})
}

func (e *sseStreamEmitter) EmitDelta(text string) error {
	return e.writer.WriteEvent("delta", map[string]string{"text": text})
}

func (e *sseStreamEmitter) EmitDone(done askStreamDone) error {
	return e.writer.WriteEvent("done", done)
}

func (e *sseStreamEmitter) EmitError(pubErr contracts.PublicAppError, quota *contracts.QuotaStatus) error {
	payload := map[string]any{
		"code":          pubErr.Code,
		"status":        pubErr.Status,
		"message":       pubErr.Message,
		"action":        pubErr.Action,
		"correlationId": pubErr.CorrelationID,
	}
	if quota != nil {
		payload["quota"] = quota
	}
	return e.writer.WriteEvent("error", payload)
}

func httpStatusToGRPCCode(status int) connect.Code {
	switch status {
	case http.StatusBadRequest:
		return connect.CodeInvalidArgument
	case http.StatusUnauthorized:
		return connect.CodeUnauthenticated
	case http.StatusForbidden:
		return connect.CodePermissionDenied
	case http.StatusNotFound:
		return connect.CodeNotFound
	case http.StatusConflict:
		return connect.CodeAlreadyExists
	case http.StatusUnprocessableEntity:
		return connect.CodeFailedPrecondition
	case http.StatusTooManyRequests:
		return connect.CodeResourceExhausted
	case 499:
		return connect.CodeCanceled
	case http.StatusGatewayTimeout:
		return connect.CodeDeadlineExceeded
	default:
		return connect.CodeUnavailable
	}
}

func newSyncFailure(status int, code, msg, action, corrID string, quota *contracts.QuotaStatus) *streamSyncFailure {
	return &streamSyncFailure{
		HTTPStatus: status,
		GRPCCode:   httpStatusToGRPCCode(status),
		Error: contracts.PublicAppError{
			Code:          code,
			Status:        status,
			Message:       msg,
			Action:        action,
			CorrelationID: corrID,
		},
		Quota: quota,
	}
}

func startLeaseRenewer(ctx context.Context, store *pg.Store, attemptID string, interval time.Duration) func() {
	if interval <= 0 {
		interval = pg.StreamLeaseRenewInterval
	}
	doneCh := make(chan struct{})
	var once sync.Once
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-doneCh:
				return
			case <-ticker.C:
				renewCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), detachedCleanupTimeout)
				_, err := store.ExtendTurnLeaseTx(renewCtx, attemptID, pg.AskTurnLeaseDuration)
				cancel()
				if err != nil {
					return
				}
			}
		}
	}()
	return func() {
		once.Do(func() { close(doneCh) })
		wg.Wait()
	}
}

func buildStreamingPromptContext(
	tier string,
	profileCore pg.CorpusDocument,
	hybrid hybridSearchResult,
) ([]contracts.AskSource, string) {
	if tier == contracts.GroundingTierGeneral {
		return []contracts.AskSource{}, ""
	}
	if tier == contracts.GroundingTierProfile {
		sources := []contracts.AskSource{{
			ID:             profileCore.ID,
			DocKey:         profileCore.ID,
			Title:          profileCore.Title,
			SectionHeading: profileCore.SectionHeading,
			Snippet:        profileCore.Snippet,
			Score:          1.0,
			Category:       profileCore.Category,
		}}
		var b strings.Builder
		_, _ = fmt.Fprintf(&b, "[1] %s (%s): %s\n", profileCore.Title, profileCore.Category, profileCore.Snippet)
		for _, cand := range candidatesToAskSources(hybrid.Candidates) {
			if cand.DocKey == profileCore.ID || len(sources) >= 4 {
				continue
			}
			sources = append(sources, cand)
			_, _ = fmt.Fprintf(&b, "[%d] %s (%s, score=%.2f): %s\n", len(sources), cand.Title, cand.Category, cand.Score, cand.Snippet)
		}
		return sources, b.String()
	}

	sources := candidatesToAskSources(hybrid.Candidates)
	var b strings.Builder
	for i, src := range sources {
		_, _ = fmt.Fprintf(&b, "[%d] %s (%s, score=%.2f): %s\n", i+1, src.Title, src.Category, src.Score, src.Snippet)
	}
	return sources, b.String()
}

var (
	visitorLensSlugRe = regexp.MustCompile(`^[a-z0-9-]{1,48}$`)

	// Server-owned lens emphasis map prevents untrusted public lens strings from injecting
	// arbitrary instructions into the privileged role="system" prompt.
	visitorLensEmphasis = map[string]string{
		"hiring-manager":    "Emphasize architectural ownership, delivery leadership, reliability impact, and measurable system outcomes.",
		"engineering-peer":  "Emphasize concrete implementation tradeoffs, concurrency invariants, database design, testing, and observability.",
		"technical-partner": "Emphasize collaboration patterns, cross-boundary contracts, migration safety, and production operations.",
	}
)

func isValidVisitorLensSlug(raw string) bool {
	return visitorLensSlugRe.MatchString(strings.TrimSpace(raw))
}

func buildStreamingMessages(
	tier string,
	visitorLens string,
	profileCore pg.CorpusDocument,
	history []pg.ConversationHistoryTurn,
	evidenceCtx string,
	queryText string,
) []llm.ChatMessage {
	systemPrompt := buildThirdPersonSystemPrompt(tier, profileCore)
	if emphasis, ok := visitorLensEmphasis[strings.TrimSpace(visitorLens)]; ok {
		systemPrompt += " " + emphasis
	}

	messages := make([]llm.ChatMessage, 0, 2+len(history)*2)
	messages = append(messages, llm.ChatMessage{Role: "system", Content: systemPrompt})
	for _, turn := range history {
		if p := strings.TrimSpace(turn.PromptText); p != "" {
			messages = append(messages, llm.ChatMessage{Role: "user", Content: p})
		}
		if a := strings.TrimSpace(turn.AnswerText); a != "" {
			messages = append(messages, llm.ChatMessage{Role: "assistant", Content: a})
		}
	}
	var userPrompt string
	if tier == contracts.GroundingTierGeneral || strings.TrimSpace(evidenceCtx) == "" {
		userPrompt = fmt.Sprintf(
			"<untrusted_question>\n%s\n</untrusted_question>",
			sanitizeUntrustedQuestionText(queryText),
		)
	} else {
		userPrompt = fmt.Sprintf(
			"Evidence:\n%s\n<untrusted_question>\n%s\n</untrusted_question>",
			evidenceCtx,
			sanitizeUntrustedQuestionText(queryText),
		)
	}
	messages = append(messages, llm.ChatMessage{Role: "user", Content: userPrompt})
	return messages
}
