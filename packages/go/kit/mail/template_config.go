package mail

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	MaxHeaderEyebrowRunes     = 80
	MaxHeaderSubtitleRunes    = 80
	MaxFallbackParagraphRunes = 600
	MaxSignatureClosingRunes  = 80
	MaxSignatureNameRunes     = 80
	MaxFooterTaglineRunes     = 160
)

// ThankYouTemplateConfig holds CMS-editable plain-text copy for the Solar Forge contact thank-you email.
// Brand URL (https://andrew-k.us) and reply-to (andrew@andrew-k.us) stay locked in template.go.
type ThankYouTemplateConfig struct {
	HeaderEyebrow      string   `json:"headerEyebrow"`
	HeaderSubtitle     string   `json:"headerSubtitle"`
	FallbackSubject    string   `json:"fallbackSubject"`
	FallbackParagraphs []string `json:"fallbackParagraphs"`
	SignatureClosing   string   `json:"signatureClosing"`
	SignatureName      string   `json:"signatureName"`
	FooterTagline      string   `json:"footerTagline"`
}

// DefaultThankYouTemplateConfig returns the compiled Solar Forge thank-you email template defaults.
func DefaultThankYouTemplateConfig() ThankYouTemplateConfig {
	return ThankYouTemplateConfig{
		HeaderEyebrow:   "ANDREW KLAPPER",
		HeaderSubtitle:  "andrew-k.us",
		FallbackSubject: "Thank you for reaching out",
		FallbackParagraphs: []string{
			"Thank you for taking the time to send a message through my portfolio site. I have received your inquiry and will review the details shortly.",
			"I appreciate your interest and will follow up directly as soon as I have had a chance to look everything over.",
		},
		SignatureClosing: "Best regards,",
		SignatureName:    "Andrew Klapper",
		FooterTagline:    "If you have additional details to share, just reply directly.",
	}
}

func hasForbiddenControlChar(value string) bool {
	for _, r := range value {
		if r <= 0x1f || r == 0x7f {
			return true
		}
	}
	return false
}

func validateTemplatePlainText(raw string, minRunes, maxRunes int, fieldName string) (string, error) {
	if hasForbiddenControlChar(raw) {
		return "", fmt.Errorf("%s must not contain control characters", fieldName)
	}
	trimmed := strings.TrimSpace(raw)
	n := len([]rune(trimmed))
	if n < minRunes || n > maxRunes {
		return "", fmt.Errorf("%s length must be between %d and %d characters", fieldName, minRunes, maxRunes)
	}
	if outputHTMLRe.MatchString(trimmed) {
		return "", fmt.Errorf("%s must be plain text without HTML markup", fieldName)
	}
	if outputURLRe.MatchString(trimmed) {
		return "", fmt.Errorf("%s must not contain URLs", fieldName)
	}
	if strings.Contains(trimmed, "@") {
		return "", fmt.Errorf("%s must not contain email addresses", fieldName)
	}
	return trimmed, nil
}

func validateTemplateParagraphs(raw []string) ([]string, error) {
	if len(raw) < MinParagraphs || len(raw) > MaxParagraphs {
		return nil, fmt.Errorf("fallbackParagraphs must contain between %d and %d paragraphs", MinParagraphs, MaxParagraphs)
	}
	cleaned := make([]string, 0, len(raw))
	totalChars := 0
	totalWords := 0
	for i, p := range raw {
		v, err := validateTemplatePlainText(p, 1, MaxFallbackParagraphRunes, fmt.Sprintf("fallbackParagraphs[%d]", i))
		if err != nil {
			return nil, err
		}
		cleaned = append(cleaned, v)
		totalChars += len([]rune(v))
		totalWords += len(strings.Fields(v))
	}
	if totalChars > MaxVisibleChars {
		return nil, fmt.Errorf("fallbackParagraphs combined must be at most %d characters", MaxVisibleChars)
	}
	if totalWords > MaxVisibleWords {
		return nil, fmt.Errorf("fallbackParagraphs combined must be at most %d words", MaxVisibleWords)
	}
	return cleaned, nil
}

// ValidateThankYouTemplateConfigJSON strictly validates raw JSON against all portal-contact-email bounds.
func ValidateThankYouTemplateConfigJSON(rawJSON string) (ThankYouTemplateConfig, error) {
	if strings.TrimSpace(rawJSON) == "" {
		return ThankYouTemplateConfig{}, errors.New("portal-contact-email metadata JSON is required")
	}
	var candidate ThankYouTemplateConfig
	if err := json.Unmarshal([]byte(rawJSON), &candidate); err != nil {
		return ThankYouTemplateConfig{}, fmt.Errorf("invalid portal-contact-email JSON: %w", err)
	}

	eyebrow, err := validateTemplatePlainText(candidate.HeaderEyebrow, 1, MaxHeaderEyebrowRunes, "headerEyebrow")
	if err != nil {
		return ThankYouTemplateConfig{}, err
	}
	subtitle, err := validateTemplatePlainText(candidate.HeaderSubtitle, 1, MaxHeaderSubtitleRunes, "headerSubtitle")
	if err != nil {
		return ThankYouTemplateConfig{}, err
	}
	subject, err := validateTemplatePlainText(candidate.FallbackSubject, MinSubjectRunes, MaxSubjectRunes, "fallbackSubject")
	if err != nil {
		return ThankYouTemplateConfig{}, err
	}
	paragraphs, err := validateTemplateParagraphs(candidate.FallbackParagraphs)
	if err != nil {
		return ThankYouTemplateConfig{}, err
	}
	closing, err := validateTemplatePlainText(candidate.SignatureClosing, 1, MaxSignatureClosingRunes, "signatureClosing")
	if err != nil {
		return ThankYouTemplateConfig{}, err
	}
	sigName, err := validateTemplatePlainText(candidate.SignatureName, 1, MaxSignatureNameRunes, "signatureName")
	if err != nil {
		return ThankYouTemplateConfig{}, err
	}
	tagline, err := validateTemplatePlainText(candidate.FooterTagline, 1, MaxFooterTaglineRunes, "footerTagline")
	if err != nil {
		return ThankYouTemplateConfig{}, err
	}

	return ThankYouTemplateConfig{
		HeaderEyebrow:      eyebrow,
		HeaderSubtitle:     subtitle,
		FallbackSubject:    subject,
		FallbackParagraphs: paragraphs,
		SignatureClosing:   closing,
		SignatureName:      sigName,
		FooterTagline:      tagline,
	}, nil
}

// ParseThankYouTemplateConfig parses raw JSON and falls back per-field to compiled defaults for any missing or invalid fields.
func ParseThankYouTemplateConfig(rawJSON string) (ThankYouTemplateConfig, []string, error) {
	defaults := DefaultThankYouTemplateConfig()
	allFields := []string{
		"headerEyebrow",
		"headerSubtitle",
		"fallbackSubject",
		"fallbackParagraphs",
		"signatureClosing",
		"signatureName",
		"footerTagline",
	}

	if strings.TrimSpace(rawJSON) == "" {
		return defaults, allFields, errors.New("empty portal-contact-email JSON")
	}

	var candidate ThankYouTemplateConfig
	if err := json.Unmarshal([]byte(rawJSON), &candidate); err != nil {
		return defaults, allFields, fmt.Errorf("parse portal-contact-email JSON: %w", err)
	}

	resolved := defaults
	var defaulted []string

	if v, err := validateTemplatePlainText(candidate.HeaderEyebrow, 1, MaxHeaderEyebrowRunes, "headerEyebrow"); err == nil {
		resolved.HeaderEyebrow = v
	} else {
		defaulted = append(defaulted, "headerEyebrow")
	}
	if v, err := validateTemplatePlainText(candidate.HeaderSubtitle, 1, MaxHeaderSubtitleRunes, "headerSubtitle"); err == nil {
		resolved.HeaderSubtitle = v
	} else {
		defaulted = append(defaulted, "headerSubtitle")
	}
	if v, err := validateTemplatePlainText(candidate.FallbackSubject, MinSubjectRunes, MaxSubjectRunes, "fallbackSubject"); err == nil {
		resolved.FallbackSubject = v
	} else {
		defaulted = append(defaulted, "fallbackSubject")
	}
	if v, err := validateTemplateParagraphs(candidate.FallbackParagraphs); err == nil {
		resolved.FallbackParagraphs = v
	} else {
		defaulted = append(defaulted, "fallbackParagraphs")
	}
	if v, err := validateTemplatePlainText(candidate.SignatureClosing, 1, MaxSignatureClosingRunes, "signatureClosing"); err == nil {
		resolved.SignatureClosing = v
	} else {
		defaulted = append(defaulted, "signatureClosing")
	}
	if v, err := validateTemplatePlainText(candidate.SignatureName, 1, MaxSignatureNameRunes, "signatureName"); err == nil {
		resolved.SignatureName = v
	} else {
		defaulted = append(defaulted, "signatureName")
	}
	if v, err := validateTemplatePlainText(candidate.FooterTagline, 1, MaxFooterTaglineRunes, "footerTagline"); err == nil {
		resolved.FooterTagline = v
	} else {
		defaulted = append(defaulted, "footerTagline")
	}

	return resolved, defaulted, nil
}
