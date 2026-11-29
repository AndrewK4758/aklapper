package mail

import (
	"strings"
	"testing"
	"time"
)

func TestRenderOwnerNotificationEmailIncludesFieldsMetadataAndInboxLink(t *testing.T) {
	submittedAt := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	subject, htmlBody, textBody, err := RenderOwnerNotificationEmail(OwnerNotificationInput{
		SubmissionID:             "11111111-2222-4333-8444-555555555555",
		VisitorName:              "Jane Doe",
		VisitorEmail:             "jane@example.com",
		VisitorPhone:             "+1-555-0100",
		Message:                  "Let's talk architecture",
		AttachmentName:           "spec.pdf",
		AttachmentSizeBytes:      12345,
		VisitorThankYouStatus:    "sent",
		VisitorThankYouErrorCode: "",
		AdminBaseURL:             "https://admin.andrew-k.us",
		SubmittedAt:              submittedAt,
	}, DefaultThankYouTemplateConfig())
	if err != nil {
		t.Fatalf("RenderOwnerNotificationEmail returned error: %v", err)
	}
	if !strings.Contains(subject, "Jane Doe") {
		t.Fatalf("expected subject to mention visitor name, got %q", subject)
	}
	if len([]rune(subject)) > 120 {
		t.Fatalf("expected subject <= 120 runes, got %d", len([]rune(subject)))
	}
	expectedLink := "https://admin.andrew-k.us/inbox?selected=11111111-2222-4333-8444-555555555555"
	for name, body := range map[string]string{"html": htmlBody, "text": textBody} {
		for _, want := range []string{
			"Jane Doe",
			"jane@example.com",
			"1-555-0100",
			"spec.pdf",
			"12345",
			"sent",
			expectedLink,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s body missing %q", name, want)
			}
		}
		if strings.Contains(body, "Reply directly to andrew@andrew-k.us.") {
			t.Errorf("%s body must omit visitor footer line", name)
		}
		if strings.Contains(body, "JVBERi0xLjQK") {
			t.Errorf("%s body must never contain raw base64 payload", name)
		}
	}
	if !strings.Contains(textBody, "+1-555-0100") {
		t.Errorf("text body missing phone +1-555-0100")
	}
	if !strings.Contains(htmlBody, "&#43;1-555-0100") {
		t.Errorf("html body missing escaped phone")
	}
	if !strings.Contains(textBody, "Let's talk architecture") {
		t.Errorf("text body missing message")
	}
	if !strings.Contains(htmlBody, "Let&#39;s talk architecture") {
		t.Errorf("html body missing escaped message")
	}
}

func TestRenderOwnerNotificationEmailOmitsOptionalRowsAndEscapesHTML(t *testing.T) {
	_, htmlBody, textBody, err := RenderOwnerNotificationEmail(OwnerNotificationInput{
		SubmissionID:             "22222222-3333-4444-8555-666666666666",
		VisitorName:              `<script>alert("xss")</script>`,
		VisitorEmail:             "bob@example.com",
		VisitorPhone:             "",
		Message:                  `<b>bold</b> & <img src=x onerror=alert(1)>`,
		AttachmentName:           "",
		AttachmentSizeBytes:      0,
		VisitorThankYouStatus:    "skipped_cap",
		VisitorThankYouErrorCode: "cap_ip",
		SubmittedAt:              time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC),
	}, DefaultThankYouTemplateConfig())
	if err != nil {
		t.Fatalf("RenderOwnerNotificationEmail returned error: %v", err)
	}
	if strings.Contains(htmlBody, "<script>") || strings.Contains(htmlBody, "<b>bold</b>") {
		t.Fatalf("html body failed to escape untrusted HTML payloads")
	}
	if !strings.Contains(htmlBody, "&lt;script&gt;") || !strings.Contains(htmlBody, "&lt;b&gt;bold&lt;/b&gt;") {
		t.Fatalf("expected entity-escaped angle brackets in html body")
	}
	if strings.Contains(htmlBody, ">Phone<") || strings.Contains(textBody, "Phone:") {
		t.Fatalf("expected optional phone row to be omitted when phone is empty")
	}
	if strings.Contains(htmlBody, ">Attachment<") || strings.Contains(textBody, "Attachment:") {
		t.Fatalf("expected optional attachment row to be omitted when attachment is empty")
	}
	if !strings.Contains(textBody, "skipped_cap") || !strings.Contains(textBody, "cap_ip") {
		t.Fatalf("expected visitor thank-you status and error code in text body")
	}
}

func TestBuildOwnerNotificationSubjectSanitizesControlCharsAndCapsLength(t *testing.T) {
	raw := "Alice\r\nBcc:evil@example.com\x00 " + strings.Repeat("LongName", 30)
	subj := BuildOwnerNotificationSubject(raw)
	if strings.ContainsAny(subj, "\r\n\x00") {
		t.Fatalf("subject contains control chars: %q", subj)
	}
	if len([]rune(subj)) > 120 {
		t.Fatalf("subject exceeds 120 runes: %d", len([]rune(subj)))
	}
	if BuildOwnerNotificationSubject("   ") == "" {
		t.Fatalf("expected non-empty fallback subject for blank visitor name")
	}
}

func TestRenderThankYouEmailRetainsVisitorFooterRegression(t *testing.T) {
	draft := BuildDeterministicFallbackDraft("Jane")
	htmlBody, textBody, err := RenderThankYouEmail("Jane", draft)
	if err != nil {
		t.Fatalf("RenderThankYouEmail error: %v", err)
	}
	for name, body := range map[string]string{"html": htmlBody, "text": textBody} {
		if !strings.Contains(body, "Reply directly to andrew@andrew-k.us.") {
			t.Errorf("%s visitor thank-you body lost expected footer line", name)
		}
	}
}
