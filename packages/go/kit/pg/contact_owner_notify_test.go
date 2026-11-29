package pg

import (
	"context"
	"testing"
	"time"
)

func TestContactEmailCapDefaults(t *testing.T) {
	for _, tc := range []struct {
		name string
		got  int
		want int
	}{
		{"DefaultContactEmailMaxPerDay", DefaultContactEmailMaxPerDay, 45},
		{"DefaultContactEmailMaxOwnerPerDay", DefaultContactEmailMaxOwnerPerDay, 50},
	} {
		if tc.got != tc.want {
			t.Fatalf("expected %s=%d, got %d", tc.name, tc.want, tc.got)
		}
	}
}

func TestOwnerNotifyStateMachineAndOptimisticFencing(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	subID := "11111111-2222-4333-8444-555555555555"

	res, err := store.ReserveContactEmailSlotTx(ctx, ReserveContactEmailInput{
		SubmissionID:   subID,
		IdempotencyKey: "contact-thank-you/" + subID,
		IPKey:          "contact_email:ip:abc",
		RecipientKey:   "contact_email:rcpt:def",
		DayKey:         "contact_email:day:2026-11-29",
		Now:            now,
	})
	if err != nil || !res.Allowed {
		t.Fatalf("expected reserve allowed, got res=%+v err=%v", res, err)
	}

	claim1, err := store.ClaimContactOwnerNotifyTx(ctx, subID, now, 90*time.Second, 20*time.Hour, 6, 50)
	if err != nil || claim1.Outcome != ClaimClaimed || claim1.AttemptCount != 1 {
		t.Fatalf("expected claim1 claimed attempt 1, got %+v err=%v", claim1, err)
	}

	// Concurrent claim while lease is active must return ClaimLeaseActive.
	claimActive, err := store.ClaimContactOwnerNotifyTx(ctx, subID, now.Add(30*time.Second), 90*time.Second, 20*time.Hour, 6, 50)
	if err != nil || claimActive.Outcome != ClaimLeaseActive {
		t.Fatalf("expected ClaimLeaseActive, got %+v err=%v", claimActive, err)
	}

	// Release lease returns status to pending so retry can reclaim immediately.
	ok, err := store.ReleaseContactOwnerNotifyLeaseTx(ctx, subID, 1, "provider_503", now.Add(5*time.Second))
	if err != nil || !ok {
		t.Fatalf("expected release ok, got ok=%v err=%v", ok, err)
	}
	rec, found := store.GetContactEmailDeliveryForTest(subID)
	if !found || rec.OwnerNotifyStatus != ContactEmailStatusPending || rec.OwnerNotifyLeaseExpiresAt != nil {
		t.Fatalf("expected pending with nil lease after release, got %+v", rec)
	}

	// Attempt 2 reclaims without double-burning owner cap and completes; stale attempt 1 fence is rejected.
	claim2, err := store.ClaimContactOwnerNotifyTx(ctx, subID, now.Add(10*time.Second), 90*time.Second, 20*time.Hour, 6, 50)
	if err != nil || claim2.Outcome != ClaimClaimed || claim2.AttemptCount != 2 {
		t.Fatalf("expected claim2 attempt 2, got %+v err=%v", claim2, err)
	}
	if got := store.GetContactEmailBucketCountForTest("contact_email:owner_day:2026-11-29"); got != 1 {
		t.Fatalf("expected owner cap bucket to stay 1 on attempt 2 reclaim, got %d", got)
	}
	staleOK, err := store.CompleteContactOwnerNotifyTx(ctx, subID, 1, "msg-stale", now.Add(12*time.Second))
	if err != nil || staleOK {
		t.Fatalf("expected stale attempt 1 completion rejected, got ok=%v err=%v", staleOK, err)
	}
	ok, err = store.CompleteContactOwnerNotifyTx(ctx, subID, 2, "msg-owner-1", now.Add(12*time.Second))
	if err != nil || !ok {
		t.Fatalf("expected attempt 2 completion ok, got ok=%v err=%v", ok, err)
	}

	// Replay after terminal returns ClaimAlreadyTerminal.
	claimDone, err := store.ClaimContactOwnerNotifyTx(ctx, subID, now.Add(20*time.Second), 90*time.Second, 20*time.Hour, 6, 50)
	if err != nil || claimDone.Outcome != ClaimAlreadyTerminal {
		t.Fatalf("expected ClaimAlreadyTerminal, got %+v err=%v", claimDone, err)
	}
}

func TestClaimContactOwnerNotifyEnforcesAtomicDailyCap(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

	store.SeedContactEmailBucketForTest("contact_email:owner_day:2026-11-29", 49, now)

	sub50 := "11111111-2222-4333-8444-555555555050"
	_, _ = store.ReserveContactEmailSlotTx(ctx, ReserveContactEmailInput{
		SubmissionID:   sub50,
		IdempotencyKey: "contact-thank-you/" + sub50,
		IPKey:          "contact_email:ip:c50",
		RecipientKey:   "contact_email:rcpt:c50",
		DayKey:         "contact_email:day:2026-11-29",
		Now:            now,
	})
	claim50, err := store.ClaimContactOwnerNotifyTx(ctx, sub50, now, 90*time.Second, 20*time.Hour, 6, 0)
	if err != nil || claim50.Outcome != ClaimClaimed || claim50.AttemptCount != 1 {
		t.Fatalf("expected 50th owner claim allowed, got %+v err=%v", claim50, err)
	}

	sub51 := "11111111-2222-4333-8444-555555555051"
	_, _ = store.ReserveContactEmailSlotTx(ctx, ReserveContactEmailInput{
		SubmissionID:   sub51,
		IdempotencyKey: "contact-thank-you/" + sub51,
		IPKey:          "contact_email:ip:c51",
		RecipientKey:   "contact_email:rcpt:c51",
		DayKey:         "contact_email:day:2026-11-29",
		Now:            now,
	})
	claim51, err := store.ClaimContactOwnerNotifyTx(ctx, sub51, now, 90*time.Second, 20*time.Hour, 6, 0)
	if err != nil || claim51.Outcome != ClaimOwnerCapExceeded {
		t.Fatalf("expected 51st owner claim denied with ClaimOwnerCapExceeded, got %+v err=%v", claim51, err)
	}
	rec51, _ := store.GetContactEmailDeliveryForTest(sub51)
	if rec51.OwnerNotifyStatus != ContactEmailStatusSkippedCap || rec51.OwnerNotifyAttemptCount != 0 || rec51.OwnerNotifyLastErrorCode == nil || *rec51.OwnerNotifyLastErrorCode != "cap_owner_day" {
		t.Fatalf("expected skipped_cap/cap_owner_day with attempt_count=0, got %+v", rec51)
	}
	if got := store.GetContactEmailBucketCountForTest("contact_email:owner_day:2026-11-29"); got != 50 {
		t.Fatalf("expected bucket count 50, got %d", got)
	}
}

func TestMarkContactEmailEnqueueFailedPreservesVisitorSkippedCap(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

	for i := 0; i < 3; i++ {
		_, err := store.ReserveContactEmailSlotTx(ctx, ReserveContactEmailInput{
			SubmissionID:   "00000000-0000-4000-8000-00000000000" + string(rune('1'+i)),
			IdempotencyKey: "contact-thank-you/sub-" + string(rune('1'+i)),
			IPKey:          "contact_email:ip:same",
			RecipientKey:   "contact_email:rcpt:r" + string(rune('1'+i)),
			DayKey:         "contact_email:day:2026-11-29",
			Now:            now,
		})
		if err != nil {
			t.Fatalf("reserve %d error: %v", i, err)
		}
	}

	cappedSubID := "00000000-0000-4000-8000-000000000004"
	res, err := store.ReserveContactEmailSlotTx(ctx, ReserveContactEmailInput{
		SubmissionID:   cappedSubID,
		IdempotencyKey: "contact-thank-you/" + cappedSubID,
		IPKey:          "contact_email:ip:same",
		RecipientKey:   "contact_email:rcpt:r4",
		DayKey:         "contact_email:day:2026-11-29",
		Now:            now,
	})
	if err != nil || res.Allowed || res.CapErrorCode != "cap_ip" {
		t.Fatalf("expected cap_ip suppression, got %+v err=%v", res, err)
	}

	updated, err := store.MarkContactEmailEnqueueFailedTx(ctx, cappedSubID, now.Add(time.Second))
	if err != nil || !updated {
		t.Fatalf("expected MarkContactEmailEnqueueFailedTx updated=true, got %v err=%v", updated, err)
	}
	rec, found := store.GetContactEmailDeliveryForTest(cappedSubID)
	if !found {
		t.Fatalf("missing delivery record")
	}
	if rec.Status != ContactEmailStatusSkippedCap || rec.LastErrorCode == nil || *rec.LastErrorCode != "cap_ip" {
		t.Fatalf("expected visitor status=skipped_cap/cap_ip preserved, got status=%s err=%v", rec.Status, rec.LastErrorCode)
	}
	if rec.OwnerNotifyStatus != ContactEmailStatusFailed || rec.OwnerNotifyLastErrorCode == nil || *rec.OwnerNotifyLastErrorCode != "enqueue_failed" {
		t.Fatalf("expected owner status=failed/enqueue_failed, got status=%s err=%v", rec.OwnerNotifyStatus, rec.OwnerNotifyLastErrorCode)
	}
}
