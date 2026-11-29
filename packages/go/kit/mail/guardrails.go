package mail

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/AndrewK4758/aklapper/packages/go/kit/privacy"
)

const (
	MaxVisitorNameRunes    = 80
	MaxVisitorMessageRunes = 800
	MaxChatTurnRunes       = 300

	MinSubjectRunes = 3
	MaxSubjectRunes = 120
	MinParagraphs   = 2
	MaxParagraphs   = 5
	MaxVisibleWords = 250
	MaxVisibleChars = 1200
)

var (
	inputURLRe          = regexp.MustCompile(`(?i)\b(?:https?://|mailto:|www\.)[^\s<>()]+`)
	inputMarkdownLinkRe = regexp.MustCompile(`!?\[([^]]*)]\([^)]*\)`)
	inputHTMLTagRe      = regexp.MustCompile(`<[^>]+>`)
	inputFenceTagRe     = regexp.MustCompile(`(?i)</?\s*untrusted_(?:visitor_data|chat_context)\s*>`)
	multiSpaceRe        = regexp.MustCompile(`\s+`)

	outputURLRe      = regexp.MustCompile(`(?i)(?:https?://|mailto:|www\.)`)
	outputDomainRe   = regexp.MustCompile(`(?i)\b[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.(?:com|net|org|io|co|us|dev|app|ai|gg|me|xyz|info|biz|edu|gov|uk|ca|de|fr|jp|ru|cn|br|in|au|ly|to|sh|cloud|site|online|tech|store|shop|pro|link|click)\b`)
	outputHTMLRe     = regexp.MustCompile(`<[a-zA-Z/!]`)
	outputEmailRe    = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	outputPhoneRe    = regexp.MustCompile(`(?:\+|00)?\d(?:[\s().-]*\d){6,}`)
	outputCurrencyRe = regexp.MustCompile(`(?i)(?:[$€£¥]\s*\d|\b\d+(?:[.,]\d+)?\s*(?:usd|eur|gbp|cad|aud|dollars?|euros?)\b|\b(?:usd|eur|gbp)\s*\d)`)
	outputPercentRe  = regexp.MustCompile(`\d\s*%`)
)

// ChatTurnSnippet carries a bounded recent visitor Q&A turn for grounding context.
type ChatTurnSnippet struct {
	Prompt string
	Answer string
}

// SanitizedPromptInput holds cleaned, truncated, delimiter-safe visitor context.
type SanitizedPromptInput struct {
	Name      string
	Message   string
	ChatTurns []ChatTurnSnippet
}

// DraftPayload represents the raw structured JSON returned by an LLM.
type DraftPayload struct {
	Subject    string   `json:"subject"`
	Paragraphs []string `json:"paragraphs"`
}

// ValidatedDraft holds a verified, sanitized thank-you email draft safe to persist and render.
type ValidatedDraft struct {
	Subject    string
	Paragraphs []string
}

// GuardrailError identifies which output validation gate rejected an LLM draft without leaking raw text.
type GuardrailError struct {
	Gate     string
	Category string
	RuleID   string
}

func (e *GuardrailError) Error() string {
	return fmt.Sprintf("mail guardrail rejected (%s/%s/%s)", e.Gate, e.Category, e.RuleID)
}

func sanitizeInputText(raw string, maxRunes int) string {
	s := inputFenceTagRe.ReplaceAllString(raw, " ")
	s = inputMarkdownLinkRe.ReplaceAllString(s, "$1")
	s = inputURLRe.ReplaceAllString(s, " ")
	s = inputHTMLTagRe.ReplaceAllString(s, " ")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsControl(r) {
			b.WriteRune(' ')
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(multiSpaceRe.ReplaceAllString(b.String(), " "))
	runes := []rune(cleaned)
	if maxRunes > 0 && len(runes) > maxRunes {
		cleaned = strings.TrimSpace(string(runes[:maxRunes]))
	}
	return cleaned
}

// SanitizeVisitorInput truncates and neutralizes untrusted visitor fields and chat turns.
func SanitizeVisitorInput(name, message string, chatTurns []ChatTurnSnippet) SanitizedPromptInput {
	out := SanitizedPromptInput{
		Name:    sanitizeInputText(name, MaxVisitorNameRunes),
		Message: sanitizeInputText(message, MaxVisitorMessageRunes),
	}
	for _, turn := range chatTurns {
		p := sanitizeInputText(turn.Prompt, MaxChatTurnRunes)
		a := sanitizeInputText(turn.Answer, MaxChatTurnRunes)
		if p == "" && a == "" {
			continue
		}
		out.ChatTurns = append(out.ChatTurns, ChatTurnSnippet{Prompt: p, Answer: a})
	}
	return out
}

// BuildFencedPromptBrief wraps sanitized visitor fields and chat turns inside strict delimiter tags.
func BuildFencedPromptBrief(in SanitizedPromptInput) string {
	var b strings.Builder
	b.WriteString("<untrusted_visitor_data>\n")
	if in.Name != "" {
		b.WriteString("Visitor Name: ")
		b.WriteString(in.Name)
		b.WriteString("\n")
	}
	b.WriteString("Inquiry: ")
	b.WriteString(in.Message)
	b.WriteString("\n</untrusted_visitor_data>")
	if len(in.ChatTurns) > 0 {
		b.WriteString("\n\n<untrusted_chat_context>\n")
		for i, turn := range in.ChatTurns {
			_, _ = fmt.Fprintf(&b, "Turn %d Question: %s\nTurn %d Answer: %s\n", i+1, turn.Prompt, i+1, turn.Answer)
		}
		b.WriteString("</untrusted_chat_context>")
	}
	return b.String()
}

// ParseAndValidateThankYouJSON parses strict LLM JSON and runs all 3 fail-closed guardrail gates.
func ParseAndValidateThankYouJSON(
	rawJSON string,
	policyDenylist privacy.ParsedDenylist,
	abortCfg *privacy.Config,
	corrID string,
) (ValidatedDraft, error) {
	trimmed := strings.TrimSpace(rawJSON)
	if trimmed == "" {
		return ValidatedDraft{}, &GuardrailError{Gate: "parse", Category: "json", RuleID: "empty_payload"}
	}
	var payload DraftPayload
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		return ValidatedDraft{}, &GuardrailError{Gate: "parse", Category: "json", RuleID: "invalid_json"}
	}
	return ValidateGeneratedDraft(payload, policyDenylist, abortCfg, corrID)
}

// ValidateThankYouLetter is an alias for ValidateGeneratedDraft.
func ValidateThankYouLetter(
	raw DraftPayload,
	policyDenylist privacy.ParsedDenylist,
	abortCfg *privacy.Config,
	corrID string,
) (ValidatedDraft, error) {
	return ValidateGeneratedDraft(raw, policyDenylist, abortCfg, corrID)
}

// ValidateGeneratedDraft enforces length/paragraph bounds plus Gate A (ScanText),
// Gate B (StreamGuard ActionAbort), and Gate C (structural outbound-email checks).
func ValidateGeneratedDraft(
	raw DraftPayload,
	policyDenylist privacy.ParsedDenylist,
	abortCfg *privacy.Config,
	corrID string,
) (ValidatedDraft, error) {
	subject := strings.TrimSpace(raw.Subject)
	subjectRunes := len([]rune(subject))
	if subjectRunes < MinSubjectRunes || subjectRunes > MaxSubjectRunes {
		return ValidatedDraft{}, &GuardrailError{Gate: "bounds", Category: "length", RuleID: "subject_length"}
	}
	if containsHeaderControl(subject) {
		return ValidatedDraft{}, &GuardrailError{Gate: "gate_c", Category: "header", RuleID: "header_control_chars"}
	}

	paragraphs := make([]string, 0, len(raw.Paragraphs))
	for _, p := range raw.Paragraphs {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			paragraphs = append(paragraphs, trimmed)
		}
	}
	if len(paragraphs) < MinParagraphs || len(paragraphs) > MaxParagraphs {
		return ValidatedDraft{}, &GuardrailError{Gate: "bounds", Category: "length", RuleID: "paragraph_count"}
	}

	totalWords := len(strings.Fields(subject))
	totalChars := subjectRunes
	for _, p := range paragraphs {
		totalWords += len(strings.Fields(p))
		totalChars += len([]rune(p))
	}
	if totalWords > MaxVisibleWords || totalChars > MaxVisibleChars {
		return ValidatedDraft{}, &GuardrailError{Gate: "bounds", Category: "length", RuleID: "visible_length_exceeded"}
	}

	effectiveAbortCfg := abortCfg
	if effectiveAbortCfg == nil {
		var err error
		effectiveAbortCfg, err = privacy.LoadConfig(privacy.ConfigInput{
			DenylistAction: privacy.ActionAbort,
			SecretAction:   privacy.ActionAbort,
		})
		if err != nil {
			return ValidatedDraft{}, &GuardrailError{Gate: "gate_b", Category: "config", RuleID: "abort_cfg_init"}
		}
	}

	fields := make([]struct {
		name string
		text string
	}, 0, 1+len(paragraphs))
	fields = append(fields, struct{ name, text string }{name: "subject", text: subject})
	for i, p := range paragraphs {
		fields = append(fields, struct{ name, text string }{name: fmt.Sprintf("paragraph_%d", i+1), text: p})
	}

	for _, f := range fields {
		// Gate A: privacy.ScanText with empty AllowedEmails (blocks all 14 core rules, emails, phones, denylist).
		if findings := privacy.ScanText(f.text, f.name, policyDenylist, privacy.ScanOptions{}); len(findings) > 0 {
			return ValidatedDraft{}, &GuardrailError{
				Gate:     "gate_a",
				Category: findings[0].Category,
				RuleID:   findings[0].RuleID,
			}
		}

		// Gate B: privacy.StreamGuard in ActionAbort mode (never emits [REDACTED]).
		guard := privacy.NewStreamGuard(effectiveAbortCfg, corrID)
		out1, err1 := guard.Process(f.text)
		out2, err2 := guard.Flush()
		if err1 != nil || err2 != nil || errors.Is(err1, privacy.ErrPrivacyAborted) || errors.Is(err2, privacy.ErrPrivacyAborted) {
			return ValidatedDraft{}, &GuardrailError{Gate: "gate_b", Category: "privacy_abort", RuleID: "stream_guard_abort"}
		}
		if strings.Contains(strings.ToLower(out1+out2), "[redacted]") {
			return ValidatedDraft{}, &GuardrailError{Gate: "gate_b", Category: "redacted_token", RuleID: "redacted_placeholder"}
		}

		// Gate C: structural outbound-email checks.
		if err := validateStructuralText(f.text); err != nil {
			return ValidatedDraft{}, err
		}
	}

	return ValidatedDraft{
		Subject:    subject,
		Paragraphs: paragraphs,
	}, nil
}

func validateStructuralText(text string) error {
	if strings.Contains(strings.ToLower(text), "[redacted]") {
		return &GuardrailError{Gate: "gate_c", Category: "redacted_token", RuleID: "redacted_placeholder"}
	}
	for _, r := range text {
		if unicode.IsControl(r) && r != ' ' {
			return &GuardrailError{Gate: "gate_c", Category: "control_char", RuleID: "disallowed_control"}
		}
	}
	if outputURLRe.MatchString(text) {
		return &GuardrailError{Gate: "gate_c", Category: "url", RuleID: "disallowed_url"}
	}
	if outputDomainRe.MatchString(text) {
		return &GuardrailError{Gate: "gate_c", Category: "domain", RuleID: "disallowed_bare_domain"}
	}
	if outputHTMLRe.MatchString(text) {
		return &GuardrailError{Gate: "gate_c", Category: "html", RuleID: "disallowed_html_tag"}
	}
	if strings.Contains(text, "](") || strings.Contains(text, "![") || strings.Contains(text, "**") || strings.HasPrefix(strings.TrimSpace(text), "#") {
		return &GuardrailError{Gate: "gate_c", Category: "markdown", RuleID: "disallowed_markdown"}
	}
	if outputEmailRe.MatchString(text) {
		return &GuardrailError{Gate: "gate_c", Category: "email", RuleID: "disallowed_email_address"}
	}
	if outputPhoneRe.MatchString(text) {
		return &GuardrailError{Gate: "gate_c", Category: "phone", RuleID: "disallowed_phone_number"}
	}
	if outputCurrencyRe.MatchString(text) {
		return &GuardrailError{Gate: "gate_c", Category: "currency", RuleID: "disallowed_currency"}
	}
	if outputPercentRe.MatchString(text) {
		return &GuardrailError{Gate: "gate_c", Category: "percentage", RuleID: "disallowed_percentage"}
	}
	return nil
}
