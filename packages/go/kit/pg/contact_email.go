package pg

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	ContactEmailStatusPending             = "pending"
	ContactEmailStatusProcessing          = "processing"
	ContactEmailStatusSending             = "sending"
	ContactEmailStatusSent                = "sent"
	ContactEmailStatusFallbackSent        = "fallback_sent"
	ContactEmailStatusSkippedCap          = "skipped_cap"
	ContactEmailStatusSkippedUnconfigured = "skipped_unconfigured"
	ContactEmailStatusFailed              = "failed"

	ContactEmailModePending  = "pending"
	ContactEmailModeAI       = "ai"
	ContactEmailModeFallback = "fallback"
	ContactEmailModeNone     = "none"
)

// ClaimContactEmailOutcome describes the result of claiming a delivery row lease.
type ClaimContactEmailOutcome string

const (
	ClaimClaimed             ClaimContactEmailOutcome = "claimed"
	ClaimAlreadyTerminal     ClaimContactEmailOutcome = "already_terminal"
	ClaimLeaseActive         ClaimContactEmailOutcome = "lease_active"
	ClaimNotFound            ClaimContactEmailOutcome = "not_found"
	ClaimRetryHorizonExpired ClaimContactEmailOutcome = "retry_horizon_expired"
	ClaimMaxAttemptsExceeded ClaimContactEmailOutcome = "max_attempts_exceeded"
	ClaimOwnerCapExceeded    ClaimContactEmailOutcome = "owner_cap_exceeded"
)

// ContactEmailDeliveryRecord mirrors a row in contact_email_deliveries.
type ContactEmailDeliveryRecord struct {
	SubmissionID                 string
	Status                       string
	DeliveryMode                 string
	AttemptCount                 int
	IdempotencyKey               string
	ProviderMessageID            *string
	LastErrorCode                *string
	DraftSubject                 *string
	DraftParagraphs              []string
	LeaseExpiresAt               *time.Time
	SentAt                       *time.Time
	OwnerNotifyStatus            string
	OwnerNotifyAttemptCount      int
	OwnerNotifyProviderMessageID *string
	OwnerNotifyLastErrorCode     *string
	OwnerNotifyLeaseExpiresAt    *time.Time
	OwnerNotifySentAt            *time.Time
	CreatedAt                    time.Time
	UpdatedAt                    time.Time
}

// ContactSubmissionForEmail holds non-attachment contact_submissions fields needed for email synthesis.
type ContactSubmissionForEmail struct {
	ID                  string
	Name                string
	Email               string
	Phone               *string
	Message             string
	AttachmentName      *string
	AttachmentSizeBytes *int64
	GuestSessionID      *string
	CreatedAt           time.Time
}

// ClaimContactEmailResult carries the optimistic attempt_count fencing token and any persisted draft.
type ClaimContactEmailResult struct {
	Outcome           ClaimContactEmailOutcome
	SubmissionID      string
	VisitorStatus     string
	LastErrorCode     string
	AttemptCount      int
	IdempotencyKey    string
	DeliveryMode      string
	HasPersistedDraft bool
	DraftSubject      string
	DraftParagraphs   []string
	CreatedAt         time.Time
}

type memEmailWindowBucket struct {
	windowStart time.Time
	count       int
}

type contactEmailMemState struct {
	mu          sync.Mutex
	deliveries  map[string]*ContactEmailDeliveryRecord
	submissions map[string]ContactSubmissionForEmail
	buckets     map[string]*memEmailWindowBucket
}

var contactEmailMemStates sync.Map

func (s *Store) contactEmailMem() *contactEmailMemState {
	if val, ok := contactEmailMemStates.Load(s); ok {
		return val.(*contactEmailMemState)
	}
	fresh := &contactEmailMemState{
		deliveries:  make(map[string]*ContactEmailDeliveryRecord),
		submissions: make(map[string]ContactSubmissionForEmail),
		buckets:     make(map[string]*memEmailWindowBucket),
	}
	actual, _ := contactEmailMemStates.LoadOrStore(s, fresh)
	return actual.(*contactEmailMemState)
}

func isTerminalContactEmailStatus(status string) bool {
	switch status {
	case ContactEmailStatusSent,
		ContactEmailStatusFallbackSent,
		ContactEmailStatusSkippedCap,
		ContactEmailStatusSkippedUnconfigured,
		ContactEmailStatusFailed:
		return true
	default:
		return false
	}
}

// SeedContactSubmissionForTest stores a contact submission in memory mode for isolated unit tests.
func (s *Store) SeedContactSubmissionForTest(sub ContactSubmissionForEmail) {
	if s == nil {
		return
	}
	m := s.contactEmailMem()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.submissions[sub.ID] = sub
}

// GetContactEmailDeliveryForTest inspects an in-memory delivery record in unit tests.
func (s *Store) GetContactEmailDeliveryForTest(submissionID string) (ContactEmailDeliveryRecord, bool) {
	if s == nil {
		return ContactEmailDeliveryRecord{}, false
	}
	m := s.contactEmailMem()
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.deliveries[submissionID]
	if !ok {
		return ContactEmailDeliveryRecord{}, false
	}
	cp := *rec
	cp.DraftParagraphs = append([]string(nil), rec.DraftParagraphs...)
	return cp, true
}

// ClaimContactEmailDeliveryTx atomically claims a lease, increments attempt_count as a fencing
// token, enforces the <20h retry horizon, and returns any persisted draft when reclaiming 'sending'.
func (s *Store) ClaimContactEmailDeliveryTx(
	ctx context.Context,
	submissionID string,
	now time.Time,
	leaseTTL, retryHorizon time.Duration,
	maxAttempts int,
) (ClaimContactEmailResult, error) {
	if s == nil {
		return ClaimContactEmailResult{}, errors.New("store is nil")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if s.pool == nil {
		return s.claimContactEmailMem(submissionID, now, leaseTTL, retryHorizon, maxAttempts), nil
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ClaimContactEmailResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		status       string
		deliveryMode string
		attemptCount int
		idemKey      string
		lastErrCode  *string
		draftSubject *string
		draftParaRaw []byte
		leaseExpires *time.Time
		createdAt    time.Time
	)
	err = tx.QueryRow(ctx,
		`SELECT status, delivery_mode, attempt_count, idempotency_key, last_error_code,
		        draft_subject, draft_paragraphs_json, lease_expires_at, created_at
		 FROM contact_email_deliveries
		 WHERE submission_id = $1::uuid
		 FOR UPDATE`,
		submissionID,
	).Scan(&status, &deliveryMode, &attemptCount, &idemKey, &lastErrCode, &draftSubject, &draftParaRaw, &leaseExpires, &createdAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ClaimContactEmailResult{Outcome: ClaimNotFound, SubmissionID: submissionID}, nil
		}
		return ClaimContactEmailResult{}, err
	}
	errCodeVal := derefString(lastErrCode)

	if isTerminalContactEmailStatus(status) {
		return ClaimContactEmailResult{Outcome: ClaimAlreadyTerminal, SubmissionID: submissionID, VisitorStatus: status, LastErrorCode: errCodeVal, AttemptCount: attemptCount}, nil
	}
	if retryHorizon > 0 && now.Sub(createdAt) >= retryHorizon {
		_, err = tx.Exec(ctx,
			`UPDATE contact_email_deliveries
			 SET status = 'failed', last_error_code = 'retry_horizon_expired',
			     draft_subject = NULL, draft_paragraphs_json = NULL,
			     lease_expires_at = NULL, updated_at = $2
			 WHERE submission_id = $1::uuid`,
			submissionID, now,
		)
		if err != nil {
			return ClaimContactEmailResult{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return ClaimContactEmailResult{}, err
		}
		return ClaimContactEmailResult{Outcome: ClaimRetryHorizonExpired, SubmissionID: submissionID, VisitorStatus: ContactEmailStatusFailed, LastErrorCode: "retry_horizon_expired", AttemptCount: attemptCount}, nil
	}
	if (status == ContactEmailStatusProcessing || status == ContactEmailStatusSending) && leaseExpires != nil && leaseExpires.After(now) {
		return ClaimContactEmailResult{Outcome: ClaimLeaseActive, SubmissionID: submissionID, VisitorStatus: status, LastErrorCode: errCodeVal, AttemptCount: attemptCount}, nil
	}
	if maxAttempts > 0 && attemptCount >= maxAttempts {
		_, err = tx.Exec(ctx,
			`UPDATE contact_email_deliveries
			 SET status = 'failed', last_error_code = 'max_attempts_exceeded',
			     draft_subject = NULL, draft_paragraphs_json = NULL,
			     lease_expires_at = NULL, updated_at = $2
			 WHERE submission_id = $1::uuid`,
			submissionID, now,
		)
		if err != nil {
			return ClaimContactEmailResult{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return ClaimContactEmailResult{}, err
		}
		return ClaimContactEmailResult{Outcome: ClaimMaxAttemptsExceeded, SubmissionID: submissionID, VisitorStatus: ContactEmailStatusFailed, LastErrorCode: "max_attempts_exceeded", AttemptCount: attemptCount}, nil
	}

	nextAttempt := attemptCount + 1
	leaseUntil := now.Add(leaseTTL)
	nextStatus := ContactEmailStatusProcessing
	var hasDraft bool
	var parsedSubject string
	var parsedParagraphs []string
	if status == ContactEmailStatusSending && draftSubject != nil && len(draftParaRaw) > 0 {
		if json.Unmarshal(draftParaRaw, &parsedParagraphs) == nil && len(parsedParagraphs) > 0 {
			nextStatus = ContactEmailStatusSending
			hasDraft = true
			parsedSubject = *draftSubject
		}
	}

	_, err = tx.Exec(ctx,
		`UPDATE contact_email_deliveries
		 SET status = $2, attempt_count = $3, lease_expires_at = $4, updated_at = $5
		 WHERE submission_id = $1::uuid`,
		submissionID, nextStatus, nextAttempt, leaseUntil, now,
	)
	if err != nil {
		return ClaimContactEmailResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ClaimContactEmailResult{}, err
	}
	return ClaimContactEmailResult{
		Outcome:           ClaimClaimed,
		SubmissionID:      submissionID,
		AttemptCount:      nextAttempt,
		IdempotencyKey:    idemKey,
		DeliveryMode:      deliveryMode,
		HasPersistedDraft: hasDraft,
		DraftSubject:      parsedSubject,
		DraftParagraphs:   parsedParagraphs,
		CreatedAt:         createdAt,
	}, nil
}

func (s *Store) claimContactEmailMem(
	submissionID string,
	now time.Time,
	leaseTTL, retryHorizon time.Duration,
	maxAttempts int,
) ClaimContactEmailResult {
	m := s.contactEmailMem()
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.deliveries[submissionID]
	if !ok {
		return ClaimContactEmailResult{Outcome: ClaimNotFound, SubmissionID: submissionID}
	}
	if isTerminalContactEmailStatus(rec.Status) {
		return ClaimContactEmailResult{
			Outcome:       ClaimAlreadyTerminal,
			SubmissionID:  submissionID,
			VisitorStatus: rec.Status,
			LastErrorCode: derefString(rec.LastErrorCode),
			AttemptCount:  rec.AttemptCount,
		}
	}
	if retryHorizon > 0 && now.Sub(rec.CreatedAt) >= retryHorizon {
		code := "retry_horizon_expired"
		rec.Status = ContactEmailStatusFailed
		rec.LastErrorCode = &code
		rec.DraftSubject = nil
		rec.DraftParagraphs = nil
		rec.LeaseExpiresAt = nil
		rec.UpdatedAt = now
		return ClaimContactEmailResult{Outcome: ClaimRetryHorizonExpired, SubmissionID: submissionID, VisitorStatus: ContactEmailStatusFailed, LastErrorCode: code, AttemptCount: rec.AttemptCount}
	}
	if (rec.Status == ContactEmailStatusProcessing || rec.Status == ContactEmailStatusSending) && rec.LeaseExpiresAt != nil && rec.LeaseExpiresAt.After(now) {
		return ClaimContactEmailResult{Outcome: ClaimLeaseActive, SubmissionID: submissionID, VisitorStatus: rec.Status, LastErrorCode: derefString(rec.LastErrorCode), AttemptCount: rec.AttemptCount}
	}
	if maxAttempts > 0 && rec.AttemptCount >= maxAttempts {
		code := "max_attempts_exceeded"
		rec.Status = ContactEmailStatusFailed
		rec.LastErrorCode = &code
		rec.DraftSubject = nil
		rec.DraftParagraphs = nil
		rec.LeaseExpiresAt = nil
		rec.UpdatedAt = now
		return ClaimContactEmailResult{Outcome: ClaimMaxAttemptsExceeded, SubmissionID: submissionID, VisitorStatus: ContactEmailStatusFailed, LastErrorCode: code, AttemptCount: rec.AttemptCount}
	}
	rec.AttemptCount++
	leaseUntil := now.Add(leaseTTL)
	rec.LeaseExpiresAt = &leaseUntil
	rec.UpdatedAt = now
	hasDraft := rec.Status == ContactEmailStatusSending && rec.DraftSubject != nil && len(rec.DraftParagraphs) > 0
	if !hasDraft {
		rec.Status = ContactEmailStatusProcessing
	}
	out := ClaimContactEmailResult{
		Outcome:           ClaimClaimed,
		SubmissionID:      submissionID,
		AttemptCount:      rec.AttemptCount,
		IdempotencyKey:    rec.IdempotencyKey,
		DeliveryMode:      rec.DeliveryMode,
		HasPersistedDraft: hasDraft,
		CreatedAt:         rec.CreatedAt,
	}
	if hasDraft {
		out.DraftSubject = *rec.DraftSubject
		out.DraftParagraphs = append([]string(nil), rec.DraftParagraphs...)
	}
	return out
}

// LoadContactSubmissionForEmail reads non-attachment visitor fields for email personalization.
func (s *Store) LoadContactSubmissionForEmail(ctx context.Context, submissionID string) (ContactSubmissionForEmail, bool, error) {
	if s == nil {
		return ContactSubmissionForEmail{}, false, errors.New("store is nil")
	}
	if s.pool == nil {
		m := s.contactEmailMem()
		m.mu.Lock()
		defer m.mu.Unlock()
		sub, ok := m.submissions[submissionID]
		return sub, ok, nil
	}
	var out ContactSubmissionForEmail
	err := s.pool.QueryRow(ctx,
		`SELECT id::text, name, email, phone, message, attachment_name, attachment_size_bytes, guest_session_id, created_at
		 FROM contact_submissions
		 WHERE id = $1::uuid`,
		submissionID,
	).Scan(&out.ID, &out.Name, &out.Email, &out.Phone, &out.Message, &out.AttachmentName, &out.AttachmentSizeBytes, &out.GuestSessionID, &out.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ContactSubmissionForEmail{}, false, nil
		}
		return ContactSubmissionForEmail{}, false, err
	}
	return out, true, nil
}
