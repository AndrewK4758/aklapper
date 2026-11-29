package mail

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestThankYouTemplateConfig_RenderWithAutoEscapingAndLockedFooter(t *testing.T) {
	cfg := DefaultThankYouTemplateConfig()
	cfg.HeaderEyebrow = "A & B <Studio>"
	cfg.HeaderSubtitle = "solar-forge.studio"
	cfg.SignatureClosing = "Warmly,"
	cfg.SignatureName = "Andrew K."
	cfg.FooterTagline = "Custom tagline <tag> & notes."

	draft := ValidatedDraft{
		Subject: "Thanks for connecting",
		Paragraphs: []string{
			"First paragraph about your message.",
			"Second paragraph with follow-up timing.",
		},
	}

	htmlBody, textBody, err := RenderThankYouEmailWithTemplate("Jordan", draft, cfg)
	if err != nil {
		t.Fatalf("RenderThankYouEmailWithTemplate failed: %v", err)
	}

	if !strings.Contains(htmlBody, "A &amp; B &lt;Studio&gt;") {
		t.Fatalf("expected auto-escaped headerEyebrow in HTML, got: %s", htmlBody)
	}
	if !strings.Contains(htmlBody, "solar-forge.studio") {
		t.Fatalf("expected custom headerSubtitle in HTML")
	}
	if !strings.Contains(htmlBody, "Custom tagline &lt;tag&gt; &amp; notes.") {
		t.Fatalf("expected auto-escaped footerTagline in HTML")
	}
	if !strings.Contains(htmlBody, `href="https://andrew-k.us"`) || !strings.Contains(htmlBody, "andrew@andrew-k.us") {
		t.Fatalf("expected locked brand URL and reply-to in HTML")
	}
	if !strings.Contains(htmlBody, "Warmly,") || !strings.Contains(htmlBody, "Andrew K.") ||
		!strings.Contains(htmlBody, `href="https://github.com/AndrewK4758"`) ||
		!strings.Contains(htmlBody, `href="https://linkedin.com/in/andrew-klapper-a9204b23b/"`) {
		t.Fatalf("expected custom signature and locked social links in HTML")
	}

	if !strings.Contains(textBody, "Hi Jordan,") {
		t.Fatalf("expected greeting in plain text")
	}
	wantSig := "Warmly,\n\nAndrew K.\nGitHub:   https://github.com/AndrewK4758\nLinkedIn: https://linkedin.com/in/andrew-klapper-a9204b23b/"
	if !strings.Contains(textBody, wantSig) {
		t.Fatalf("expected custom signature with locked social links in plain text, got:\n%s", textBody)
	}
	if !strings.Contains(textBody, "https://andrew-k.us") ||
		!strings.Contains(textBody, "Reply directly to andrew@andrew-k.us. Custom tagline <tag> & notes.") {
		t.Fatalf("expected locked footer lines + custom tagline in plain text, got:\n%s", textBody)
	}
}

func TestParseThankYouTemplateConfig_PerFieldFallbackAndCorruptJSON(t *testing.T) {
	defaults := DefaultThankYouTemplateConfig()

	// Partial/invalid fields: valid headerEyebrow, missing signatureName, overlong fallbackSubject
	partialJSON := `{
		"headerEyebrow": "CUSTOM STUDIO",
		"headerSubtitle": "andrew-k.us",
		"fallbackSubject": "` + strings.Repeat("x", MaxSubjectRunes+5) + `",
		"fallbackParagraphs": ["First custom fallback paragraph.", "Second custom fallback paragraph."],
		"signatureClosing": "Cheers,",
		"footerTagline": "Reply anytime."
	}`
	cfg, defaulted, err := ParseThankYouTemplateConfig(partialJSON)
	if err != nil {
		t.Fatalf("unexpected JSON parse error for partial valid JSON: %v", err)
	}
	if cfg.HeaderEyebrow != "CUSTOM STUDIO" {
		t.Fatalf("expected valid headerEyebrow preserved, got %q", cfg.HeaderEyebrow)
	}
	if cfg.SignatureName != defaults.SignatureName {
		t.Fatalf("expected missing signatureName to fall back to default, got %q", cfg.SignatureName)
	}
	if cfg.FallbackSubject != defaults.FallbackSubject {
		t.Fatalf("expected overlong fallbackSubject to fall back to default, got %q", cfg.FallbackSubject)
	}
	joined := strings.Join(defaulted, ",")
	if !strings.Contains(joined, "signatureName") || !strings.Contains(joined, "fallbackSubject") {
		t.Fatalf("expected defaultedFields to contain signatureName and fallbackSubject, got %v", defaulted)
	}

	// Corrupt JSON falls back completely to compiled defaults and returns parse error
	corruptCfg, corruptDefaulted, corruptErr := ParseThankYouTemplateConfig("{not-json")
	if corruptErr == nil {
		t.Fatalf("expected parse error for malformed JSON")
	}
	if len(corruptDefaulted) == 0 {
		t.Fatalf("expected defaulted fields reported on malformed JSON")
	}
	if corruptCfg.HeaderEyebrow != defaults.HeaderEyebrow ||
		corruptCfg.FallbackSubject != defaults.FallbackSubject ||
		corruptCfg.FooterTagline != defaults.FooterTagline {
		t.Fatalf("expected full fallback to defaults on corrupt JSON, got %+v", corruptCfg)
	}
}

func TestValidateThankYouTemplateConfigJSON_StrictBoundsAndParity(t *testing.T) {
	defaults := DefaultThankYouTemplateConfig()
	raw, err := json.Marshal(defaults)
	if err != nil {
		t.Fatalf("marshal defaults: %v", err)
	}
	validated, err := ValidateThankYouTemplateConfigJSON(string(raw))
	if err != nil {
		t.Fatalf("expected default template config to validate cleanly, got: %v", err)
	}
	if validated.HeaderEyebrow != "ANDREW KLAPPER" || validated.FallbackSubject != "Thank you for reaching out" {
		t.Fatalf("unexpected validated defaults: %+v", validated)
	}

	// Invalid cases: 1 paragraph, HTML tag, URL, email, CRLF
	invalidPayloads := []string{
		`{"headerEyebrow":"OK","headerSubtitle":"andrew-k.us","fallbackSubject":"Valid","fallbackParagraphs":["Only one."],"signatureClosing":"Best,","signatureName":"Andrew","footerTagline":"Reply."}`,
		`{"headerEyebrow":"<script>x</script>","headerSubtitle":"andrew-k.us","fallbackSubject":"Valid","fallbackParagraphs":["One.","Two."],"signatureClosing":"Best,","signatureName":"Andrew","footerTagline":"Reply."}`,
		`{"headerEyebrow":"OK","headerSubtitle":"andrew-k.us","fallbackSubject":"Valid","fallbackParagraphs":["One.","Two."],"signatureClosing":"Best,","signatureName":"Andrew","footerTagline":"Visit https://evil.example"}`,
		`{"headerEyebrow":"OK","headerSubtitle":"andrew-k.us","fallbackSubject":"Valid","fallbackParagraphs":["One.","Two."],"signatureClosing":"Best,","signatureName":"leak@example.com","footerTagline":"Reply."}`,
		`{"headerEyebrow":"OK","headerSubtitle":"andrew-k.us","fallbackSubject":"Hi\r\nBcc: x","fallbackParagraphs":["One.","Two."],"signatureClosing":"Best,","signatureName":"Andrew","footerTagline":"Reply."}`,
	}
	for i, payload := range invalidPayloads {
		if _, vErr := ValidateThankYouTemplateConfigJSON(payload); vErr == nil {
			t.Fatalf("case %d: expected ValidateThankYouTemplateConfigJSON to reject %s", i, payload)
		}
	}

	// Fallback draft builder uses custom config
	customCfg := defaults
	customCfg.FallbackSubject = "Custom Fallback Subject"
	customCfg.FallbackParagraphs = []string{"Custom p1.", "Custom p2."}
	fb := BuildDeterministicFallbackDraftWithTemplate("Jordan", customCfg)
	if fb.Subject != "Custom Fallback Subject" || len(fb.Paragraphs) != 2 || fb.Paragraphs[0] != "Custom p1." {
		t.Fatalf("unexpected custom fallback draft: %+v", fb)
	}
}
