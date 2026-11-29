package pg

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/AndrewK4758/aklapper/packages/go/kit/contracts"
)

func TestContactEmailMemoryCapReservationAndWorkerLifecycle(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	now := time.Date(2026, 11, 28, 17, 0, 0, 0, time.UTC)

	sub1 := contracts.NewUUIDv4()
	sub2 := contracts.NewUUIDv4()
	sub3 := contracts.NewUUIDv4()

	// First two sends to same recipient succeed.
	for i, sid := range []string{sub1, sub2} {
		res, err := store.ReserveContactEmailSlotTx(ctx, ReserveContactEmailInput{
			SubmissionID:   sid,
			IdempotencyKey: "contact-thank-you/" + sid,
			IPKey:          "contact_email:ip:ip1",
			RecipientKey:   "contact_email:rcpt:victim",
			DayKey:         "contact_email:day:2026-11-28",
			Now:            now,
		})
		if err != nil || !res.Allowed || res.Status != ContactEmailStatusPending {
			t.Fatalf("attempt %d expected allowed pending, got res=%+v err=%v", i+1, res, err)
		}
	}

	// Third send to same recipient from a fresh IP hits cap_rcpt without incrementing ip2 or day.
	res3, err := store.ReserveContactEmailSlotTx(ctx, ReserveContactEmailInput{
		SubmissionID:   sub3,
		IdempotencyKey: "contact-thank-you/" + sub3,
		IPKey:          "contact_email:ip:ip2",
		RecipientKey:   "contact_email:rcpt:victim",
		DayKey:         "contact_email:day:2026-11-28",
		Now:            now,
	})
	if err != nil {
		t.Fatalf("ReserveContactEmailSlotTx failed: %v", err)
	}
	if res3.Allowed || res3.Status != ContactEmailStatusSkippedCap || res3.CapErrorCode != "cap_rcpt" {
		t.Fatalf("expected skipped_cap cap_rcpt, got %+v", res3)
	}
	if got := store.getMemEmailBucketCount("contact_email:ip:ip2"); got != 0 {
		t.Fatalf("expected untouched ip2 bucket=0, got %d", got)
	}
	if got := store.getMemEmailBucketCount("contact_email:day:2026-11-28"); got != 2 {
		t.Fatalf("expected untouched day bucket=2, got %d", got)
	}

	// Guarded MarkContactEmailEnqueueFailedTx affects 1 row when pending, 0 once transitioned.
	ok, err := store.MarkContactEmailEnqueueFailedTx(ctx, sub2, now)
	if err != nil || !ok {
		t.Fatalf("expected pending enqueue_failed update=true, got ok=%v err=%v", ok, err)
	}
	ok2, err := store.MarkContactEmailEnqueueFailedTx(ctx, sub2, now)
	if err != nil || ok2 {
		t.Fatalf("expected second enqueue_failed update=false, got ok=%v err=%v", ok2, err)
	}

	// Worker claim -> persist draft -> release lease on 503 -> reclaim retains draft -> complete wipes draft.
	claim1, err := store.ClaimContactEmailDeliveryTx(ctx, sub1, now, 60*time.Second, 20*time.Hour, 6)
	if err != nil || claim1.Outcome != ClaimClaimed || claim1.AttemptCount != 1 {
		t.Fatalf("expected claim1 attempt=1, got %+v err=%v", claim1, err)
	}
	// Active lease blocks concurrent claim.
	claimBusy, err := store.ClaimContactEmailDeliveryTx(ctx, sub1, now.Add(10*time.Second), 60*time.Second, 20*time.Hour, 6)
	if err != nil || claimBusy.Outcome != ClaimLeaseActive {
		t.Fatalf("expected ClaimLeaseActive, got %+v err=%v", claimBusy, err)
	}
	// Persist draft fenced by attempt 1.
	persisted, err := store.PersistContactEmailDraftTx(ctx, sub1, 1, ContactEmailModeAI, "Thanks Ada", []string{"P1.", "P2."}, now.Add(60*time.Second), now)
	if err != nil || !persisted {
		t.Fatalf("PersistContactEmailDraftTx failed: ok=%v err=%v", persisted, err)
	}
	// Release lease (simulating transient 503) clears lease_expires_at while retaining status='sending' + draft.
	released, err := store.ReleaseContactEmailLeaseTx(ctx, sub1, 1, "resend_concurrent_idempotent_requests", now.Add(5*time.Second))
	if err != nil || !released {
		t.Fatalf("ReleaseContactEmailLeaseTx failed: ok=%v err=%v", released, err)
	}
	// Immediate retry reclaims with attempt=2 and persisted draft intact.
	claim2, err := store.ClaimContactEmailDeliveryTx(ctx, sub1, now.Add(15*time.Second), 60*time.Second, 20*time.Hour, 6)
	if err != nil || claim2.Outcome != ClaimClaimed || claim2.AttemptCount != 2 || !claim2.HasPersistedDraft || claim2.DraftSubject != "Thanks Ada" {
		t.Fatalf("expected reclaim with persisted draft, got %+v err=%v", claim2, err)
	}
	// Stale worker attempt 1 cannot overwrite attempt 2.
	staleOK, err := store.CompleteContactEmailDeliveryTx(ctx, sub1, 1, ContactEmailStatusSent, ContactEmailModeAI, "re_stale", now.Add(20*time.Second))
	if err != nil || staleOK {
		t.Fatalf("expected stale attempt 1 fenced out, got ok=%v err=%v", staleOK, err)
	}
	// Attempt 2 completes and wipes draft columns to nil.
	doneOK, err := store.CompleteContactEmailDeliveryTx(ctx, sub1, 2, ContactEmailStatusSent, ContactEmailModeAI, "re_msg_2", now.Add(20*time.Second))
	if err != nil || !doneOK {
		t.Fatalf("CompleteContactEmailDeliveryTx failed: ok=%v err=%v", doneOK, err)
	}
	rec, found := store.GetContactEmailDeliveryForTest(sub1)
	if !found || rec.Status != ContactEmailStatusSent || rec.DraftSubject != nil || len(rec.DraftParagraphs) != 0 {
		t.Fatalf("expected terminal sent with wiped draft, got found=%v rec=%+v", found, rec)
	}

	// Retry horizon >20h fails terminally.
	subOld := contracts.NewUUIDv4()
	_, _ = store.ReserveContactEmailSlotTx(ctx, ReserveContactEmailInput{
		SubmissionID: subOld, IdempotencyKey: "contact-thank-you/" + subOld,
		IPKey: "contact_email:ip:old", RecipientKey: "contact_email:rcpt:old", DayKey: "contact_email:day:2026-11-27",
		Now: now.Add(-21 * time.Hour),
	})
	claimOld, err := store.ClaimContactEmailDeliveryTx(ctx, subOld, now, 60*time.Second, 20*time.Hour, 6)
	if err != nil || claimOld.Outcome != ClaimRetryHorizonExpired {
		t.Fatalf("expected ClaimRetryHorizonExpired, got %+v err=%v", claimOld, err)
	}

	// Daily AI cap enforces 50/day ceiling.
	for i := 0; i < 50; i++ {
		allowed, err := store.ConsumeContactEmailAICapTx(ctx, "2026-11-28", 50, now)
		if err != nil || !allowed {
			t.Fatalf("AI cap call %d should succeed, got allowed=%v err=%v", i+1, allowed, err)
		}
	}
	allowed51, err := store.ConsumeContactEmailAICapTx(ctx, "2026-11-28", 50, now)
	if err != nil || allowed51 {
		t.Fatalf("AI cap call 51 should be denied, got allowed=%v err=%v", allowed51, err)
	}
}

func TestContactEmailLivePG19ConcurrencyCascadeAndTurns(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping live PG19 contact email integration test")
	}
	ctx := context.Background()
	store, err := Open(ctx, Config{DatabaseURL: dsn, MaxConns: 4})
	if err != nil {
		t.Fatalf("Open live PG19 failed: %v", err)
	}
	defer store.Close()

	now := time.Now().UTC()
	runTag := contracts.NewUUIDv4()[:8]
	ipKey := "contact_email:ip:test-" + runTag
	rcptA := "contact_email:rcpt:a-" + runTag
	rcptB := "contact_email:rcpt:b-" + runTag
	dayKey := "contact_email:day:test-" + runTag

	defer func() {
		_, _ = store.pool.Exec(ctx, `DELETE FROM rate_limit_buckets WHERE scope_key = ANY($1)`, []string{ipKey, rcptA, rcptB, dayKey})
	}()

	// Pre-seed IP at 2/3 and day at 10/80.
	_, err = store.pool.Exec(ctx,
		`INSERT INTO rate_limit_buckets (scope_key, window_start, turns_used, tokens_used) VALUES ($1, $2, 2, 0), ($3, $2, 10, 0)`,
		ipKey, now, dayKey,
	)
	if err != nil {
		t.Fatalf("seed buckets: %v", err)
	}

	insertSub := func(email string) string {
		rec, _, err := store.InsertContactSubmissionNoReturning(ctx, ContactSubmissionInsertInput{
			Name:    "Test Visitor",
			Email:   email,
			Message: "Testing concurrent contact email cap reservation in PG19.",
		})
		if err != nil {
			t.Fatalf("insert contact_submission: %v", err)
		}
		return rec.ID
	}
	subA := insertSub("a-" + runTag + "@example.com")
	subB := insertSub("b-" + runTag + "@example.com")
	defer func() {
		_, _ = store.pool.Exec(ctx, `DELETE FROM contact_submissions WHERE id = ANY($1::uuid[])`, []string{subA, subB})
	}()

	var wg sync.WaitGroup
	results := make([]ReserveContactEmailResult, 2)
	errs := make([]error, 2)
	inputs := []ReserveContactEmailInput{
		{SubmissionID: subA, IdempotencyKey: "contact-thank-you/" + subA, IPKey: ipKey, RecipientKey: rcptA, DayKey: dayKey, Now: now},
		{SubmissionID: subB, IdempotencyKey: "contact-thank-you/" + subB, IPKey: ipKey, RecipientKey: rcptB, DayKey: dayKey, Now: now},
	}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = store.ReserveContactEmailSlotTx(ctx, inputs[idx])
		}(i)
	}
	wg.Wait()

	allowedCount := 0
	capIPCount := 0
	var winnerSub string
	for i := 0; i < 2; i++ {
		if errs[i] != nil {
			t.Fatalf("goroutine %d err: %v", i, errs[i])
		}
		if results[i].Allowed {
			allowedCount++
			winnerSub = inputs[i].SubmissionID
		} else if results[i].CapErrorCode == "cap_ip" {
			capIPCount++
		}
	}
	if allowedCount != 1 || capIPCount != 1 {
		t.Fatalf("expected 1 allowed + 1 cap_ip, got allowed=%d cap_ip=%d results=%+v", allowedCount, capIPCount, results)
	}

	var ipTurns, dayTurns int
	if err := store.pool.QueryRow(ctx, `SELECT turns_used FROM rate_limit_buckets WHERE scope_key = $1`, ipKey).Scan(&ipTurns); err != nil {
		t.Fatalf("query ip bucket: %v", err)
	}
	if err := store.pool.QueryRow(ctx, `SELECT turns_used FROM rate_limit_buckets WHERE scope_key = $1`, dayKey).Scan(&dayTurns); err != nil {
		t.Fatalf("query day bucket: %v", err)
	}
	if ipTurns != 3 || dayTurns != 11 {
		t.Fatalf("expected coupled tuple ip=3 day=11, got ip=%d day=%d", ipTurns, dayTurns)
	}

	// Verify LoadContactSubmissionForEmail and ON DELETE CASCADE mid-flight detection.
	loaded, found, err := store.LoadContactSubmissionForEmail(ctx, winnerSub)
	if err != nil || !found || loaded.ID != winnerSub {
		t.Fatalf("LoadContactSubmissionForEmail failed: found=%v loaded=%+v err=%v", found, loaded, err)
	}
	claim, err := store.ClaimContactEmailDeliveryTx(ctx, winnerSub, now, 60*time.Second, 20*time.Hour, 6)
	if err != nil || claim.Outcome != ClaimClaimed || claim.AttemptCount != 1 {
		t.Fatalf("claim winner failed: %+v err=%v", claim, err)
	}
	// Admin deletes submission triggering ON DELETE CASCADE.
	if _, err := store.pool.Exec(ctx, `DELETE FROM contact_submissions WHERE id = $1::uuid`, winnerSub); err != nil {
		t.Fatalf("delete contact_submissions: %v", err)
	}
	// Post-synthesis PersistContactEmailDraftTx detects missing row (returns false, nil).
	persisted, err := store.PersistContactEmailDraftTx(ctx, winnerSub, 1, ContactEmailModeAI, "Hi", []string{"P1.", "P2."}, now.Add(60*time.Second), now)
	if err != nil || persisted {
		t.Fatalf("expected PersistContactEmailDraftTx=false after ON DELETE CASCADE, got persisted=%v err=%v", persisted, err)
	}

	// Verify ListRecentCompletedSessionTurns returns only completed turns within 24h.
	guestSession := "guest-email-turns-" + runTag
	att1 := contracts.NewUUIDv4()
	att2 := contracts.NewUUIDv4()
	attFail := contracts.NewUUIDv4()
	attOld := contracts.NewUUIDv4()
	defer func() {
		_, _ = store.pool.Exec(ctx, `DELETE FROM ask_turns WHERE session_id = $1`, guestSession)
	}()
	_, err = store.pool.Exec(ctx,
		`INSERT INTO ask_turns (attempt_id, session_id, role, mode, prompt_hash, prompt_text, status, result_json, correlation_id, created_at, updated_at, lease_expires_at, expires_at)
		 VALUES
		   ($1, $5, 'guest', 'ask', 'h1', 'First question', 'completed', '{"answer":"First answer"}'::jsonb, 'corr-1', $6, $6, $6, $6),
		   ($2, $5, 'guest', 'ask', 'h2', 'Second question', 'completed', '{"answer":"Second answer"}'::jsonb, 'corr-2', $7, $7, $7, $7),
		   ($3, $5, 'guest', 'ask', 'h3', 'Failed question', 'failed', NULL, 'corr-3', $7, $7, $7, $7),
		   ($4, $5, 'guest', 'ask', 'h4', 'Old question', 'completed', '{"answer":"Old answer"}'::jsonb, 'corr-4', $8, $8, $8, $8)`,
		att1, att2, attFail, attOld, guestSession,
		now.Add(-2*time.Hour), now.Add(-1*time.Hour), now.Add(-30*time.Hour),
	)
	if err != nil {
		t.Fatalf("seed ask_turns: %v", err)
	}
	turns, err := store.ListRecentCompletedSessionTurns(ctx, guestSession, 24*time.Hour, 3)
	if err != nil {
		t.Fatalf("ListRecentCompletedSessionTurns failed: %v", err)
	}
	if len(turns) != 2 || turns[0].PromptText != "First question" || turns[0].AnswerText != "First answer" || turns[1].PromptText != "Second question" {
		t.Fatalf("expected 2 recent completed turns in chronological order, got %+v", turns)
	}
}

func TestStaleWorkerCannotResurrectTerminalFailedDelivery(t *testing.T) {
	cases := []struct {
		name           string
		maxAttempts    int
		secondClaimOff time.Duration
		wantOutcome    ClaimContactEmailOutcome
		wantErrCode    string
	}{
		{
			name:           "max_attempts_exceeded",
			maxAttempts:    1,
			secondClaimOff: 2 * time.Minute,
			wantOutcome:    ClaimMaxAttemptsExceeded,
			wantErrCode:    "max_attempts_exceeded",
		},
		{
			name:           "retry_horizon_expired",
			maxAttempts:    6,
			secondClaimOff: 21 * time.Hour,
			wantOutcome:    ClaimRetryHorizonExpired,
			wantErrCode:    "retry_horizon_expired",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &Store{}
			now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
			subID := contracts.NewUUIDv4()
			res, err := store.ReserveContactEmailSlotTx(context.Background(), ReserveContactEmailInput{
				SubmissionID:   subID,
				IdempotencyKey: "contact-thank-you/" + subID,
				IPKey:          "contact_email:ip:stale-test",
				RecipientKey:   "contact_email:rcpt:stale-test",
				DayKey:         "contact_email:day:2026-11-28",
				Now:            now,
			})
			if err != nil || !res.Allowed {
				t.Fatalf("reserve failed: res=%+v err=%v", res, err)
			}

			// Worker 1 claims attempt 1 and stalls.
			claim1, err := store.ClaimContactEmailDeliveryTx(context.Background(), subID, now, 60*time.Second, 20*time.Hour, tc.maxAttempts)
			if err != nil || claim1.Outcome != ClaimClaimed || claim1.AttemptCount != 1 {
				t.Fatalf("worker 1 claim failed: %+v err=%v", claim1, err)
			}

			// Worker 2 transitions row to terminal failed without incrementing attempt_count.
			later := now.Add(tc.secondClaimOff)
			claim2, err := store.ClaimContactEmailDeliveryTx(context.Background(), subID, later, 60*time.Second, 20*time.Hour, tc.maxAttempts)
			if err != nil || claim2.Outcome != tc.wantOutcome {
				t.Fatalf("worker 2 expected %s, got %+v err=%v", tc.wantOutcome, claim2, err)
			}

			// Worker 1 resumes with stale attempt_count=1: all fenced mutations must fail closed.
			if ok, err := store.PersistContactEmailDraftTx(context.Background(), subID, 1, ContactEmailModeAI, "Hi", []string{"P1.", "P2."}, later.Add(60*time.Second), later); err != nil || ok {
				t.Fatalf("PersistContactEmailDraftTx resurrected terminal failed row: ok=%v err=%v", ok, err)
			}
			if ok, err := store.ReleaseContactEmailLeaseTx(context.Background(), subID, 1, "transient", later); err != nil || ok {
				t.Fatalf("ReleaseContactEmailLeaseTx mutated terminal failed row: ok=%v err=%v", ok, err)
			}
			if ok, err := store.CompleteContactEmailDeliveryTx(context.Background(), subID, 1, ContactEmailStatusSent, ContactEmailModeAI, "re_123", later); err != nil || ok {
				t.Fatalf("CompleteContactEmailDeliveryTx resurrected terminal failed row: ok=%v err=%v", ok, err)
			}
			if ok, err := store.MarkContactEmailFailedTx(context.Background(), subID, 1, "other_err", later); err != nil || ok {
				t.Fatalf("MarkContactEmailFailedTx overwrote terminal failed row: ok=%v err=%v", ok, err)
			}
			if ok, err := store.MarkContactEmailSkippedUnconfiguredTx(context.Background(), subID, 1, later); err != nil || ok {
				t.Fatalf("MarkContactEmailSkippedUnconfiguredTx mutated terminal failed row: ok=%v err=%v", ok, err)
			}

			rec, found := store.GetContactEmailDeliveryForTest(subID)
			if !found || rec.Status != ContactEmailStatusFailed || rec.LastErrorCode == nil || *rec.LastErrorCode != tc.wantErrCode {
				t.Fatalf("expected terminal failed (%s) preserved, got %+v", tc.wantErrCode, rec)
			}
		})
	}
}
