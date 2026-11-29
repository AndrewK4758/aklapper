package pg

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ClaimContactOwnerNotifyResult carries the optimistic owner_notify_attempt_count fencing token.
type ClaimContactOwnerNotifyResult struct {
	Outcome      ClaimContactEmailOutcome
	SubmissionID string
	AttemptCount int
	CreatedAt    time.Time
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func isTerminalOwnerNotifyStatus(status string) bool {
	switch status {
	case ContactEmailStatusSent,
		ContactEmailStatusSkippedCap,
		ContactEmailStatusSkippedUnconfigured,
		ContactEmailStatusFailed:
		return true
	default:
		return false
	}
}

// GetContactEmailBucketCountForTest returns the in-memory turns count for a rate-limit bucket key.
func (s *Store) GetContactEmailBucketCountForTest(key string) int {
	return s.getMemEmailBucketCount(key)
}

// SeedContactEmailBucketForTest seeds an in-memory rate-limit bucket count for isolated unit tests.
func (s *Store) SeedContactEmailBucketForTest(key string, count int, windowStart time.Time) {
	if s == nil {
		return
	}
	m := s.contactEmailMem()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.buckets[key] = &memEmailWindowBucket{windowStart: windowStart, count: count}
}

// ClaimContactOwnerNotifyTx atomically claims an owner notification lease on contact_email_deliveries,
// incrementing owner_notify_attempt_count as an optimistic fencing token.
func (s *Store) ClaimContactOwnerNotifyTx(
	ctx context.Context,
	submissionID string,
	now time.Time,
	leaseTTL, retryHorizon time.Duration,
	maxAttempts int,
) (ClaimContactOwnerNotifyResult, error) {
	if s == nil {
		return ClaimContactOwnerNotifyResult{}, errors.New("store is nil")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if s.pool == nil {
		return s.claimContactOwnerNotifyMem(submissionID, now, leaseTTL, retryHorizon, maxAttempts), nil
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ClaimContactOwnerNotifyResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		status       string
		attemptCount int
		leaseExpires *time.Time
		createdAt    time.Time
	)
	err = tx.QueryRow(ctx,
		`SELECT owner_notify_status, owner_notify_attempt_count, owner_notify_lease_expires_at, created_at
		 FROM contact_email_deliveries
		 WHERE submission_id = $1::uuid
		 FOR UPDATE`,
		submissionID,
	).Scan(&status, &attemptCount, &leaseExpires, &createdAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ClaimContactOwnerNotifyResult{Outcome: ClaimNotFound, SubmissionID: submissionID}, nil
		}
		return ClaimContactOwnerNotifyResult{}, err
	}

	if isTerminalOwnerNotifyStatus(status) {
		return ClaimContactOwnerNotifyResult{Outcome: ClaimAlreadyTerminal, SubmissionID: submissionID, AttemptCount: attemptCount}, nil
	}
	if retryHorizon > 0 && now.Sub(createdAt) >= retryHorizon {
		_, err = tx.Exec(ctx,
			`UPDATE contact_email_deliveries
			 SET owner_notify_status = 'failed', owner_notify_last_error_code = 'retry_horizon_expired',
			     owner_notify_lease_expires_at = NULL, updated_at = $2
			 WHERE submission_id = $1::uuid`,
			submissionID, now,
		)
		if err != nil {
			return ClaimContactOwnerNotifyResult{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return ClaimContactOwnerNotifyResult{}, err
		}
		return ClaimContactOwnerNotifyResult{Outcome: ClaimRetryHorizonExpired, SubmissionID: submissionID, AttemptCount: attemptCount}, nil
	}
	if status == ContactEmailStatusProcessing && leaseExpires != nil && leaseExpires.After(now) {
		return ClaimContactOwnerNotifyResult{Outcome: ClaimLeaseActive, SubmissionID: submissionID, AttemptCount: attemptCount}, nil
	}
	if maxAttempts > 0 && attemptCount >= maxAttempts {
		_, err = tx.Exec(ctx,
			`UPDATE contact_email_deliveries
			 SET owner_notify_status = 'failed', owner_notify_last_error_code = 'max_attempts_exceeded',
			     owner_notify_lease_expires_at = NULL, updated_at = $2
			 WHERE submission_id = $1::uuid`,
			submissionID, now,
		)
		if err != nil {
			return ClaimContactOwnerNotifyResult{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return ClaimContactOwnerNotifyResult{}, err
		}
		return ClaimContactOwnerNotifyResult{Outcome: ClaimMaxAttemptsExceeded, SubmissionID: submissionID, AttemptCount: attemptCount}, nil
	}

	nextAttempt := attemptCount + 1
	leaseUntil := now.Add(leaseTTL)
	_, err = tx.Exec(ctx,
		`UPDATE contact_email_deliveries
		 SET owner_notify_status = 'processing', owner_notify_attempt_count = $2,
		     owner_notify_lease_expires_at = $3, updated_at = $4
		 WHERE submission_id = $1::uuid`,
		submissionID, nextAttempt, leaseUntil, now,
	)
	if err != nil {
		return ClaimContactOwnerNotifyResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ClaimContactOwnerNotifyResult{}, err
	}
	return ClaimContactOwnerNotifyResult{
		Outcome:      ClaimClaimed,
		SubmissionID: submissionID,
		AttemptCount: nextAttempt,
		CreatedAt:    createdAt,
	}, nil
}

func (s *Store) claimContactOwnerNotifyMem(
	submissionID string,
	now time.Time,
	leaseTTL, retryHorizon time.Duration,
	maxAttempts int,
) ClaimContactOwnerNotifyResult {
	m := s.contactEmailMem()
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.deliveries[submissionID]
	if !ok {
		return ClaimContactOwnerNotifyResult{Outcome: ClaimNotFound, SubmissionID: submissionID}
	}
	if rec.OwnerNotifyStatus == "" {
		rec.OwnerNotifyStatus = ContactEmailStatusPending
	}
	if isTerminalOwnerNotifyStatus(rec.OwnerNotifyStatus) {
		return ClaimContactOwnerNotifyResult{Outcome: ClaimAlreadyTerminal, SubmissionID: submissionID, AttemptCount: rec.OwnerNotifyAttemptCount}
	}
	if retryHorizon > 0 && now.Sub(rec.CreatedAt) >= retryHorizon {
		code := "retry_horizon_expired"
		rec.OwnerNotifyStatus = ContactEmailStatusFailed
		rec.OwnerNotifyLastErrorCode = &code
		rec.OwnerNotifyLeaseExpiresAt = nil
		rec.UpdatedAt = now
		return ClaimContactOwnerNotifyResult{Outcome: ClaimRetryHorizonExpired, SubmissionID: submissionID, AttemptCount: rec.OwnerNotifyAttemptCount}
	}
	if rec.OwnerNotifyStatus == ContactEmailStatusProcessing && rec.OwnerNotifyLeaseExpiresAt != nil && rec.OwnerNotifyLeaseExpiresAt.After(now) {
		return ClaimContactOwnerNotifyResult{Outcome: ClaimLeaseActive, SubmissionID: submissionID, AttemptCount: rec.OwnerNotifyAttemptCount}
	}
	if maxAttempts > 0 && rec.OwnerNotifyAttemptCount >= maxAttempts {
		code := "max_attempts_exceeded"
		rec.OwnerNotifyStatus = ContactEmailStatusFailed
		rec.OwnerNotifyLastErrorCode = &code
		rec.OwnerNotifyLeaseExpiresAt = nil
		rec.UpdatedAt = now
		return ClaimContactOwnerNotifyResult{Outcome: ClaimMaxAttemptsExceeded, SubmissionID: submissionID, AttemptCount: rec.OwnerNotifyAttemptCount}
	}
	rec.OwnerNotifyAttemptCount++
	leaseUntil := now.Add(leaseTTL)
	rec.OwnerNotifyStatus = ContactEmailStatusProcessing
	rec.OwnerNotifyLeaseExpiresAt = &leaseUntil
	rec.UpdatedAt = now
	return ClaimContactOwnerNotifyResult{
		Outcome:      ClaimClaimed,
		SubmissionID: submissionID,
		AttemptCount: rec.OwnerNotifyAttemptCount,
		CreatedAt:    rec.CreatedAt,
	}
}

// CompleteContactOwnerNotifyTx commits terminal owner_notify_status='sent' fenced by owner_notify_attempt_count.
func (s *Store) CompleteContactOwnerNotifyTx(ctx context.Context, submissionID string, expectedAttempt int, providerMsgID string, now time.Time) (bool, error) {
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
		if !ok || rec.OwnerNotifyAttemptCount != expectedAttempt || rec.OwnerNotifyStatus != ContactEmailStatusProcessing {
			return false, nil
		}
		if msgID := strings.TrimSpace(providerMsgID); msgID != "" {
			rec.OwnerNotifyProviderMessageID = &msgID
		}
		rec.OwnerNotifyStatus = ContactEmailStatusSent
		rec.OwnerNotifyLastErrorCode = nil
		rec.OwnerNotifyLeaseExpiresAt = nil
		rec.OwnerNotifySentAt = &now
		rec.UpdatedAt = now
		return true, nil
	}
	var msgArg *string
	if msgID := strings.TrimSpace(providerMsgID); msgID != "" {
		msgArg = &msgID
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE contact_email_deliveries
		 SET owner_notify_status = 'sent', owner_notify_provider_message_id = $3,
		     owner_notify_last_error_code = NULL, owner_notify_lease_expires_at = NULL,
		     owner_notify_sent_at = $4, updated_at = $4
		 WHERE submission_id = $1::uuid AND owner_notify_attempt_count = $2 AND owner_notify_status = 'processing'`,
		submissionID, expectedAttempt, msgArg, now,
	)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// ReleaseContactOwnerNotifyLeaseTx resets owner_notify_status to 'pending' and clears lease_expires_at for retry.
func (s *Store) ReleaseContactOwnerNotifyLeaseTx(ctx context.Context, submissionID string, expectedAttempt int, errorCode string, now time.Time) (bool, error) {
	return s.transitionOwnerNotifyTx(ctx, submissionID, expectedAttempt, ContactEmailStatusPending, errorCode, now)
}

// MarkContactOwnerNotifyFailedTx commits terminal owner_notify_status='failed' fenced by owner_notify_attempt_count.
func (s *Store) MarkContactOwnerNotifyFailedTx(ctx context.Context, submissionID string, expectedAttempt int, errorCode string, now time.Time) (bool, error) {
	return s.transitionOwnerNotifyTx(ctx, submissionID, expectedAttempt, ContactEmailStatusFailed, errorCode, now)
}

// MarkContactOwnerNotifySkippedCapTx commits terminal owner_notify_status='skipped_cap' fenced by owner_notify_attempt_count.
func (s *Store) MarkContactOwnerNotifySkippedCapTx(ctx context.Context, submissionID string, expectedAttempt int, errorCode string, now time.Time) (bool, error) {
	return s.transitionOwnerNotifyTx(ctx, submissionID, expectedAttempt, ContactEmailStatusSkippedCap, errorCode, now)
}

// MarkContactOwnerNotifySkippedUnconfiguredTx commits terminal owner_notify_status='skipped_unconfigured'.
func (s *Store) MarkContactOwnerNotifySkippedUnconfiguredTx(ctx context.Context, submissionID string, expectedAttempt int, now time.Time) (bool, error) {
	return s.transitionOwnerNotifyTx(ctx, submissionID, expectedAttempt, ContactEmailStatusSkippedUnconfigured, "", now)
}

func (s *Store) transitionOwnerNotifyTx(ctx context.Context, submissionID string, expectedAttempt int, nextStatus, errorCode string, now time.Time) (bool, error) {
	if s == nil {
		return false, errors.New("store is nil")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	code := strings.TrimSpace(errorCode)
	if s.pool == nil {
		m := s.contactEmailMem()
		m.mu.Lock()
		defer m.mu.Unlock()
		rec, ok := m.deliveries[submissionID]
		if !ok || rec.OwnerNotifyAttemptCount != expectedAttempt || rec.OwnerNotifyStatus != ContactEmailStatusProcessing {
			return false, nil
		}
		rec.OwnerNotifyStatus = nextStatus
		if code != "" {
			c := code
			rec.OwnerNotifyLastErrorCode = &c
		}
		rec.OwnerNotifyLeaseExpiresAt = nil
		rec.UpdatedAt = now
		return true, nil
	}
	var errArg *string
	if code != "" {
		errArg = &code
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE contact_email_deliveries
		 SET owner_notify_status = $3, owner_notify_last_error_code = COALESCE($4, owner_notify_last_error_code),
		     owner_notify_lease_expires_at = NULL, updated_at = $5
		 WHERE submission_id = $1::uuid AND owner_notify_attempt_count = $2 AND owner_notify_status = 'processing'`,
		submissionID, expectedAttempt, nextStatus, errArg, now,
	)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// ConsumeContactEmailOwnerCapTx atomically checks and increments the UTC-day owner notification cap (default 50/day).
func (s *Store) ConsumeContactEmailOwnerCapTx(ctx context.Context, utcDay string, maxDaily int, now time.Time) (bool, error) {
	if s == nil {
		return false, errors.New("store is nil")
	}
	if maxDaily <= 0 {
		maxDaily = DefaultContactEmailMaxOwnerPerDay
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	key := "contact_email:owner_day:" + strings.TrimSpace(utcDay)

	if s.pool == nil {
		m := s.contactEmailMem()
		m.mu.Lock()
		defer m.mu.Unlock()
		b, ok := m.buckets[key]
		if !ok {
			m.buckets[key] = &memEmailWindowBucket{windowStart: now, count: 1}
			return true, nil
		}
		if b.count >= maxDaily {
			return false, nil
		}
		b.count++
		return true, nil
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx,
		`INSERT INTO rate_limit_buckets (scope_key, window_start, turns_used, tokens_used)
		 VALUES ($1, $2, 0, 0)
		 ON CONFLICT (scope_key) DO NOTHING`,
		key, now,
	); err != nil {
		return false, err
	}
	var used int
	if err := tx.QueryRow(ctx,
		`SELECT turns_used FROM rate_limit_buckets WHERE scope_key = $1 FOR UPDATE`,
		key,
	).Scan(&used); err != nil {
		return false, err
	}
	if used >= maxDaily {
		return false, nil
	}
	if _, err := tx.Exec(ctx,
		`UPDATE rate_limit_buckets SET turns_used = turns_used + 1 WHERE scope_key = $1`,
		key,
	); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}
