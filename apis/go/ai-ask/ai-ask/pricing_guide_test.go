package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AndrewK4758/aklapper/packages/go/kit/pg"
)

func TestPricingGuideEmbeddedPDFMatchesPortalPublicAsset(t *testing.T) {
	if len(pricingGuidePDFBytes) < 10_000 {
		t.Fatalf("expected embedded pricing guide PDF > 10KB, got %d bytes", len(pricingGuidePDFBytes))
	}
	if !bytes.HasPrefix(pricingGuidePDFBytes, []byte("%PDF-")) {
		t.Fatalf("expected embedded pricing guide to start with %%PDF-")
	}

	portalPDFPath := filepath.Join("..", "..", "..", "..", "apps", "portal", "portal", "public", "pricing-guide", pricingGuidePDFFilename)
	portalBytes, err := os.ReadFile(portalPDFPath)
	if err != nil {
		t.Fatalf("read portal public PDF %s: %v", portalPDFPath, err)
	}
	if sha256.Sum256(pricingGuidePDFBytes) != sha256.Sum256(portalBytes) {
		t.Fatalf("embedded ai-ask PDF SHA-256 differs from portal public PDF")
	}
}

func TestDetectPricingIntent(t *testing.T) {
	positives := []string{
		"Can you share your hourly rates and pricing guide?",
		"What are your consulting rates with and without AI?",
		"Could I get a quote for a React and Go project?",
		"Do you offer monthly retainer packages?",
		"How much do you charge for an embedded Linux build?",
		"Please send over your rate card and engagement models.",
	}
	for _, msg := range positives {
		if !detectPricingIntent(msg) {
			t.Errorf("expected pricing intent match for %q", msg)
		}
	}

	negatives := []string{
		"Loved your Ghostty Union project!",
		"We want to collaborate and generate separate moderate reports.",
		"Great talk at the Woodstock Developers Group last week.",
		"Are you available for a quick coffee chat about Go concurrency?",
	}
	for _, msg := range negatives {
		if detectPricingIntent(msg) {
			t.Errorf("expected no pricing intent match for %q", msg)
		}
	}
}

func TestContactWorker_PricingIntentEnrichesSingleThankYouEmail(t *testing.T) {
	now := time.Date(2026, 11, 30, 16, 0, 0, 0, time.UTC)
	store := pg.NewMemoryStore()
	seedPendingDelivery(
		t,
		store,
		"sub-pricing-1",
		"Jordan Taylor",
		"jordan@example.com",
		"Can you share your hourly rates and pricing guide for a web app?",
		nil,
		now,
	)
	sender := &stubMailSender{}
	deps := contactEmailDeps{
		store:      store,
		mailSender: sender,
		nowFn:      func() time.Time { return now },
	}

	status, visitorStatus, _, _ := deps.processVisitorThankYou(context.Background(), "sub-pricing-1", "corr-pricing-1")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	if visitorStatus != pg.ContactEmailStatusFallbackSent && visitorStatus != pg.ContactEmailStatusSent {
		t.Fatalf("unexpected visitor status: %q", visitorStatus)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("expected exactly 1 enriched visitor email, got %d", len(sender.sent))
	}

	msg := sender.sent[0]
	if !strings.Contains(msg.HTMLBody, pricingGuidePublicURL) {
		t.Fatalf("expected HTML body to contain hosted link %s", pricingGuidePublicURL)
	}
	if !strings.Contains(msg.TextBody, pricingGuidePublicURL) {
		t.Fatalf("expected text body to contain hosted link %s", pricingGuidePublicURL)
	}
	if len(msg.Attachments) != 1 {
		t.Fatalf("expected 1 PDF attachment, got %d", len(msg.Attachments))
	}
	if msg.Attachments[0].Filename != pricingGuidePDFFilename || msg.Attachments[0].ContentType != pricingGuidePDFContentType {
		t.Fatalf("unexpected attachment metadata: %+v", msg.Attachments[0])
	}
	if !bytes.Equal(msg.Attachments[0].Content, pricingGuidePDFBytes) {
		t.Fatalf("attachment bytes do not match embedded pricing guide PDF")
	}

	// Retry after terminal delivery must not send a duplicate email.
	status2, _, _, _ := deps.processVisitorThankYou(context.Background(), "sub-pricing-1", "corr-pricing-1-retry")
	if status2 != http.StatusOK {
		t.Fatalf("expected 200 on idempotent retry, got %d", status2)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("expected zero duplicate sends on retry, got %d total", len(sender.sent))
	}
}

func TestContactWorker_NonPricingIntentLeavesThankYouUnchanged(t *testing.T) {
	now := time.Date(2026, 11, 30, 16, 0, 0, 0, time.UTC)
	store := pg.NewMemoryStore()
	seedPendingDelivery(
		t,
		store,
		"sub-general-1",
		"Alex Morgan",
		"alex@example.com",
		"Loved your Ghostty Union project!",
		nil,
		now,
	)
	sender := &stubMailSender{}
	deps := contactEmailDeps{
		store:      store,
		mailSender: sender,
		nowFn:      func() time.Time { return now },
	}

	status, _, _, _ := deps.processVisitorThankYou(context.Background(), "sub-general-1", "corr-general-1")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("expected 1 standard visitor email, got %d", len(sender.sent))
	}
	msg := sender.sent[0]
	if len(msg.Attachments) != 0 {
		t.Fatalf("expected zero attachments for non-pricing inquiry, got %d", len(msg.Attachments))
	}
	if strings.Contains(msg.HTMLBody, pricingGuidePublicURL) {
		t.Fatalf("expected non-pricing email to omit pricing guide link")
	}
}
