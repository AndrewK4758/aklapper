package mail

import (
	"bytes"
	"errors"
	"fmt"
	htmltmpl "html/template"
	"regexp"
	"strings"
	texttmpl "text/template"
)

var safeGreetingNameRe = regexp.MustCompile(`^[\p{L}\p{M}]+(?:['-][\p{L}\p{M}]+)*$`)

// EmailBlockKind identifies a typed layout block supported by the shared brand email renderer.
type EmailBlockKind string

const (
	BlockHeading   EmailBlockKind = "heading"
	BlockParagraph EmailBlockKind = "paragraph"
	BlockNote      EmailBlockKind = "note"
	BlockButton    EmailBlockKind = "button"
	BlockDetails   EmailBlockKind = "details"
	BlockLinks     EmailBlockKind = "links"
)

// DetailItem is a key/value entry inside a BlockDetails block.
type DetailItem struct {
	Label string
	Value string
}

// LinkItem is a trusted static link entry inside a BlockLinks block.
type LinkItem struct {
	Label string
	URL   string
}

// EmailBlock represents one structured content section rendered identically to HTML and plain text.
type EmailBlock struct {
	Kind    EmailBlockKind
	Text    string
	Label   string
	URL     string
	Details []DetailItem
	Links   []LinkItem
}

type templateModel struct {
	Subject        string
	HeaderEyebrow  string
	HeaderSubtitle string
	FooterTagline  string
	Blocks         []EmailBlock
}

var brandHTMLTemplate = htmltmpl.Must(htmltmpl.New("solar_forge_html").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Subject}}</title>
</head>
<body style="margin:0;padding:0;background-color:#0f172a;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;color:#1e293b;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="background-color:#0f172a;padding:24px 12px;">
<tr><td align="center">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="max-width:600px;background-color:#f8fafc;border-radius:10px;overflow:hidden;border:1px solid #334155;">
<tr><td style="background-color:#0f172a;padding:20px 28px;border-bottom:3px solid #f59e0b;">
<div style="font-size:18px;font-weight:700;letter-spacing:0.04em;color:#f8fafc;">{{.HeaderEyebrow}}</div>
<div style="font-size:12px;color:#f59e0b;margin-top:4px;">{{.HeaderSubtitle}}</div>
</td></tr>
<tr><td style="padding:28px;">
{{- range .Blocks}}
{{- if eq .Kind "heading"}}
<h1 style="margin:0 0 16px 0;font-size:20px;line-height:1.35;color:#0f172a;">{{.Text}}</h1>
{{- else if eq .Kind "paragraph"}}
<p style="margin:0 0 16px 0;font-size:15px;line-height:1.6;color:#1e293b;">{{.Text}}</p>
{{- else if eq .Kind "note"}}
<div style="margin:16px 0;padding:12px 16px;background-color:#fffbeb;border-left:4px solid #f59e0b;font-size:14px;line-height:1.5;color:#475569;">{{.Text}}</div>
{{- else if eq .Kind "button"}}
<div style="margin:20px 0;"><a href="{{.URL}}" style="display:inline-block;padding:10px 18px;background-color:#f59e0b;color:#0f172a;text-decoration:none;font-weight:600;border-radius:6px;font-size:14px;">{{.Label}}</a></div>
{{- else if eq .Kind "details"}}
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin:16px 0;border-collapse:collapse;">
{{- range .Details}}
<tr><td style="padding:6px 0;font-size:13px;font-weight:600;color:#475569;width:140px;">{{.Label}}</td><td style="padding:6px 0;font-size:14px;color:#1e293b;">{{.Value}}</td></tr>
{{- end}}
</table>
{{- else if eq .Kind "links"}}
<p style="margin:16px 0;font-size:14px;line-height:1.6;">
{{- range $i, $link := .Links}}{{if $i}} &middot; {{end}}<a href="{{$link.URL}}" style="color:#b45309;text-decoration:underline;">{{$link.Label}}</a>{{end}}
</p>
{{- end}}
{{- end}}
</td></tr>
<tr><td style="background-color:#f1f5f9;padding:16px 28px;border-top:1px solid #e2e8f0;font-size:12px;line-height:1.5;color:#475569;">
Andrew Klapper // <a href="https://andrew-k.us" style="color:#0f172a;text-decoration:underline;">andrew-k.us</a><br>
Reply directly to andrew@andrew-k.us. {{.FooterTagline}}
</td></tr>
</table>
</td></tr>
</table>
</body>
</html>`))

var brandTextTemplate = texttmpl.Must(texttmpl.New("solar_forge_text").Parse(`{{- range .Blocks -}}
{{- if eq .Kind "heading"}}{{.Text}}

{{else if eq .Kind "paragraph"}}{{.Text}}

{{else if eq .Kind "note"}}Note: {{.Text}}

{{else if eq .Kind "button"}}{{.Label}}: {{.URL}}

{{else if eq .Kind "details"}}{{range .Details}}{{.Label}}: {{.Value}}
{{end}}
{{else if eq .Kind "links"}}{{range .Links}}{{.Label}}: {{.URL}}
{{end}}
{{end -}}
{{- end -}}
--
Andrew Klapper // andrew-k.us
https://andrew-k.us
Reply directly to andrew@andrew-k.us. {{.FooterTagline}}`))

func resolveChromeConfig(cfg ThankYouTemplateConfig) ThankYouTemplateConfig {
	defaults := DefaultThankYouTemplateConfig()
	if strings.TrimSpace(cfg.HeaderEyebrow) == "" {
		cfg.HeaderEyebrow = defaults.HeaderEyebrow
	}
	if strings.TrimSpace(cfg.HeaderSubtitle) == "" {
		cfg.HeaderSubtitle = defaults.HeaderSubtitle
	}
	if strings.TrimSpace(cfg.FooterTagline) == "" {
		cfg.FooterTagline = defaults.FooterTagline
	}
	if strings.TrimSpace(cfg.SignatureClosing) == "" {
		cfg.SignatureClosing = defaults.SignatureClosing
	}
	if strings.TrimSpace(cfg.SignatureName) == "" {
		cfg.SignatureName = defaults.SignatureName
	}
	return cfg
}

// RenderBlocksEmailWithTemplate renders typed content blocks into paired Solar Forge HTML and plain-text bodies using cfg.
func RenderBlocksEmailWithTemplate(subject string, blocks []EmailBlock, cfg ThankYouTemplateConfig) (string, string, error) {
	if strings.TrimSpace(subject) == "" {
		return "", "", errors.New("email subject is required")
	}
	if len(blocks) == 0 {
		return "", "", errors.New("email blocks must not be empty")
	}
	resolved := resolveChromeConfig(cfg)
	model := templateModel{
		Subject:        strings.TrimSpace(subject),
		HeaderEyebrow:  resolved.HeaderEyebrow,
		HeaderSubtitle: resolved.HeaderSubtitle,
		FooterTagline:  resolved.FooterTagline,
		Blocks:         blocks,
	}
	var htmlBuf bytes.Buffer
	if err := brandHTMLTemplate.Execute(&htmlBuf, model); err != nil {
		return "", "", fmt.Errorf("render html email: %w", err)
	}
	var textBuf bytes.Buffer
	if err := brandTextTemplate.Execute(&textBuf, model); err != nil {
		return "", "", fmt.Errorf("render text email: %w", err)
	}
	return htmlBuf.String(), strings.TrimSpace(textBuf.String()), nil
}

// RenderBlocksEmail renders typed content blocks into paired Solar Forge HTML and plain-text bodies with compiled defaults.
func RenderBlocksEmail(subject string, blocks []EmailBlock) (string, string, error) {
	return RenderBlocksEmailWithTemplate(subject, blocks, DefaultThankYouTemplateConfig())
}

func extractFirstName(visitorName string) string {
	fields := strings.Fields(strings.TrimSpace(visitorName))
	if len(fields) == 0 {
		return ""
	}
	first := fields[0]
	if len([]rune(first)) > 40 {
		first = string([]rune(first)[:40])
	}
	if !safeGreetingNameRe.MatchString(first) || validateStructuralText(first) != nil {
		return ""
	}
	return first
}

// RenderThankYouEmailWithTemplate renders a validated thank-you draft using CMS template overrides.
func RenderThankYouEmailWithTemplate(visitorName string, draft ValidatedDraft, cfg ThankYouTemplateConfig) (string, string, error) {
	if strings.TrimSpace(draft.Subject) == "" {
		return "", "", errors.New("thank-you draft subject must not be empty")
	}
	if len(draft.Paragraphs) == 0 {
		return "", "", errors.New("thank-you draft paragraphs must not be empty")
	}

	greeting := "Hi there,"
	if first := extractFirstName(visitorName); first != "" {
		greeting = fmt.Sprintf("Hi %s,", first)
	}

	blocks := make([]EmailBlock, 0, len(draft.Paragraphs)+2)
	blocks = append(blocks, EmailBlock{Kind: BlockParagraph, Text: greeting})
	for _, p := range draft.Paragraphs {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		blocks = append(blocks, EmailBlock{Kind: BlockParagraph, Text: trimmed})
	}
	if len(blocks) <= 1 {
		return "", "", errors.New("thank-you draft contains no non-empty paragraphs")
	}
	resolved := resolveChromeConfig(cfg)
	blocks = append(blocks, EmailBlock{
		Kind: BlockParagraph,
		Text: resolved.SignatureClosing + "\n" + resolved.SignatureName,
	})

	return RenderBlocksEmailWithTemplate(draft.Subject, blocks, resolved)
}

// RenderThankYouEmail renders a validated thank-you draft into paired Solar Forge HTML and plain text with compiled defaults.
func RenderThankYouEmail(visitorName string, draft ValidatedDraft) (string, string, error) {
	return RenderThankYouEmailWithTemplate(visitorName, draft, DefaultThankYouTemplateConfig())
}

// BuildDeterministicFallbackDraftWithTemplate returns a guardrail-safe fallback thank-you draft from cfg.
func BuildDeterministicFallbackDraftWithTemplate(_ string, cfg ThankYouTemplateConfig) ValidatedDraft {
	defaults := DefaultThankYouTemplateConfig()
	subject := strings.TrimSpace(cfg.FallbackSubject)
	if subject == "" {
		subject = defaults.FallbackSubject
	}
	var paragraphs []string
	for _, p := range cfg.FallbackParagraphs {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			paragraphs = append(paragraphs, trimmed)
		}
	}
	if len(paragraphs) < MinParagraphs {
		paragraphs = append([]string(nil), defaults.FallbackParagraphs...)
	}
	return ValidatedDraft{
		Subject:    subject,
		Paragraphs: paragraphs,
	}
}

// BuildDeterministicFallbackDraft returns a guaranteed guardrail-safe brand thank-you draft using compiled defaults.
func BuildDeterministicFallbackDraft(visitorName string) ValidatedDraft {
	return BuildDeterministicFallbackDraftWithTemplate(visitorName, DefaultThankYouTemplateConfig())
}

// BuildFallbackThankYou is an alias for BuildDeterministicFallbackDraft.
func BuildFallbackThankYou(firstName string) ValidatedDraft {
	return BuildDeterministicFallbackDraft(firstName)
}
