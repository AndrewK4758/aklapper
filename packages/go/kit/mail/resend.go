package mail

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const (
	DefaultResendEndpoint = "https://api.resend.com/emails"
	DefaultResendTimeout  = 10 * time.Second
)

var (
	resendKeyRe  = regexp.MustCompile(`\bre_[A-Za-z0-9_-]{6,}\b`)
	bearerAuthRe = regexp.MustCompile(`(?i)(authorization\s*:\s*bearer\s+|bearer\s+)[A-Za-z0-9._~+/=-]+`)
)

// ScrubSecrets removes Resend API keys and Bearer Authorization tokens from error strings.
func ScrubSecrets(raw string) string {
	scrubbed := resendKeyRe.ReplaceAllString(raw, "re_***")
	scrubbed = bearerAuthRe.ReplaceAllString(scrubbed, "Bearer ***")
	return scrubbed
}

// ResendSender dispatches transactional emails via Resend's HTTPS REST API.
type ResendSender struct {
	APIKey     string
	Endpoint   string
	HTTPClient *http.Client
}

// NewResendSender creates a ResendSender bound to the canonical Resend HTTPS endpoint.
func NewResendSender(apiKey string) *ResendSender {
	return &ResendSender{
		APIKey:   strings.TrimSpace(apiKey),
		Endpoint: DefaultResendEndpoint,
	}
}

func (s *ResendSender) Name() string { return "resend" }

func (s *ResendSender) Configured() bool {
	return s != nil && strings.TrimSpace(s.APIKey) != ""
}

func (s *ResendSender) httpClient() *http.Client {
	if s != nil && s.HTTPClient != nil {
		return s.HTTPClient
	}
	return &http.Client{Timeout: DefaultResendTimeout}
}

func (s *ResendSender) endpoint() string {
	if s != nil && strings.TrimSpace(s.Endpoint) != "" {
		return strings.TrimSpace(s.Endpoint)
	}
	return DefaultResendEndpoint
}

// Send validates headers fail-closed, dispatches to Resend HTTPS POST /emails, and
// classifies HTTP 409/429/4xx/5xx responses into ErrTransient or ErrPermanent.
func (s *ResendSender) Send(ctx context.Context, msg Message) (SendResult, error) {
	if err := ValidateEmailHeaders(msg); err != nil {
		return SendResult{}, err
	}
	if err := ValidateAttachments(msg.Attachments); err != nil {
		slog.WarnContext(ctx, "invalid mail attachment rejected",
			"event", "mail.resend.invalid_attachment",
			"seam_type", "UNSOUND_CONDITION",
			"error_code", ErrorCode(err),
		)
		return SendResult{}, err
	}
	if !s.Configured() {
		return SendResult{Skipped: true, SkipReason: "skipped_unconfigured"}, nil
	}
	if strings.TrimSpace(msg.HTMLBody) == "" || strings.TrimSpace(msg.TextBody) == "" {
		return SendResult{}, &SendError{
			Err:  ErrPermanent,
			Code: "empty_email_body",
		}
	}

	payload := map[string]any{
		"from":    strings.TrimSpace(msg.From),
		"to":      []string{strings.TrimSpace(msg.To)},
		"subject": strings.TrimSpace(msg.Subject),
		"html":    msg.HTMLBody,
		"text":    msg.TextBody,
	}
	if replyTo := strings.TrimSpace(msg.ReplyTo); replyTo != "" {
		payload["reply_to"] = replyTo
	}
	if len(msg.Attachments) > 0 {
		encoded := make([]map[string]string, 0, len(msg.Attachments))
		for _, att := range msg.Attachments {
			encoded = append(encoded, map[string]string{
				"filename":     strings.TrimSpace(att.Filename),
				"content":      base64.StdEncoding.EncodeToString(att.Content),
				"content_type": strings.ToLower(strings.TrimSpace(att.ContentType)),
			})
		}
		payload["attachments"] = encoded
	}

	rawBody, err := json.Marshal(payload)
	if err != nil {
		return SendResult{}, &SendError{
			Err:    ErrPermanent,
			Code:   "resend_marshal_error",
			Detail: ScrubSecrets(err.Error()),
		}
	}

	reqCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		reqCtx, cancel = context.WithTimeout(ctx, DefaultResendTimeout)
		defer cancel()
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, s.endpoint(), bytes.NewReader(rawBody))
	if err != nil {
		return SendResult{}, &SendError{
			Err:    ErrPermanent,
			Code:   "resend_request_build_error",
			Detail: ScrubSecrets(err.Error()),
		}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(s.APIKey))
	if idem := strings.TrimSpace(msg.IdempotencyKey); idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}

	resp, err := s.httpClient().Do(req)
	if err != nil {
		return SendResult{}, &SendError{
			Err:    ErrTransient,
			Code:   "resend_network_error",
			Detail: ScrubSecrets(err.Error()),
		}
	}
	defer func() { _ = resp.Body.Close() }()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		var okResp struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(respBytes, &okResp); err != nil || strings.TrimSpace(okResp.ID) == "" {
			return SendResult{}, &SendError{
				Err:        ErrTransient,
				Code:       "resend_invalid_success_body",
				StatusCode: resp.StatusCode,
			}
		}
		return SendResult{ProviderMessageID: strings.TrimSpace(okResp.ID)}, nil
	}

	return SendResult{}, classifyResendError(resp.StatusCode, respBytes)
}

func classifyResendError(status int, body []byte) error {
	if status == http.StatusConflict {
		var conflict struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(body, &conflict); err == nil {
			switch strings.TrimSpace(conflict.Name) {
			case "concurrent_idempotent_requests":
				return &SendError{
					Err:        ErrTransient,
					Code:       "resend_concurrent_idempotent_requests",
					StatusCode: status,
				}
			case "invalid_idempotent_request":
				return &SendError{
					Err:        ErrPermanent,
					Code:       "resend_invalid_idempotent_request",
					StatusCode: status,
				}
			}
		}
		// Fail-closed on unrecognized or unparseable 409 bodies.
		return &SendError{
			Err:        ErrPermanent,
			Code:       "resend_conflict_permanent",
			StatusCode: status,
		}
	}

	if status == http.StatusTooManyRequests {
		return &SendError{
			Err:        ErrTransient,
			Code:       "resend_rate_limited",
			StatusCode: status,
		}
	}
	if status >= 500 {
		return &SendError{
			Err:        ErrTransient,
			Code:       fmt.Sprintf("resend_http_%d", status),
			StatusCode: status,
		}
	}
	return &SendError{
		Err:        ErrPermanent,
		Code:       fmt.Sprintf("resend_http_%d", status),
		StatusCode: status,
	}
}
