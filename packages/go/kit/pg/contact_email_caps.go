package pg

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
)

const (
	DefaultContactEmailMaxPerIP        = 3
	DefaultContactEmailIPWindow        = time.Hour
	DefaultContactEmailMaxPerRecipient = 2
	DefaultContactEmailRecipientWindow = 24 * time.Hour
	DefaultContactEmailMaxPerDay       = 45
	DefaultContactEmailMaxAIPerDay     = 50
	DefaultContactEmailMaxOwnerPerDay  = 50
)

// ReserveContactEmailInput defines the 3 hashed/UTC-day cap keys and limits for an atomic slot reservation.
type ReserveContactEmailInput struct {
	SubmissionID    string
	IdempotencyKey  string
	IPKey           string
	RecipientKey    string
	DayKey          string
	MaxPerIP        int
	IPWindow        time.Duration
	MaxPerRecipient int
	RecipientWindow time.Duration
	MaxPerDay       int
	Now             time.Time
}

// ReserveContactEmailResult reports whether the slot was reserved ('pending') or suppressed ('skipped_cap').
type ReserveContactEmailResult struct {
	Allowed      bool
	Status       string
	CapErrorCode string
}

type capBucketSpec struct {
	key        string
	maxCount   int
	window     time.Duration
	errorCode  string
	isFixedDay bool
}

func (in *ReserveContactEmailInput) normalize() {
	if in.MaxPerIP <= 0 {
		in.MaxPerIP = DefaultContactEmailMaxPerIP
	}
	if in.IPWindow <= 0 {
		in.IPWindow = DefaultContactEmailIPWindow
	}
	if in.MaxPerRecipient <= 0 {
		in.MaxPerRecipient = DefaultContactEmailMaxPerRecipient
	}
	if in.RecipientWindow <= 0 {
		in.RecipientWindow = DefaultContactEmailRecipientWindow
	}
	if in.MaxPerDay <= 0 {
		in.MaxPerDay = DefaultContactEmailMaxPerDay
	}
	if in.Now.IsZero() {
		in.Now = time.Now().UTC()
	}
}

func (s *Store) getMemEmailBucketCount(key string) int {
	if s == nil {
		return 0
	}
	m := s.contactEmailMem()
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.buckets[key]
	if !ok {
		return 0
	}
	return b.count
}

// ReserveContactEmailSlotTx locks all 3 cap buckets in deterministic lexical order, evaluates
// all 3 caps BEFORE incrementing any counter, and atomically commits either pending + increments
// or skipped_cap with zero counter mutations in the same transaction.
func (s *Store) ReserveContactEmailSlotTx(ctx context.Context, in ReserveContactEmailInput) (ReserveContactEmailResult, error) {
	if s == nil {
		return ReserveContactEmailResult{}, errors.New("store is nil")
	}
	in.normalize()
	if strings.TrimSpace(in.SubmissionID) == "" || strings.TrimSpace(in.IPKey) == "" || strings.TrimSpace(in.RecipientKey) == "" || strings.TrimSpace(in.DayKey) == "" {
		return ReserveContactEmailResult{}, errors.New("submissionId, ipKey, recipientKey, and dayKey are required")
	}

	specsByKey := map[string]capBucketSpec{
		in.IPKey:        {key: in.IPKey, maxCount: in.MaxPerIP, window: in.IPWindow, errorCode: "cap_ip"},
		in.RecipientKey: {key: in.RecipientKey, maxCount: in.MaxPerRecipient, window: in.RecipientWindow, errorCode: "cap_rcpt"},
		in.DayKey:       {key: in.DayKey, maxCount: in.MaxPerDay, window: 24 * time.Hour, errorCode: "cap_day", isFixedDay: true},
	}
	priorityOrder := []string{in.IPKey, in.RecipientKey, in.DayKey}
	sortedKeys := []string{in.IPKey, in.RecipientKey, in.DayKey}
	sort.Strings(sortedKeys)

	if s.pool == nil {
		return s.reserveContactEmailSlotMem(in, specsByKey, priorityOrder, sortedKeys), nil
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ReserveContactEmailResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Ensure rows exist and acquire FOR UPDATE locks in deterministic lexical order.
	type lockedBucket struct {
		windowStart time.Time
		turnsUsed   int
		expired     bool
	}
	locked := make(map[string]lockedBucket, len(sortedKeys))
	for _, key := range sortedKeys {
		if _, err := tx.Exec(ctx,
			`INSERT INTO rate_limit_buckets (scope_key, window_start, turns_used, tokens_used)
			 VALUES ($1, $2, 0, 0)
			 ON CONFLICT (scope_key) DO NOTHING`,
			key, in.Now,
		); err != nil {
			return ReserveContactEmailResult{}, err
		}
	}
	for _, key := range sortedKeys {
		var ws time.Time
		var turns int
		if err := tx.QueryRow(ctx,
			`SELECT window_start, turns_used FROM rate_limit_buckets WHERE scope_key = $1 FOR UPDATE`,
			key,
		).Scan(&ws, &turns); err != nil {
			return ReserveContactEmailResult{}, err
		}
		spec := specsByKey[key]
		expired := !spec.isFixedDay && in.Now.Sub(ws) >= spec.window
		if expired {
			turns = 0
		}
		locked[key] = lockedBucket{windowStart: ws, turnsUsed: turns, expired: expired}
	}

	// Evaluate all 3 caps BEFORE executing any increment UPDATE.
	for _, key := range priorityOrder {
		spec := specsByKey[key]
		if locked[key].turnsUsed >= spec.maxCount {
			if _, err := tx.Exec(ctx,
				`INSERT INTO contact_email_deliveries
				 (submission_id, status, delivery_mode, attempt_count, idempotency_key, last_error_code, created_at, updated_at)
				 VALUES ($1::uuid, 'skipped_cap', 'none', 0, $2, $3, $4, $4)`,
				in.SubmissionID, in.IdempotencyKey, spec.errorCode, in.Now,
			); err != nil {
				return ReserveContactEmailResult{}, err
			}
			if err := tx.Commit(ctx); err != nil {
				return ReserveContactEmailResult{}, err
			}
			return ReserveContactEmailResult{
				Allowed:      false,
				Status:       ContactEmailStatusSkippedCap,
				CapErrorCode: spec.errorCode,
			}, nil
		}
	}

	// All 3 caps passed: increment all 3 buckets and insert pending delivery row atomically.
	for _, key := range sortedKeys {
		lb := locked[key]
		if lb.expired {
			_, err = tx.Exec(ctx,
				`UPDATE rate_limit_buckets SET window_start = $2, turns_used = 1 WHERE scope_key = $1`,
				key, in.Now,
			)
		} else {
			_, err = tx.Exec(ctx,
				`UPDATE rate_limit_buckets SET turns_used = turns_used + 1 WHERE scope_key = $1`,
				key,
			)
		}
		if err != nil {
			return ReserveContactEmailResult{}, err
		}
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO contact_email_deliveries
		 (submission_id, status, delivery_mode, attempt_count, idempotency_key, created_at, updated_at)
		 VALUES ($1::uuid, 'pending', 'pending', 0, $2, $3, $3)`,
		in.SubmissionID, in.IdempotencyKey, in.Now,
	); err != nil {
		return ReserveContactEmailResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ReserveContactEmailResult{}, err
	}
	return ReserveContactEmailResult{
		Allowed: true,
		Status:  ContactEmailStatusPending,
	}, nil
}

func (s *Store) reserveContactEmailSlotMem(
	in ReserveContactEmailInput,
	specsByKey map[string]capBucketSpec,
	priorityOrder, sortedKeys []string,
) ReserveContactEmailResult {
	m := s.contactEmailMem()
	m.mu.Lock()
	defer m.mu.Unlock()

	effective := make(map[string]int, len(sortedKeys))
	expired := make(map[string]bool, len(sortedKeys))
	for _, key := range sortedKeys {
		spec := specsByKey[key]
		b, ok := m.buckets[key]
		if !ok {
			effective[key] = 0
			expired[key] = true
			continue
		}
		if !spec.isFixedDay && in.Now.Sub(b.windowStart) >= spec.window {
			effective[key] = 0
			expired[key] = true
			continue
		}
		effective[key] = b.count
	}

	for _, key := range priorityOrder {
		spec := specsByKey[key]
		if effective[key] >= spec.maxCount {
			code := spec.errorCode
			m.deliveries[in.SubmissionID] = &ContactEmailDeliveryRecord{
				SubmissionID:      in.SubmissionID,
				Status:            ContactEmailStatusSkippedCap,
				DeliveryMode:      ContactEmailModeNone,
				AttemptCount:      0,
				IdempotencyKey:    in.IdempotencyKey,
				LastErrorCode:     &code,
				OwnerNotifyStatus: ContactEmailStatusPending,
				CreatedAt:         in.Now,
				UpdatedAt:         in.Now,
			}
			return ReserveContactEmailResult{
				Allowed:      false,
				Status:       ContactEmailStatusSkippedCap,
				CapErrorCode: spec.errorCode,
			}
		}
	}

	for _, key := range sortedKeys {
		if expired[key] {
			m.buckets[key] = &memEmailWindowBucket{windowStart: in.Now, count: 1}
		} else {
			m.buckets[key].count++
		}
	}
	m.deliveries[in.SubmissionID] = &ContactEmailDeliveryRecord{
		SubmissionID:      in.SubmissionID,
		Status:            ContactEmailStatusPending,
		DeliveryMode:      ContactEmailModePending,
		AttemptCount:      0,
		IdempotencyKey:    in.IdempotencyKey,
		OwnerNotifyStatus: ContactEmailStatusPending,
		CreatedAt:         in.Now,
		UpdatedAt:         in.Now,
	}
	return ReserveContactEmailResult{
		Allowed: true,
		Status:  ContactEmailStatusPending,
	}
}

// ConsumeContactEmailAICapTx atomically checks and increments the UTC-day AI generation cap (default 50/day).
func (s *Store) ConsumeContactEmailAICapTx(ctx context.Context, utcDay string, maxDaily int, now time.Time) (bool, error) {
	if s == nil {
		return false, errors.New("store is nil")
	}
	if maxDaily <= 0 {
		maxDaily = DefaultContactEmailMaxAIPerDay
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	key := "contact_email:ai_day:" + strings.TrimSpace(utcDay)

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

// ConsumeContactEmailAICap is a convenience wrapper defaulting to time.Now().UTC().
func (s *Store) ConsumeContactEmailAICap(ctx context.Context, utcDay string, maxDaily int) (bool, error) {
	return s.ConsumeContactEmailAICapTx(ctx, utcDay, maxDaily, time.Now().UTC())
}
