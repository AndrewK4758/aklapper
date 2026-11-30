package mail

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

const (
	DefaultFromAddress    = "Andrew Klapper <andrew@andrew-k.us>"
	DefaultReplyToAddress = "andrew@andrew-k.us"
	MaxAttachmentBytes    = 5 * 1024 * 1024
)

var (
	// ErrTransient classifies retryable transport/rate-limit/concurrency delivery failures.
	ErrTransient = errors.New("mail transient delivery error")

	// ErrPermanent classifies non-retryable validation/auth/conflict delivery failures.
	ErrPermanent = errors.New("mail permanent delivery error")

	// ErrHeaderInjection indicates CR, LF, or NUL bytes were detected in an email header.
	ErrHeaderInjection = errors.New("mail header injection rejected")
)

// Attachment represents a single validated binary file attachment on an outbound email.
type Attachment struct {
	Filename    string
	ContentType string
	Content     []byte
}

// Message represents a single outbound transactional email payload.
type Message struct {
	From           string
	ReplyTo        string
	To             string
	Subject        string
	HTMLBody       string
	TextBody       string
	IdempotencyKey string
	Attachments    []Attachment
}

// SendResult captures the outcome of a mail delivery attempt.
type SendResult struct {
	ProviderMessageID string
	Skipped           bool
	SkipReason        string
}

// Sender dispatches transactional emails or performs safe unconfigured no-ops.
type Sender interface {
	Name() string
	Configured() bool
	Send(ctx context.Context, msg Message) (SendResult, error)
}

// SendError wraps delivery errors with retry classification and a scrubbed error code.
type SendError struct {
	Err        error
	Code       string
	StatusCode int
	Detail     string
}

func (e *SendError) Error() string {
	if e == nil {
		return ""
	}
	if e.Detail != "" {
		return fmt.Sprintf("%s (%s): %s", e.Code, e.Err.Error(), e.Detail)
	}
	if e.StatusCode > 0 {
		return fmt.Sprintf("%s (status=%d): %v", e.Code, e.StatusCode, e.Err)
	}
	return fmt.Sprintf("%s: %v", e.Code, e.Err)
}

func (e *SendError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// IsRetryable returns true only when err is classified as ErrTransient.
func IsRetryable(err error) bool {
	return errors.Is(err, ErrTransient)
}

// ErrorCode extracts a stable, PII-free error code suitable for delivery ledger persistence.
func ErrorCode(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrHeaderInjection) {
		return "header_injection_rejected"
	}
	var se *SendError
	if errors.As(err, &se) && strings.TrimSpace(se.Code) != "" {
		return se.Code
	}
	return "send_failed"
}

func containsHeaderControl(v string) bool {
	return strings.ContainsAny(v, "\r\n\x00")
}

// ValidateEmailHeaders rejects empty required headers and any CR, LF, or NUL bytes fail-closed.
func ValidateEmailHeaders(msg Message) error {
	fields := []struct {
		name     string
		value    string
		required bool
	}{
		{name: "from", value: msg.From, required: true},
		{name: "reply_to", value: msg.ReplyTo, required: false},
		{name: "to", value: msg.To, required: true},
		{name: "subject", value: msg.Subject, required: true},
		{name: "idempotency_key", value: msg.IdempotencyKey, required: false},
	}
	for _, f := range fields {
		if containsHeaderControl(f.value) {
			return fmt.Errorf("%w: %w (%s contains CR/LF/NUL)", ErrPermanent, ErrHeaderInjection, f.name)
		}
		if f.required && strings.TrimSpace(f.value) == "" {
			return &SendError{
				Err:  ErrPermanent,
				Code: "missing_required_header",
			}
		}
	}
	return nil
}

// ValidateAttachments validates optional email attachments fail-closed before any network I/O.
func ValidateAttachments(attachments []Attachment) error {
	for _, att := range attachments {
		name := strings.TrimSpace(att.Filename)
		if name == "" || containsHeaderControl(name) || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
			return &SendError{
				Err:    ErrPermanent,
				Code:   "invalid_attachment",
				Detail: "attachment filename is empty or unsafe",
			}
		}
		ct := strings.ToLower(strings.TrimSpace(att.ContentType))
		if ct != "application/pdf" {
			return &SendError{
				Err:    ErrPermanent,
				Code:   "invalid_attachment",
				Detail: "unsupported attachment content type",
			}
		}
		if len(att.Content) == 0 || len(att.Content) > MaxAttachmentBytes {
			return &SendError{
				Err:    ErrPermanent,
				Code:   "invalid_attachment",
				Detail: "attachment size out of bounds",
			}
		}
	}
	return nil
}

// NormalizeRecipientEmail canonicalizes an email address by trimming, lowercasing,
// and stripping any +subaddress tag from the local part before '@'.
func NormalizeRecipientEmail(raw string) string {
	clean := strings.ToLower(strings.TrimSpace(raw))
	at := strings.LastIndex(clean, "@")
	if at <= 0 {
		return clean
	}
	local := clean[:at]
	domain := clean[at+1:]
	if plus := strings.Index(local, "+"); plus > 0 {
		local = local[:plus]
	}
	return local + "@" + domain
}

// NoopSender satisfies Sender without dialing any external network endpoint.
type NoopSender struct{}

// NewNoopSender constructs a safe unconfigured mail sender for local/CI or dark-launch runs.
func NewNoopSender() *NoopSender {
	return &NoopSender{}
}

func (n *NoopSender) Name() string     { return "noop" }
func (n *NoopSender) Configured() bool { return false }

func (n *NoopSender) Send(_ context.Context, _ Message) (SendResult, error) {
	return SendResult{
		Skipped:    true,
		SkipReason: "skipped_unconfigured",
	}, nil
}
