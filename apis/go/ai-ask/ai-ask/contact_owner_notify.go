package main

import (
	"context"
	"net/http"
	"strings"

	"github.com/AndrewK4758/aklapper/packages/go/kit/mail"
	"github.com/AndrewK4758/aklapper/packages/go/kit/pg"
)

func combineContactEmailStatuses(visitorHTTP, ownerHTTP int) int {
	if visitorHTTP == http.StatusServiceUnavailable || ownerHTTP == http.StatusServiceUnavailable {
		return http.StatusServiceUnavailable
	}
	if visitorHTTP == http.StatusConflict || ownerHTTP == http.StatusConflict {
		return http.StatusConflict
	}
	return http.StatusOK
}

func derefOptString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func derefOptInt64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func (d contactEmailDeps) processContactOwnerNotification(
	ctx context.Context,
	submissionID, corrID, visitorStatus, visitorErrCode string,
) int {
	if d.store == nil {
		return http.StatusServiceUnavailable
	}
	now := d.now()

	claim, err := d.store.ClaimContactOwnerNotifyTx(
		ctx,
		submissionID,
		now,
		d.effectiveLeaseTTL(),
		d.effectiveRetryHorizon(),
		d.effectiveMaxAttempts(),
	)
	if err != nil {
		return http.StatusServiceUnavailable
	}

	switch claim.Outcome {
	case pg.ClaimNotFound, pg.ClaimAlreadyTerminal:
		return http.StatusOK
	case pg.ClaimRetryHorizonExpired, pg.ClaimMaxAttemptsExceeded:
		logAskEvent("ai_ask.contact_owner_notify.delivered", map[string]any{
			"seam_type":     "DELTA_AUDIT_GAP",
			"submissionId":  submissionID,
			"correlationId": corrID,
			"status":        pg.ContactEmailStatusFailed,
			"errorCode":     string(claim.Outcome),
			"attemptCount":  claim.AttemptCount,
		})
		return http.StatusOK
	case pg.ClaimLeaseActive:
		return http.StatusConflict
	case pg.ClaimClaimed:
		// Proceed below.
	default:
		return http.StatusServiceUnavailable
	}

	if d.mailSender == nil || !d.mailSender.Configured() {
		commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), detachedEmailCommitTimeout)
		_, _ = d.store.MarkContactOwnerNotifySkippedUnconfiguredTx(commitCtx, submissionID, claim.AttemptCount, now)
		cancel()
		if d.isProduction {
			logAskEvent("ai_ask.contact_owner_notify.provider_unconfigured", map[string]any{
				"seam_type":     "UNSOUND_CONDITION",
				"submissionId":  submissionID,
				"correlationId": corrID,
			})
		}
		logAskEvent("ai_ask.contact_owner_notify.delivered", map[string]any{
			"seam_type":     "DELTA_AUDIT_GAP",
			"submissionId":  submissionID,
			"correlationId": corrID,
			"status":        pg.ContactEmailStatusSkippedUnconfigured,
			"attemptCount":  claim.AttemptCount,
		})
		return http.StatusOK
	}

	// Enforce 50/day owner cap strictly on attempt 1 so transient retries never double-burn quota.
	if claim.AttemptCount == 1 {
		allowed, capErr := d.store.ConsumeContactEmailOwnerCapTx(
			ctx,
			now.UTC().Format("2006-01-02"),
			d.effectiveMaxDailyOwner(),
			now,
		)
		if capErr != nil {
			relCtx, relCancel := context.WithTimeout(context.WithoutCancel(ctx), detachedEmailCommitTimeout)
			_, _ = d.store.ReleaseContactOwnerNotifyLeaseTx(relCtx, submissionID, claim.AttemptCount, "owner_cap_error", now)
			relCancel()
			return http.StatusServiceUnavailable
		}
		if !allowed {
			logAskEvent("ai_ask.contact_owner_notify.cap_decision", map[string]any{
				"seam_type":     "RULE_DIVERGENCE",
				"submissionId":  submissionID,
				"correlationId": corrID,
				"branch":        "skipped_cap_owner_day",
			})
			commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), detachedEmailCommitTimeout)
			_, _ = d.store.MarkContactOwnerNotifySkippedCapTx(commitCtx, submissionID, claim.AttemptCount, "cap_owner_day", now)
			cancel()
			logAskEvent("ai_ask.contact_owner_notify.delivered", map[string]any{
				"seam_type":     "DELTA_AUDIT_GAP",
				"submissionId":  submissionID,
				"correlationId": corrID,
				"status":        pg.ContactEmailStatusSkippedCap,
				"errorCode":     "cap_owner_day",
				"attemptCount":  claim.AttemptCount,
			})
			return http.StatusOK
		}
		logAskEvent("ai_ask.contact_owner_notify.cap_decision", map[string]any{
			"seam_type":     "RULE_DIVERGENCE",
			"submissionId":  submissionID,
			"correlationId": corrID,
			"branch":        "allowed",
		})
	}

	sub, found, err := d.store.LoadContactSubmissionForEmail(ctx, submissionID)
	if err != nil {
		relCtx, relCancel := context.WithTimeout(context.WithoutCancel(ctx), detachedEmailCommitTimeout)
		_, _ = d.store.ReleaseContactOwnerNotifyLeaseTx(relCtx, submissionID, claim.AttemptCount, "load_failed", now)
		relCancel()
		return http.StatusServiceUnavailable
	}
	if !found {
		logAskEvent("ai_ask.contact_owner_notify.delivered", map[string]any{
			"seam_type":     "DELTA_AUDIT_GAP",
			"submissionId":  submissionID,
			"correlationId": corrID,
			"status":        "submission_deleted_cascade",
			"attemptCount":  claim.AttemptCount,
		})
		return http.StatusOK
	}

	templateCfg, _ := d.loadContactEmailTemplateConfig(ctx, corrID)
	subject, htmlBody, textBody, renderErr := mail.RenderOwnerNotificationEmail(mail.OwnerNotificationInput{
		SubmissionID:             sub.ID,
		VisitorName:              sub.Name,
		VisitorEmail:             sub.Email,
		VisitorPhone:             derefOptString(sub.Phone),
		Message:                  sub.Message,
		AttachmentName:           derefOptString(sub.AttachmentName),
		AttachmentSizeBytes:      derefOptInt64(sub.AttachmentSizeBytes),
		VisitorThankYouStatus:    visitorStatus,
		VisitorThankYouErrorCode: visitorErrCode,
		AdminBaseURL:             d.effectiveAdminBaseURL(),
		SubmittedAt:              sub.CreatedAt,
	}, templateCfg)
	if renderErr != nil {
		commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), detachedEmailCommitTimeout)
		_, _ = d.store.MarkContactOwnerNotifyFailedTx(commitCtx, submissionID, claim.AttemptCount, "render_failed", now)
		cancel()
		logAskEvent("ai_ask.contact_owner_notify.delivered", map[string]any{
			"seam_type":     "DELTA_AUDIT_GAP",
			"submissionId":  submissionID,
			"correlationId": corrID,
			"status":        pg.ContactEmailStatusFailed,
			"errorCode":     "render_failed",
			"attemptCount":  claim.AttemptCount,
		})
		return http.StatusOK
	}

	fromAddr := strings.TrimSpace(d.fromAddress)
	if fromAddr == "" {
		fromAddr = mail.DefaultFromAddress
	}
	msg := mail.Message{
		From:           fromAddr,
		ReplyTo:        sub.Email,
		To:             d.effectiveOwnerTo(),
		Subject:        subject,
		HTMLBody:       htmlBody,
		TextBody:       textBody,
		IdempotencyKey: "contact-owner-notify/" + submissionID,
	}
	if hdrErr := mail.ValidateEmailHeaders(msg); hdrErr != nil {
		logAskEvent("ai_ask.contact_owner_notify.header_injection_rejected", map[string]any{
			"seam_type":     "BOUNDARY_FAULT",
			"submissionId":  submissionID,
			"correlationId": corrID,
			"errorCode":     "header_injection_rejected",
		})
		commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), detachedEmailCommitTimeout)
		_, _ = d.store.MarkContactOwnerNotifyFailedTx(commitCtx, submissionID, claim.AttemptCount, "header_injection_rejected", now)
		cancel()
		logAskEvent("ai_ask.contact_owner_notify.delivered", map[string]any{
			"seam_type":     "DELTA_AUDIT_GAP",
			"submissionId":  submissionID,
			"correlationId": corrID,
			"status":        pg.ContactEmailStatusFailed,
			"errorCode":     "header_injection_rejected",
			"attemptCount":  claim.AttemptCount,
		})
		return http.StatusOK
	}

	// Re-verify submission existence right before irreversible external mail send.
	_, stillExists, err := d.store.LoadContactSubmissionForEmail(ctx, submissionID)
	if err != nil {
		relCtx, relCancel := context.WithTimeout(context.WithoutCancel(ctx), detachedEmailCommitTimeout)
		_, _ = d.store.ReleaseContactOwnerNotifyLeaseTx(relCtx, submissionID, claim.AttemptCount, "load_failed", now)
		relCancel()
		return http.StatusServiceUnavailable
	}
	if !stillExists {
		logAskEvent("ai_ask.contact_owner_notify.delivered", map[string]any{
			"seam_type":     "DELTA_AUDIT_GAP",
			"submissionId":  submissionID,
			"correlationId": corrID,
			"status":        "submission_deleted_cascade",
			"attemptCount":  claim.AttemptCount,
		})
		return http.StatusOK
	}

	sendRes, sendErr := d.mailSender.Send(ctx, msg)
	commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), detachedEmailCommitTimeout)
	defer cancel()

	if sendErr == nil {
		_, _ = d.store.CompleteContactOwnerNotifyTx(commitCtx, submissionID, claim.AttemptCount, sendRes.ProviderMessageID, now)
		logAskEvent("ai_ask.contact_owner_notify.delivered", map[string]any{
			"seam_type":     "DELTA_AUDIT_GAP",
			"submissionId":  submissionID,
			"correlationId": corrID,
			"status":        pg.ContactEmailStatusSent,
			"attemptCount":  claim.AttemptCount,
		})
		return http.StatusOK
	}

	errCode := mail.ErrorCode(sendErr)
	if mail.IsRetryable(sendErr) {
		_, _ = d.store.ReleaseContactOwnerNotifyLeaseTx(commitCtx, submissionID, claim.AttemptCount, errCode, now)
		return http.StatusServiceUnavailable
	}

	_, _ = d.store.MarkContactOwnerNotifyFailedTx(commitCtx, submissionID, claim.AttemptCount, errCode, now)
	logAskEvent("ai_ask.contact_owner_notify.delivered", map[string]any{
		"seam_type":     "DELTA_AUDIT_GAP",
		"submissionId":  submissionID,
		"correlationId": corrID,
		"status":        pg.ContactEmailStatusFailed,
		"errorCode":     errCode,
		"attemptCount":  claim.AttemptCount,
	})
	return http.StatusOK
}
