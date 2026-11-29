package pg

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// InsertSkippedUnconfiguredDelivery records a skipped_unconfigured row without touching rate caps.
func (s *Store) InsertSkippedUnconfiguredDelivery(ctx context.Context, submissionID, idempotencyKey string, now time.Time) error {
	if s == nil {
		return errors.New("store is nil")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if s.pool == nil {
		m := s.contactEmailMem()
		m.mu.Lock()
		defer m.mu.Unlock()
		m.deliveries[submissionID] = &ContactEmailDeliveryRecord{
			SubmissionID:      submissionID,
			Status:            ContactEmailStatusSkippedUnconfigured,
			DeliveryMode:      ContactEmailModeNone,
			AttemptCount:      0,
			IdempotencyKey:    idempotencyKey,
			OwnerNotifyStatus: ContactEmailStatusSkippedUnconfigured,
			CreatedAt:         now,
			UpdatedAt:         now,
		}
		return nil
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO contact_email_deliveries
		 (submission_id, status, delivery_mode, attempt_count, idempotency_key, owner_notify_status, created_at, updated_at)
		 VALUES ($1::uuid, $2, $3, 0, $4, $2, $5, $5)
		 ON CONFLICT (submission_id) DO NOTHING`,
		submissionID, ContactEmailStatusSkippedUnconfigured, ContactEmailModeNone, idempotencyKey, now,
	)
	return err
}

// MarkContactEmailEnqueueFailedTx transitions pending visitor/owner statuses to failed/enqueue_failed
// while preserving already-terminal visitor statuses (such as skipped_cap).
func (s *Store) MarkContactEmailEnqueueFailedTx(ctx context.Context, submissionID string, now time.Time) (bool, error) {
	if s == nil {
		return false, errors.New("store is nil")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if s.pool == nil {
		m := s.contactEmailMem()
		m.mu.Lock()
		defer m.mu.Unlock()
		rec, ok := m.deliveries[submissionID]
		if !ok || (rec.Status != ContactEmailStatusPending && !(rec.Status == ContactEmailStatusSkippedCap && rec.OwnerNotifyStatus == ContactEmailStatusPending)) {
			return false, nil
		}
		errCode := "enqueue_failed"
		if rec.Status == ContactEmailStatusPending {
			rec.Status = ContactEmailStatusFailed
			rec.LastErrorCode = &errCode
		}
		if rec.OwnerNotifyStatus == ContactEmailStatusPending {
			ownerErr := "enqueue_failed"
			rec.OwnerNotifyStatus = ContactEmailStatusFailed
			rec.OwnerNotifyLastErrorCode = &ownerErr
		}
		rec.UpdatedAt = now
		return true, nil
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE contact_email_deliveries
		 SET status = CASE WHEN status = 'pending' THEN 'failed' ELSE status END,
		     last_error_code = CASE WHEN status = 'pending' THEN 'enqueue_failed' ELSE last_error_code END,
		     owner_notify_status = CASE WHEN owner_notify_status = 'pending' THEN 'failed' ELSE owner_notify_status END,
		     owner_notify_last_error_code = CASE WHEN owner_notify_status = 'pending' THEN 'enqueue_failed' ELSE owner_notify_last_error_code END,
		     updated_at = $2
		 WHERE submission_id = $1::uuid
		   AND (status = 'pending' OR (status = 'skipped_cap' AND owner_notify_status = 'pending'))`,
		submissionID, now,
	)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// PersistContactEmailDraftTx stores finalized sanitized draft fields in 'sending' state fenced by attempt_count.
func isActiveContactEmailStatus(status string) bool {
	return status == ContactEmailStatusProcessing || status == ContactEmailStatusSending
}

func (s *Store) PersistContactEmailDraftTx(
	ctx context.Context,
	submissionID string,
	expectedAttempt int,
	mode, subject string,
	paragraphs []string,
	leaseUntil, now time.Time,
) (bool, error) {
	if s == nil {
		return false, errors.New("store is nil")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if s.pool == nil {
		m := s.contactEmailMem()
		m.mu.Lock()
		defer m.mu.Unlock()
		rec, ok := m.deliveries[submissionID]
		if !ok || rec.AttemptCount != expectedAttempt || !isActiveContactEmailStatus(rec.Status) {
			return false, nil
		}
		subj := subject
		rec.Status = ContactEmailStatusSending
		rec.DeliveryMode = mode
		rec.DraftSubject = &subj
		rec.DraftParagraphs = append([]string(nil), paragraphs...)
		rec.LeaseExpiresAt = &leaseUntil
		rec.UpdatedAt = now
		return true, nil
	}
	paraJSON, err := json.Marshal(paragraphs)
	if err != nil {
		return false, err
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE contact_email_deliveries
		 SET status = 'sending', delivery_mode = $3,
		     draft_subject = $4, draft_paragraphs_json = $5::jsonb,
		     lease_expires_at = $6, updated_at = $7
		 WHERE submission_id = $1::uuid AND attempt_count = $2 AND status IN ('processing', 'sending')`,
		submissionID, expectedAttempt, mode, subject, string(paraJSON), leaseUntil, now,
	)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// ReleaseContactEmailLeaseTx clears lease_expires_at while retaining status='sending' and draft_*
// so transient 503 retries can reclaim immediately without a self-inflicted 409 lease lock.
func (s *Store) ReleaseContactEmailLeaseTx(ctx context.Context, submissionID string, expectedAttempt int, errorCode string, now time.Time) (bool, error) {
	if s == nil {
		return false, errors.New("store is nil")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if s.pool == nil {
		m := s.contactEmailMem()
		m.mu.Lock()
		defer m.mu.Unlock()
		rec, ok := m.deliveries[submissionID]
		if !ok || rec.AttemptCount != expectedAttempt || !isActiveContactEmailStatus(rec.Status) {
			return false, nil
		}
		code := strings.TrimSpace(errorCode)
		if code != "" {
			rec.LastErrorCode = &code
		}
		rec.LeaseExpiresAt = nil
		rec.UpdatedAt = now
		return true, nil
	}
	var errArg *string
	if code := strings.TrimSpace(errorCode); code != "" {
		errArg = &code
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE contact_email_deliveries
		 SET lease_expires_at = NULL, last_error_code = $3, updated_at = $4
		 WHERE submission_id = $1::uuid AND attempt_count = $2 AND status IN ('processing', 'sending')`,
		submissionID, expectedAttempt, errArg, now,
	)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// CompleteContactEmailDeliveryTx commits terminal sent/fallback_sent status and wipes draft_* = NULL.
func (s *Store) CompleteContactEmailDeliveryTx(
	ctx context.Context,
	submissionID string,
	expectedAttempt int,
	finalStatus, deliveryMode, providerMsgID string,
	now time.Time,
) (bool, error) {
	if s == nil {
		return false, errors.New("store is nil")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if s.pool == nil {
		m := s.contactEmailMem()
		m.mu.Lock()
		defer m.mu.Unlock()
		rec, ok := m.deliveries[submissionID]
		if !ok || rec.AttemptCount != expectedAttempt || !isActiveContactEmailStatus(rec.Status) {
			return false, nil
		}
		msgID := strings.TrimSpace(providerMsgID)
		rec.Status = finalStatus
		rec.DeliveryMode = deliveryMode
		if msgID != "" {
			rec.ProviderMessageID = &msgID
		}
		rec.LastErrorCode = nil
		rec.DraftSubject = nil
		rec.DraftParagraphs = nil
		rec.LeaseExpiresAt = nil
		rec.SentAt = &now
		rec.UpdatedAt = now
		return true, nil
	}
	var msgArg *string
	if msgID := strings.TrimSpace(providerMsgID); msgID != "" {
		msgArg = &msgID
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE contact_email_deliveries
		 SET status = $3, delivery_mode = $4, provider_message_id = $5,
		     last_error_code = NULL, draft_subject = NULL, draft_paragraphs_json = NULL,
		     lease_expires_at = NULL, sent_at = $6, updated_at = $6
		 WHERE submission_id = $1::uuid AND attempt_count = $2 AND status IN ('processing', 'sending')`,
		submissionID, expectedAttempt, finalStatus, deliveryMode, msgArg, now,
	)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// MarkContactEmailFailedTx commits terminal failed status and wipes draft_* = NULL.
func (s *Store) MarkContactEmailFailedTx(ctx context.Context, submissionID string, expectedAttempt int, errorCode string, now time.Time) (bool, error) {
	if s == nil {
		return false, errors.New("store is nil")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if s.pool == nil {
		m := s.contactEmailMem()
		m.mu.Lock()
		defer m.mu.Unlock()
		rec, ok := m.deliveries[submissionID]
		if !ok || rec.AttemptCount != expectedAttempt || !isActiveContactEmailStatus(rec.Status) {
			return false, nil
		}
		code := strings.TrimSpace(errorCode)
		rec.Status = ContactEmailStatusFailed
		if code != "" {
			rec.LastErrorCode = &code
		}
		rec.DraftSubject = nil
		rec.DraftParagraphs = nil
		rec.LeaseExpiresAt = nil
		rec.UpdatedAt = now
		return true, nil
	}
	var errArg *string
	if code := strings.TrimSpace(errorCode); code != "" {
		errArg = &code
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE contact_email_deliveries
		 SET status = 'failed', last_error_code = $3,
		     draft_subject = NULL, draft_paragraphs_json = NULL,
		     lease_expires_at = NULL, updated_at = $4
		 WHERE submission_id = $1::uuid AND attempt_count = $2 AND status IN ('processing', 'sending')`,
		submissionID, expectedAttempt, errArg, now,
	)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// MarkContactEmailSkippedUnconfiguredTx transitions a claimed row to skipped_unconfigured and wipes drafts.
func (s *Store) MarkContactEmailSkippedUnconfiguredTx(ctx context.Context, submissionID string, expectedAttempt int, now time.Time) (bool, error) {
	if s == nil {
		return false, errors.New("store is nil")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if s.pool == nil {
		m := s.contactEmailMem()
		m.mu.Lock()
		defer m.mu.Unlock()
		rec, ok := m.deliveries[submissionID]
		if !ok || rec.AttemptCount != expectedAttempt || !isActiveContactEmailStatus(rec.Status) {
			return false, nil
		}
		rec.Status = ContactEmailStatusSkippedUnconfigured
		rec.DeliveryMode = ContactEmailModeNone
		rec.DraftSubject = nil
		rec.DraftParagraphs = nil
		rec.LeaseExpiresAt = nil
		rec.UpdatedAt = now
		return true, nil
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE contact_email_deliveries
		 SET status = 'skipped_unconfigured', delivery_mode = 'none',
		     draft_subject = NULL, draft_paragraphs_json = NULL,
		     lease_expires_at = NULL, updated_at = $3
		 WHERE submission_id = $1::uuid AND attempt_count = $2 AND status IN ('processing', 'sending')`,
		submissionID, expectedAttempt, now,
	)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}
