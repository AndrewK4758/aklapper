package main

import (
	"context"
	"errors"

	"github.com/AndrewK4758/aklapper/packages/go/kit/mail"
	"github.com/AndrewK4758/aklapper/packages/go/kit/pg"
)

const portalContactEmailContentKey = "portal-contact-email"

func (d contactEmailDeps) fetchContactEmailTemplateJSON(ctx context.Context) (string, error) {
	if d.loadSiteContentJSON != nil {
		return d.loadSiteContentJSON(ctx, portalContactEmailContentKey)
	}
	if d.store == nil {
		return "", pg.ErrSiteContentMissing
	}
	return d.store.LoadSiteContentJSON(ctx, portalContactEmailContentKey)
}

func (d contactEmailDeps) loadContactEmailTemplateConfig(
	ctx context.Context,
	corrID string,
) (mail.ThankYouTemplateConfig, string) {
	rawJSON, err := d.fetchContactEmailTemplateJSON(ctx)
	if err != nil {
		source := "default_db_error"
		if errors.Is(err, pg.ErrSiteContentMissing) {
			source = "default_missing"
		}
		logAskEvent("ai_ask.contact_email.template_resolved", map[string]any{
			"seam_type":      "RULE_DIVERGENCE",
			"templateSource": source,
			"correlationId":  corrID,
		})
		return mail.DefaultThankYouTemplateConfig(), source
	}

	cfg, defaulted, parseErr := mail.ParseThankYouTemplateConfig(rawJSON)
	if parseErr != nil {
		logAskEvent("ai_ask.contact_email.template_fallback_invalid", map[string]any{
			"seam_type":      "BOUNDARY_FAULT",
			"templateSource": "default_invalid_json",
			"defaultedCount": len(defaulted),
			"correlationId":  corrID,
		})
		logAskEvent("ai_ask.contact_email.template_resolved", map[string]any{
			"seam_type":      "RULE_DIVERGENCE",
			"templateSource": "default_invalid_json",
			"correlationId":  corrID,
		})
		return cfg, "default_invalid_json"
	}

	if len(defaulted) > 0 {
		logAskEvent("ai_ask.contact_email.template_fallback_invalid", map[string]any{
			"seam_type":       "BOUNDARY_FAULT",
			"templateSource":  "cms_partial_fallback",
			"defaultedFields": defaulted,
			"correlationId":   corrID,
		})
		logAskEvent("ai_ask.contact_email.template_resolved", map[string]any{
			"seam_type":      "RULE_DIVERGENCE",
			"templateSource": "cms_partial_fallback",
			"correlationId":  corrID,
		})
		return cfg, "cms_partial_fallback"
	}

	logAskEvent("ai_ask.contact_email.template_resolved", map[string]any{
		"seam_type":      "RULE_DIVERGENCE",
		"templateSource": "cms",
		"correlationId":  corrID,
	})
	return cfg, "cms"
}
