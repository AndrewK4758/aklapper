package main

import (
	_ "embed"
	"fmt"
	"regexp"
	"strings"

	"github.com/AndrewK4758/aklapper/packages/go/kit/mail"
)

const (
	pricingGuidePDFFilename    = "andrew-klapper-pricing-guide.pdf"
	pricingGuidePDFContentType = "application/pdf"
	pricingGuidePublicURL      = "https://andrew-k.us/pricing-guide"
	pricingGuidePDFPublicURL   = "https://andrew-k.us/pricing-guide.pdf"
	pricingFollowUpSubject     = "Andrew Klapper Engineering Pricing Guide"
)

//go:embed assets/andrew-klapper-pricing-guide.pdf
var pricingGuidePDFBytes []byte

var pricingIntentRe = regexp.MustCompile(
	`(?i)\b(` +
		`pricing(?:\s+guide|\s+sheet|\s+tiers?)?|` +
		`rate\s+card|` +
		`hourly\s+rates?|` +
		`day\s+rates?|` +
		`consulting\s+rates?|` +
		`billing\s+rates?|` +
		`your\s+rates?|` +
		`retainer(?:\s+rates?|\s+pricing|\s+packages?)?|` +
		`quote|quotation|` +
		`cost\s+(?:to\s+build|estimate|breakdown|range)|` +
		`how\s+much\s+(?:do\s+you\s+charge|does\s+it\s+cost|would\s+it\s+cost|for\s+a)|` +
		`what\s+(?:do\s+you\s+charge|are\s+your\s+rates|is\s+your\s+rate)|` +
		`budget\s+(?:range|estimate)|` +
		`project\s+estimate|` +
		`engagement\s+models?` +
		`)\b`,
)

// detectPricingIntent returns true when any supplied text expresses explicit interest in
// engineering rates, pricing, quotes, retainers, or engagement estimates.
func detectPricingIntent(texts ...string) bool {
	for _, raw := range texts {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		if pricingIntentRe.MatchString(raw) {
			return true
		}
	}
	return false
}

func pricingGuideAttachment() mail.Attachment {
	return mail.Attachment{
		Filename:    pricingGuidePDFFilename,
		ContentType: pricingGuidePDFContentType,
		Content:     pricingGuidePDFBytes,
	}
}

const pricingGuideHTMLCallout = `<div style="margin:20px 0;padding:16px 18px;background-color:#121110;border:1px solid #383530;border-left:3px solid #FFD300;border-radius:8px;">` +
	`<p style="margin:0 0 8px 0;font-size:12px;letter-spacing:0.08em;text-transform:uppercase;color:#FFD300;font-weight:700;">Engineering Pricing Guide</p>` +
	`<p style="margin:0 0 10px 0;font-size:14px;line-height:1.55;color:#E8E2D5;">I have attached my current Engineering Pricing Guide PDF (andrew-klapper-pricing-guide.pdf) covering web, native, embedded Linux, and applied AI engagements with and without AI acceleration.</p>` +
	`<p style="margin:0;font-size:14px;line-height:1.55;color:#CFC6B8;">View online: <a href="` + pricingGuidePublicURL + `" style="color:#FFD300;text-decoration:underline;">` + pricingGuidePublicURL + `</a> | Direct PDF: <a href="` + pricingGuidePDFPublicURL + `" style="color:#FFD300;text-decoration:underline;">` + pricingGuidePDFPublicURL + `</a></p>` +
	`</div>`

const pricingGuideTextCallout = "\nEngineering Pricing Guide:\n" +
	"I have attached my current Engineering Pricing Guide PDF (andrew-klapper-pricing-guide.pdf) covering web, native, embedded Linux, and applied AI engagements with and without AI acceleration.\n" +
	"View online: " + pricingGuidePublicURL + "\n" +
	"Direct PDF: " + pricingGuidePDFPublicURL + "\n"

// enrichThankYouEmailWithPricingGuide inserts the Solar Forge pricing guide callout into
// both HTML and plain-text bodies while preserving the existing footer and signature.
func enrichThankYouEmailWithPricingGuide(htmlBody, textBody string) (string, string) {
	enrichedHTML := htmlBody
	if idx := strings.LastIndex(htmlBody, "</body>"); idx >= 0 {
		enrichedHTML = htmlBody[:idx] + pricingGuideHTMLCallout + htmlBody[idx:]
	} else {
		enrichedHTML = htmlBody + pricingGuideHTMLCallout
	}

	enrichedText := strings.TrimRight(textBody, "\n") + "\n" + pricingGuideTextCallout
	return enrichedHTML, enrichedText
}

func renderStandalonePricingFollowUpEmail(visitorName string) (string, string, string, error) {
	draft := mail.ValidatedDraft{
		Subject: pricingFollowUpSubject,
		Paragraphs: []string{
			"Thanks for asking about my engineering rates and engagement models. I have attached my current Engineering Pricing Guide PDF for your review, and you can also open the web version anytime using the link below.",
			"Reply directly to this email with your project scope, target timeline, and whether you prefer traditional delivery or AI-accelerated engineering, and I will follow up with a tailored estimate.",
		},
	}
	htmlBody, textBody, err := mail.RenderThankYouEmailWithTemplate(
		strings.TrimSpace(visitorName),
		draft,
		mail.DefaultThankYouTemplateConfig(),
	)
	if err != nil {
		return "", "", "", fmt.Errorf("render pricing follow-up email: %w", err)
	}
	htmlBody, textBody = enrichThankYouEmailWithPricingGuide(htmlBody, textBody)
	return draft.Subject, htmlBody, textBody, nil
}
