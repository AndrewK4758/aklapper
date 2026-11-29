package mail

import (
	"strings"
	"testing"
)

func TestBrandHTMLTemplate_SolarForgeDarkPaletteAndMetaTags(t *testing.T) {
	blocks := []EmailBlock{
		{Kind: BlockHeading, Text: "Solar Forge Status"},
		{Kind: BlockParagraph, Text: "Everything is operational."},
		{Kind: BlockNote, Text: "All checks passed with zero regressions."},
		{Kind: BlockButton, Label: "Open Portal", URL: "https://andrew-k.us"},
		{Kind: BlockDetails, Details: []DetailItem{{Label: "Environment", Value: "Production"}}},
		{Kind: BlockLinks, Links: []LinkItem{{Label: "Portfolio", URL: "https://andrew-k.us"}}},
	}

	htmlBody, textBody, err := RenderBlocksEmail("Solar Forge Status", blocks)
	if err != nil {
		t.Fatalf("RenderBlocksEmail failed: %v", err)
	}

	requiredTokens := []string{
		`<meta name="color-scheme" content="dark">`,
		`<meta name="supported-color-schemes" content="dark">`,
		`color-scheme:dark;`,
		`#121110`,
		`#181716`,
		`#21201e`,
		`#282623`,
		`#383530`,
		`#ffd300`,
		`#e8e2d5`,
		`#cfc6b8`,
		`#9e9689`,
	}
	for _, token := range requiredTokens {
		if !strings.Contains(htmlBody, token) {
			t.Errorf("HTML missing required Solar Forge dark token %q", token)
		}
	}

	legacyHexes := []string{
		`#0f172a`, `#f8fafc`, `#1e293b`, `#334155`, `#f59e0b`,
		`#fffbeb`, `#475569`, `#b45309`, `#f1f5f9`, `#e2e8f0`,
		`#757067`,
	}
	for _, legacy := range legacyHexes {
		if strings.Contains(strings.ToLower(htmlBody), legacy) {
			t.Errorf("HTML must not contain legacy or low-contrast hex %q", legacy)
		}
	}

	if strings.Contains(htmlBody, "Best regards,") || strings.Contains(textBody, "Best regards,") {
		t.Errorf("generic RenderBlocksEmail must not include unsolicited visitor signature")
	}
}

func TestRenderBlocksEmail_ExplicitValidationErrors(t *testing.T) {
	if _, _, err := RenderBlocksEmail("   ", []EmailBlock{{Kind: BlockParagraph, Text: "Hello"}}); err == nil {
		t.Fatal("expected error for empty subject")
	}
	if _, _, err := RenderBlocksEmail("Subject", nil); err == nil {
		t.Fatal("expected error for empty blocks")
	}
}

func TestRenderThankYouEmail_LockedSignatureFormattingAndEscaping(t *testing.T) {
	draft := ValidatedDraft{
		Subject: "Thank you for reaching out",
		Paragraphs: []string{
			"Thank you for sending a note through my portfolio site.",
			"I will review your message and follow up directly.",
		},
	}

	t.Run("default config renders exact blank line and aligned GitHub/LinkedIn links", func(t *testing.T) {
		htmlBody, textBody, err := RenderThankYouEmail("Ada Lovelace", draft)
		if err != nil {
			t.Fatalf("RenderThankYouEmail failed: %v", err)
		}

		wantTextSig := "Best regards,\n\nAndrew Klapper\n" +
			"GitHub:   https://github.com/AndrewK4758\n" +
			"LinkedIn: https://linkedin.com/in/andrew-klapper-a9204b23b/"
		if !strings.Contains(textBody, wantTextSig) {
			t.Fatalf("plain-text signature mismatch.\nwant substring:\n%s\ngot:\n%s", wantTextSig, textBody)
		}

		requiredHTML := []string{
			`margin:0 0 16px 0;font-size:15px;line-height:1.6;color:#cfc6b8;">Best regards,</p>`,
			`font-weight:600;color:#e8e2d5;">Andrew Klapper</p>`,
			`>GitHub:</td>`,
			`>LinkedIn:</td>`,
			`<a href="https://github.com/AndrewK4758" style="color:#ffd300;text-decoration:underline;">https://github.com/AndrewK4758</a>`,
			`<a href="https://linkedin.com/in/andrew-klapper-a9204b23b/" style="color:#ffd300;text-decoration:underline;">https://linkedin.com/in/andrew-klapper-a9204b23b/</a>`,
		}
		for _, fragment := range requiredHTML {
			if !strings.Contains(htmlBody, fragment) {
				t.Errorf("HTML signature missing expected fragment:\n%s", fragment)
			}
		}
	})

	t.Run("blank CMS signature fields fall back to compiled defaults with locked social links", func(t *testing.T) {
		cfg := DefaultThankYouTemplateConfig()
		cfg.SignatureClosing = "   "
		cfg.SignatureName = "\t"

		htmlBody, textBody, err := RenderThankYouEmailWithTemplate("Ada", draft, cfg)
		if err != nil {
			t.Fatalf("RenderThankYouEmailWithTemplate failed: %v", err)
		}
		wantTextSig := "Best regards,\n\nAndrew Klapper\n" +
			"GitHub:   https://github.com/AndrewK4758\n" +
			"LinkedIn: https://linkedin.com/in/andrew-klapper-a9204b23b/"
		if !strings.Contains(textBody, wantTextSig) {
			t.Fatalf("expected default signature fallback in plain text, got:\n%s", textBody)
		}
		if !strings.Contains(htmlBody, `href="https://github.com/AndrewK4758"`) ||
			!strings.Contains(htmlBody, `href="https://linkedin.com/in/andrew-klapper-a9204b23b/"`) {
			t.Fatalf("expected locked social links in HTML on default fallback")
		}
	})

	t.Run("auto-escapes HTML metacharacters in signature closing and name", func(t *testing.T) {
		cfg := DefaultThankYouTemplateConfig()
		cfg.SignatureClosing = "<script>alert(1)</script> & thanks,"
		cfg.SignatureName = "Andrew <Klapper>"

		htmlBody, _, err := RenderThankYouEmailWithTemplate("Ada", draft, cfg)
		if err != nil {
			t.Fatalf("RenderThankYouEmailWithTemplate failed: %v", err)
		}
		if strings.Contains(htmlBody, "<script>") || strings.Contains(htmlBody, "<Klapper>") {
			t.Fatalf("HTML failed to escape signature fields: %s", htmlBody)
		}
		if !strings.Contains(htmlBody, "&lt;script&gt;alert(1)&lt;/script&gt; &amp; thanks,") ||
			!strings.Contains(htmlBody, "Andrew &lt;Klapper&gt;") {
			t.Fatalf("expected escaped HTML entities for signature fields")
		}
	})

	t.Run("preserves trailing space in padSigLabel for 9+ character labels", func(t *testing.T) {
		_, textBody, err := RenderBlocksEmail("Custom Sig", []EmailBlock{{
			Kind:    BlockSignature,
			Closing: "Best regards,",
			Name:    "Andrew Klapper",
			Links: []LinkItem{
				{Label: "GitHub", URL: LockedGitHubURL},
				{Label: "LinkedIn", URL: LockedLinkedInURL},
				{Label: "Portfolio", URL: "https://andrew-k.us"},
			},
		}})
		if err != nil {
			t.Fatalf("RenderBlocksEmail failed: %v", err)
		}
		want := "Best regards,\n\nAndrew Klapper\n" +
			"GitHub:   https://github.com/AndrewK4758\n" +
			"LinkedIn: https://linkedin.com/in/andrew-klapper-a9204b23b/\n" +
			"Portfolio: https://andrew-k.us"
		if !strings.Contains(textBody, want) {
			t.Fatalf("expected preserved separator space for 9+ char label, got:\n%s", textBody)
		}
	})
}
