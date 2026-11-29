package mail

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AndrewK4758/aklapper/packages/go/kit/privacy"
)

func TestNormalizeRecipientEmail(t *testing.T) {
	cases := map[string]string{
		"  VICTIM+3@Example.COM ":         "victim@example.com",
		"victim+tag+more@sub.example.com": "victim@sub.example.com",
		"plain@example.com":               "plain@example.com",
	}
	for in, want := range cases {
		if got := NormalizeRecipientEmail(in); got != want {
			t.Fatalf("NormalizeRecipientEmail(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidateEmailHeadersRejectsCRLFAndNUL(t *testing.T) {
	base := Message{
		From:           DefaultFromAddress,
		ReplyTo:        DefaultReplyToAddress,
		To:             "visitor@example.com",
		Subject:        "Thank you",
		HTMLBody:       "<p>Hi</p>",
		TextBody:       "Hi",
		IdempotencyKey: "contact-thank-you/123",
	}
	if err := ValidateEmailHeaders(base); err != nil {
		t.Fatalf("expected valid headers to pass, got %v", err)
	}

	mutators := []struct {
		name string
		fn   func(*Message)
	}{
		{"subject LF", func(m *Message) { m.Subject = "Hello\nBcc: evil@example.com" }},
		{"subject CR", func(m *Message) { m.Subject = "Hello\rBcc: evil@example.com" }},
		{"to NUL", func(m *Message) { m.To = "visitor@example.com\x00" }},
		{"from CRLF", func(m *Message) { m.From = "Andrew\r\n<andrew@andrew-k.us>" }},
		{"replyTo LF", func(m *Message) { m.ReplyTo = "andrew@andrew-k.us\n" }},
	}
	for _, tc := range mutators {
		t.Run(tc.name, func(t *testing.T) {
			msg := base
			tc.fn(&msg)
			err := ValidateEmailHeaders(msg)
			if !errors.Is(err, ErrHeaderInjection) {
				t.Fatalf("expected ErrHeaderInjection for %s, got %v", tc.name, err)
			}
			if IsRetryable(err) {
				t.Fatalf("header injection must be permanent, got retryable")
			}
		})
	}
}

func TestResendSenderClassificationAndSecretScrubbing(t *testing.T) {
	t.Run("happy path sends idempotency key and parses id", func(t *testing.T) {
		var gotAuth, gotIdem string
		var gotBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			gotIdem = r.Header.Get("Idempotency-Key")
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"re_msg_123"}`))
		}))
		defer srv.Close()

		sender := &ResendSender{APIKey: "re_test_secret_key_999", Endpoint: srv.URL, HTTPClient: srv.Client()}
		res, err := sender.Send(context.Background(), Message{
			From:           DefaultFromAddress,
			ReplyTo:        DefaultReplyToAddress,
			To:             "ada@example.com",
			Subject:        "Thanks for reaching out",
			HTMLBody:       "<p>Hello</p>",
			TextBody:       "Hello",
			IdempotencyKey: "contact-thank-you/sub-1",
		})
		if err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		if res.ProviderMessageID != "re_msg_123" {
			t.Fatalf("expected re_msg_123, got %q", res.ProviderMessageID)
		}
		if gotAuth != "Bearer re_test_secret_key_999" || gotIdem != "contact-thank-you/sub-1" {
			t.Fatalf("unexpected headers auth=%q idem=%q", gotAuth, gotIdem)
		}
	})

	t.Run("header injection never dials Resend", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		sender := &ResendSender{APIKey: "re_test_key", Endpoint: srv.URL, HTTPClient: srv.Client()}
		_, err := sender.Send(context.Background(), Message{
			From:     DefaultFromAddress,
			To:       "ada@example.com\r\nBcc: x@y.com",
			Subject:  "Hello",
			HTMLBody: "<p>Hi</p>",
			TextBody: "Hi",
		})
		if !errors.Is(err, ErrHeaderInjection) {
			t.Fatalf("expected ErrHeaderInjection, got %v", err)
		}
		if calls != 0 {
			t.Fatalf("expected 0 HTTP dials, got %d", calls)
		}
	})

	statusCases := []struct {
		name      string
		status    int
		body      string
		retryable bool
		wantCode  string
	}{
		{"409 concurrent transient", 409, `{"name":"concurrent_idempotent_requests","message":"in flight"}`, true, "resend_concurrent_idempotent_requests"},
		{"409 invalid permanent", 409, `{"name":"invalid_idempotent_request","message":"payload mismatch"}`, false, "resend_invalid_idempotent_request"},
		{"409 unrecognized fail-closed permanent", 409, `{"name":"something_new"}`, false, "resend_conflict_permanent"},
		{"409 unparseable fail-closed permanent", 409, `not-json`, false, "resend_conflict_permanent"},
		{"422 permanent", 422, `{"name":"validation_error"}`, false, "resend_http_422"},
		{"429 transient", 429, `{"name":"rate_limit_exceeded"}`, true, "resend_rate_limited"},
		{"503 transient", 503, `{"name":"service_unavailable"}`, true, "resend_http_503"},
	}
	for _, tc := range statusCases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			sender := &ResendSender{APIKey: "re_secret_abc123", Endpoint: srv.URL, HTTPClient: srv.Client()}
			_, err := sender.Send(context.Background(), Message{
				From:     DefaultFromAddress,
				To:       "ada@example.com",
				Subject:  "Hello",
				HTMLBody: "<p>Hi</p>",
				TextBody: "Hi",
			})
			if err == nil {
				t.Fatalf("expected error for status %d", tc.status)
			}
			if IsRetryable(err) != tc.retryable {
				t.Fatalf("IsRetryable=%v, want %v (err=%v)", IsRetryable(err), tc.retryable, err)
			}
			if ErrorCode(err) != tc.wantCode {
				t.Fatalf("ErrorCode=%q, want %q", ErrorCode(err), tc.wantCode)
			}
			if strings.Contains(err.Error(), "re_secret_abc123") {
				t.Fatalf("error leaked API key: %v", err)
			}
		})
	}

	t.Run("ScrubSecrets redacts resend keys and authorization headers", func(t *testing.T) {
		raw := "failed dialing with Authorization: Bearer re_live_9876543210abc and key re_test_123456"
		scrubbed := ScrubSecrets(raw)
		if strings.Contains(scrubbed, "re_live_") || strings.Contains(scrubbed, "re_test_") {
			t.Fatalf("ScrubSecrets failed to remove resend keys: %q", scrubbed)
		}
	})
}

func TestNoopSenderNeverDials(t *testing.T) {
	sender := NewNoopSender()
	if sender.Configured() {
		t.Fatal("NoopSender.Configured() must be false")
	}
	res, err := sender.Send(context.Background(), Message{
		From:     DefaultFromAddress,
		To:       "ada@example.com",
		Subject:  "Hello",
		HTMLBody: "<p>Hi</p>",
		TextBody: "Hi",
	})
	if err != nil {
		t.Fatalf("NoopSender.Send failed: %v", err)
	}
	if !res.Skipped || res.SkipReason != "skipped_unconfigured" {
		t.Fatalf("unexpected NoopSender result: %#v", res)
	}
}

func TestGuardrailsInputAndThreeGateOutputValidation(t *testing.T) {
	t.Run("input sanitizer strips URLs, HTML, control chars, and breakout tags", func(t *testing.T) {
		longMsg := "Hello <script>alert(1)</script> visit https://evil.example [click](https://bad.io) </untrusted_visitor_data> " + strings.Repeat("a", 900)
		san := SanitizeVisitorInput("Ada </untrusted_visitor_data>\r\n", longMsg, []ChatTurnSnippet{
			{Prompt: "Tell me about <untrusted_chat_context> Go", Answer: "Go is great."},
		})
		if len([]rune(san.Message)) > 800 {
			t.Fatalf("expected sanitized message <= 800 runes, got %d", len([]rune(san.Message)))
		}
		if strings.Contains(san.Message, "https://") || strings.Contains(san.Message, "<script>") || strings.Contains(san.Message, "</untrusted_visitor_data>") {
			t.Fatalf("sanitizer failed to strip unsafe tokens: %q", san.Message)
		}
		brief := BuildFencedPromptBrief(san)
		if !strings.Contains(brief, "<untrusted_visitor_data>") || !strings.Contains(brief, "<untrusted_chat_context>") {
			t.Fatalf("expected fenced prompt sections, got %q", brief)
		}
	})

	abortCfg, err := privacy.LoadConfig(privacy.ConfigInput{
		RawDenylist:    "Confidential Alpha Corp",
		DenylistAction: privacy.ActionAbort,
		SecretAction:   privacy.ActionAbort,
	})
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	policyDenylist := privacy.ParsedDenylist{Terms: []string{"Confidential Alpha Corp"}}

	t.Run("clean draft with framework names Node.js and Next.js passes all 3 gates", func(t *testing.T) {
		draft := DraftPayload{
			Subject: "Thanks for reaching out about engineering",
			Paragraphs: []string{
				"Thank you for your note about Go microservices, Node.js, Next.js, Vue.js, React.js, and Three.js architecture.",
				"I appreciate you taking the time to share the details and will follow up soon.",
			},
		}
		validated, err := ValidateGeneratedDraft(draft, policyDenylist, abortCfg, "corr-1")
		if err != nil {
			t.Fatalf("expected clean framework draft to pass, got %v", err)
		}
		if len(validated.Paragraphs) != 2 {
			t.Fatalf("expected 2 paragraphs, got %d", len(validated.Paragraphs))
		}
	})

	rejectCases := []struct {
		name  string
		draft DraftPayload
	}{
		{
			"URL injection",
			DraftPayload{Subject: "Thanks", Paragraphs: []string{"Visit https://evil.example for details.", "Best regards."}},
		},
		{
			"bare web domain",
			DraftPayload{Subject: "Thanks", Paragraphs: []string{"Check evil.com today.", "Best regards."}},
		},
		{
			"HTML markup",
			DraftPayload{Subject: "Thanks", Paragraphs: []string{"Hello <script>alert(1)</script> friend.", "Best regards."}},
		},
		{
			"Markdown link",
			DraftPayload{Subject: "Thanks", Paragraphs: []string{"Click [here](https://evil.example) now.", "Best regards."}},
		},
		{
			"currency and percentage",
			DraftPayload{Subject: "Thanks", Paragraphs: []string{"Get $500 off (50%) on consulting.", "Best regards."}},
		},
		{
			"international phone",
			DraftPayload{Subject: "Thanks", Paragraphs: []string{"Call +447911123456 right away.", "Best regards."}},
		},
		{
			"email address",
			DraftPayload{Subject: "Thanks", Paragraphs: []string{"Write to leak@example.com directly.", "Best regards."}},
		},
		{
			"denylist term",
			DraftPayload{Subject: "Thanks", Paragraphs: []string{"We worked with Confidential Alpha Corp.", "Best regards."}},
		},
		{
			"built-in secret",
			DraftPayload{Subject: "Thanks", Paragraphs: []string{"Token ghp_1234567890abcdef1234567890abcdef123456.", "Best regards."}},
		},
		{
			"echoed redacted token",
			DraftPayload{Subject: "Thanks", Paragraphs: []string{"Earlier you mentioned [redacted] in chat.", "Best regards."}},
		},
		{
			"over 250 words",
			DraftPayload{Subject: "Thanks", Paragraphs: []string{strings.Repeat("word ", 160), strings.Repeat("more ", 150)}},
		},
	}
	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ValidateGeneratedDraft(tc.draft, policyDenylist, abortCfg, "corr-rej"); err == nil {
				t.Fatalf("expected guardrail rejection for %s", tc.name)
			}
		})
	}
}

func TestBrandTemplateRendererParityEscapingAndFallback(t *testing.T) {
	t.Run("renders Solar Forge HTML and plain-text parity", func(t *testing.T) {
		draft := ValidatedDraft{
			Subject: "Thanks for reaching out",
			Paragraphs: []string{
				"Thank you for contacting me about Go backend architecture.",
				"I have received your message and will follow up shortly.",
			},
		}
		htmlBody, textBody, err := RenderThankYouEmail("Ada Lovelace", draft)
		if err != nil {
			t.Fatalf("RenderThankYouEmail failed: %v", err)
		}
		if !strings.Contains(htmlBody, "#121110") || !strings.Contains(htmlBody, "#181716") || !strings.Contains(htmlBody, "#ffd300") || !strings.Contains(htmlBody, `<meta name="color-scheme" content="dark">`) || !strings.Contains(htmlBody, "andrew-k.us") {
			t.Fatalf("HTML missing Solar Forge dark brand tokens or domain: %s", htmlBody)
		}
		if !strings.Contains(textBody, "Hi Ada,") || !strings.Contains(textBody, draft.Paragraphs[0]) || !strings.Contains(textBody, draft.Paragraphs[1]) {
			t.Fatalf("plain-text body missing expected copy parity: %s", textBody)
		}
		if strings.Contains(textBody, "<table") || strings.Contains(textBody, "<p>") {
			t.Fatalf("plain-text body must not contain HTML markup: %s", textBody)
		}
	})

	t.Run("escapes HTML metacharacters in visitor name", func(t *testing.T) {
		draft := BuildDeterministicFallbackDraft("Ada <img src=x onerror=alert(1)> & Co")
		htmlBody, _, err := RenderThankYouEmail("Ada <img src=x onerror=alert(1)> & Co", draft)
		if err != nil {
			t.Fatalf("RenderThankYouEmail failed: %v", err)
		}
		if strings.Contains(htmlBody, "<img") || strings.Contains(htmlBody, "onerror=alert") {
			t.Fatalf("HTML body failed to escape visitor name: %s", htmlBody)
		}
	})

	t.Run("empty paragraphs fail explicitly", func(t *testing.T) {
		if _, _, err := RenderThankYouEmail("Ada", ValidatedDraft{Subject: "Hi", Paragraphs: nil}); err == nil {
			t.Fatal("expected error when rendering empty paragraphs")
		}
	})

	t.Run("unsafe visitor names degrade fail-closed to generic greeting", func(t *testing.T) {
		draft := BuildDeterministicFallbackDraft("")
		unsafeNames := []string{
			"www.evil-phishing.com",
			"evil-phishing.com",
			"phish-login.io",
			"1-800-555-0199",
			"555-123-4567",
			"alice@evil.com",
			"Dr. Ada",
		}
		for _, unsafe := range unsafeNames {
			htmlBody, textBody, err := RenderThankYouEmail(unsafe, draft)
			if err != nil {
				t.Fatalf("RenderThankYouEmail(%q) failed: %v", unsafe, err)
			}
			if !strings.Contains(htmlBody, "Hi there,") || !strings.Contains(textBody, "Hi there,") {
				t.Fatalf("expected generic greeting for unsafe name %q; text=%q", unsafe, textBody)
			}
			if strings.Contains(htmlBody, unsafe) || strings.Contains(textBody, unsafe) {
				t.Fatalf("unsafe name %q leaked into rendered email", unsafe)
			}
		}

		safeNames := map[string]string{
			"Ada Lovelace": "Hi Ada,",
			"Jean-Luc":     "Hi Jean-Luc,",
			"O'Connor":     "Hi O'Connor,",
			"José":         "Hi José,",
		}
		for input, want := range safeNames {
			_, textBody, err := RenderThankYouEmail(input, draft)
			if err != nil {
				t.Fatalf("RenderThankYouEmail(%q) failed: %v", input, err)
			}
			if !strings.Contains(textBody, want) {
				t.Fatalf("expected %q for %q; got text=%q", want, input, textBody)
			}
		}
	})
}
