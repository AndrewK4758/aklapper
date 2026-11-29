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
// enforcing the UTC-day owner cap on attempt 0 -> 1 inside the same transaction so transient errors
// roll back both the cap increment and attempt_count without allowing a cap bypass on retry.
// Pass maxDailyOwner > 0 for an explicit cap, 0 for DefaultContactEmailMaxOwnerPerDay, or < 0 to skip cap checks.
func (s *Store) ClaimContactOwnerNotifyTx(
	ctx context.Context,
	submissionID string,
	now time.Time,
	leaseTTL, retryHorizon time.Duration,
	maxAttempts, maxDailyOwner int,
) (ClaimContactOwnerNotifyResult, error) {
	if s == nil {
		return ClaimContactOwnerNotifyResult{}, errors.New("store is nil")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if s.pool == nil {
		return s.claimContactOwnerNotifyMem(submissionID, now, leaseTTL, retryHorizon, maxAttempts, maxDailyOwner), nil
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
		if _, err = tx.Exec(ctx,
			`UPDATE contact_email_deliveries
			 SET owner_notify_status = 'failed', owner_notify_last_error_code = 'retry_horizon_expired',
			     owner_notify_lease_expires_at = NULL, updated_at = $2
			 WHERE submission_id = $1::uuid`,
			submissionID, now,
		); err != nil {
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
		if _, err = tx.Exec(ctx,
			`UPDATE contact_email_deliveries
			 SET owner_notify_status = 'failed', owner_notify_last_error_code = 'max_attempts_exceeded',
			     owner_notify_lease_expires_at = NULL, updated_at = $2
			 WHERE submission_id = $1::uuid`,
			submissionID, now,
		); err != nil {
			return ClaimContactOwnerNotifyResult{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return ClaimContactOwnerNotifyResult{}, err
		}
		return ClaimContactOwnerNotifyResult{Outcome: ClaimMaxAttemptsExceeded, SubmissionID: submissionID, AttemptCount: attemptCount}, nil
	}

	if attemptCount == 0 && maxDailyOwner >= 0 {
		capLimit := maxDailyOwner
		if capLimit == 0 {
			capLimit = DefaultContactEmailMaxOwnerPerDay
		}
		capKey := "contact_email:owner_day:" + now.UTC().Format("2006-01-02")
		if _, err := tx.Exec(ctx,
			`INSERT INTO rate_limit_buckets (scope_key, window_start, turns_used, tokens_used)
			 VALUES ($1, $2, 0, 0)
			 ON CONFLICT (scope_key) DO NOTHING`,
			capKey, now,
		); err != nil {
			return ClaimContactOwnerNotifyResult{}, err
		}
		var used int
		if err := tx.QueryRow(ctx, `SELECT turns_used FROM rate_limit_buckets WHERE scope_key = $1 FOR UPDATE`, capKey).Scan(&used); err != nil {
			return ClaimContactOwnerNotifyResult{}, err
		}
		if used >= capLimit {
			if _, err = tx.Exec(ctx,
				`UPDATE contact_email_deliveries
				 SET owner_notify_status = 'skipped_cap', owner_notify_last_error_code = 'cap_owner_day',
				     owner_notify_lease_expires_at = NULL, updated_at = $2
				 WHERE submission_id = $1::uuid`,
				submissionID, now,
			); err != nil {
				return ClaimContactOwnerNotifyResult{}, err
			}
			if err := tx.Commit(ctx); err != nil {
				return ClaimContactOwnerNotifyResult{}, err
			}
			return ClaimContactOwnerNotifyResult{Outcome: ClaimOwnerCapExceeded, SubmissionID: submissionID, AttemptCount: attemptCount}, nil
		}
		if _, err := tx.Exec(ctx, `UPDATE rate_limit_buckets SET turns_used = turns_used + 1 WHERE scope_key = $1`, capKey); err != nil {
			return ClaimContactOwnerNotifyResult{}, err
		}
	}

	nextAttempt := attemptCount + 1
	leaseUntil := now.Add(leaseTTL)
	if _, err = tx.Exec(ctx,
		`UPDATE contact_email_deliveries
		 SET owner_notify_status = 'processing', owner_notify_attempt_count = $2,
		     owner_notify_lease_expires_at = $3, updated_at = $4
		 WHERE submission_id = $1::uuid`,
		submissionID, nextAttempt, leaseUntil, now,
	); err != nil {
		return ClaimContactOwnerNotifyResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ClaimContactOwnerNotifyResult{}, err
	}
	return ClaimContactOwnerNotifyResult{Outcome: ClaimClaimed, SubmissionID: submissionID, AttemptCount: nextAttempt, CreatedAt: createdAt}, nil
}

func (s *Store) claimContactOwnerNotifyMem(
	submissionID string,
	now time.Time,
	leaseTTL, retryHorizon time.Duration,
	maxAttempts, maxDailyOwner int,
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
	if rec.OwnerNotifyAttemptCount == 0 && maxDailyOwner >= 0 {
		capLimit := maxDailyOwner
		if capLimit == 0 {
			capLimit = DefaultContactEmailMaxOwnerPerDay
		}
		capKey := "contact_email:owner_day:" + now.UTC().Format("2006-01-02")
		b, exists := m.buckets[capKey]
		if !exists {
			m.buckets[capKey] = &memEmailWindowBucket{windowStart: now, count: 1}
		} else {
			if b.count >= capLimit {
				code := "cap_owner_day"
				rec.OwnerNotifyStatus = ContactEmailStatusSkippedCap
				rec.OwnerNotifyLastErrorCode = &code
				rec.OwnerNotifyLeaseExpiresAt = nil
				rec.UpdatedAt = now
				return ClaimContactOwnerNotifyResult{Outcome: ClaimOwnerCapExceeded, SubmissionID: submissionID, AttemptCount: rec.OwnerNotifyAttemptCount}
			}
			b.count++
		}
	}
	rec.OwnerNotifyAttemptCount++
	leaseUntil := now.Add(leaseTTL)
	rec.OwnerNotifyStatus = ContactEmailStatusProcessing
	rec.OwnerNotifyLeaseExpiresAt = &leaseUntil
	rec.UpdatedAt = now
	return ClaimContactOwnerNotifyResult{Outcome: ClaimClaimed, SubmissionID: submissionID, AttemptCount: rec.OwnerNotifyAttemptCount, CreatedAt: rec.CreatedAt}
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
