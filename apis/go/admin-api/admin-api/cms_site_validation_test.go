package main

import (
	"bytes"
	"encoding/json"
	"log"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/AndrewK4758/aklapper/packages/go/kit/mail"
)

func TestValidateAndSanitizeSiteContent_PortalContactEmail(t *testing.T) {
	t.Setenv("NODE_ENV", "test")
	t.Setenv("DOSSIER_PRIVACY_DENYLIST", `["ConfidentialClientX"]`)

	defaults := mail.DefaultThankYouTemplateConfig()
	validBytes, err := json.Marshal(defaults)
	if err != nil {
		t.Fatalf("marshal defaults: %v", err)
	}

	// 1. Valid payload succeeds
	canonical, cErr := validateAndSanitizeSiteContent(
		"portal-contact-email",
		"Solar Forge contact thank-you email template.",
		string(validBytes),
		"corr-valid-1",
	)
	if cErr != nil {
		t.Fatalf("expected valid portal-contact-email to succeed, got: %v", cErr)
	}
	if !strings.Contains(canonical, "ANDREW KLAPPER") {
		t.Fatalf("expected canonical JSON to contain headerEyebrow, got: %s", canonical)
	}

	// 2. Structurally invalid payload (only 1 fallback paragraph) returns 400 ERR_VALIDATION
	badStruct := defaults
	badStruct.FallbackParagraphs = []string{"Only one paragraph."}
	badStructBytes, _ := json.Marshal(badStruct)
	_, structErr := validateAndSanitizeSiteContent(
		"portal-contact-email",
		"Template",
		string(badStructBytes),
		"corr-struct-1",
	)
	if structErr == nil {
		t.Fatalf("expected structural validation error for 1 fallback paragraph")
	}
	if structErr.Code() != connect.CodeInvalidArgument {
		t.Fatalf("expected CodeInvalidArgument (400), got %v", structErr.Code())
	}

	// 3. Denylisted term returns 422 ERR_CONSTRAINT and emits BOUNDARY_FAULT
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origOut)

	denyCfg := defaults
	denyCfg.FooterTagline = "Ask about ConfidentialClientX engagement details."
	denyBytes, _ := json.Marshal(denyCfg)
	_, privErr := validateAndSanitizeSiteContent(
		"portal-contact-email",
		"Template",
		string(denyBytes),
		"corr-priv-1",
	)
	if privErr == nil {
		t.Fatalf("expected privacy rejection for denylisted term")
	}
	if privErr.Code() != connect.CodeFailedPrecondition {
		t.Fatalf("expected CodeFailedPrecondition (422), got %v", privErr.Code())
	}
	if !strings.Contains(logBuf.String(), `"event":"admin_api.privacy.sanitization_rejected"`) ||
		!strings.Contains(logBuf.String(), `"seam_type":"BOUNDARY_FAULT"`) {
		t.Fatalf("expected BOUNDARY_FAULT privacy seam log, got: %s", logBuf.String())
	}
}
