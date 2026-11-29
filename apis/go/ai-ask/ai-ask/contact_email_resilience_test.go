package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AndrewK4758/aklapper/packages/go/kit/contracts"
	"github.com/AndrewK4758/aklapper/packages/go/kit/mail"
	"github.com/AndrewK4758/aklapper/packages/go/kit/pg"
)

func TestContactEmailWorkerResend409IdempotencyAndSIGTERM(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	t.Run("transient 409 clears lease and retry reuses persisted draft without second LLM call", func(t *testing.T) {
		store := pg.NewMemoryStore()
		var attempt atomic.Int32
		sender := &stubMailSender{
			sendFn: func(_ context.Context, _ mail.Message) (mail.SendResult, error) {
				if attempt.Add(1) == 1 {
					return mail.SendResult{}, &mail.SendError{
						Err: mail.ErrTransient, StatusCode: 409, Code: "resend_concurrent_idempotent",
					}
				}
				return mail.SendResult{ProviderMessageID: "re_msg_retry_ok"}, nil
			},
		}
		llmStub := &stubStructuredLLM{text: `{"subject":"Thanks for connecting","paragraphs":["Thank you for writing about platform engineering.","I will review your message and respond soon."]}`}
		subID := contracts.NewUUIDv4()
		seedPendingDelivery(t, store, subID, "Grace", "grace@example.com", "Platform engineering inquiry.", nil, now)

		deps := contactEmailDeps{
			store: store, provider: llmStub, mailSender: sender,
			fromAddress: mail.DefaultFromAddress, replyToAddress: "andrew@andrew-k.us",
			maxDailyAI: 50, nowFn: func() time.Time { return now },
		}

		// Attempt 1: transient 409 -> 503, lease cleared, draft preserved.
		if code := deps.processContactThankYou(context.Background(), subID, "c1"); code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 on transient 409, got %d", code)
		}
		rec1, _ := store.GetContactEmailDeliveryForTest(subID)
		if rec1.Status != pg.ContactEmailStatusSending || rec1.LeaseExpiresAt != nil || rec1.DraftSubject == nil {
			t.Fatalf("expected sending with cleared lease and persisted draft, got %+v", rec1)
		}

		// Attempt 2: reclaims immediately, skips LLM, sends byte-identical payload, commits sent + wipes draft.
		if code := deps.processContactThankYou(context.Background(), subID, "c2"); code != http.StatusOK {
			t.Fatalf("expected 200 on retry, got %d", code)
		}
		if llmStub.callCount() != 1 {
			t.Fatalf("expected exactly 1 LLM call across retry, got %d", llmStub.callCount())
		}
		var visitorMsgs []mail.Message
		for _, m := range sender.sent {
			if strings.HasPrefix(m.IdempotencyKey, "contact-thank-you/") {
				visitorMsgs = append(visitorMsgs, m)
			}
		}
		if len(visitorMsgs) != 2 || visitorMsgs[0].IdempotencyKey != visitorMsgs[1].IdempotencyKey || visitorMsgs[0].TextBody != visitorMsgs[1].TextBody {
			t.Fatal("expected byte-identical payload and idempotency key on retry")
		}
		rec2, _ := store.GetContactEmailDeliveryForTest(subID)
		if rec2.Status != pg.ContactEmailStatusSent || rec2.DraftSubject != nil {
			t.Fatalf("expected sent with wiped draft, got %+v", rec2)
		}
	})

	t.Run("permanent 409 commits failed and wipes draft", func(t *testing.T) {
		store := pg.NewMemoryStore()
		sender := &stubMailSender{
			sendFn: func(_ context.Context, _ mail.Message) (mail.SendResult, error) {
				return mail.SendResult{}, &mail.SendError{
					Err: mail.ErrPermanent, StatusCode: 409, Code: "resend_invalid_idempotent_request",
				}
			},
		}
		llmStub := &stubStructuredLLM{text: `{"subject":"Thanks","paragraphs":["Appreciate your note.","Will reply soon."]}`}
		subID := contracts.NewUUIDv4()
		seedPendingDelivery(t, store, subID, "Ada", "ada@example.com", "Inquiry.", nil, now)

		deps := contactEmailDeps{
			store: store, provider: llmStub, mailSender: sender,
			fromAddress: mail.DefaultFromAddress, replyToAddress: "andrew@andrew-k.us",
			maxDailyAI: 50, nowFn: func() time.Time { return now },
		}
		if code := deps.processContactThankYou(context.Background(), subID, "c-perm"); code != http.StatusOK {
			t.Fatalf("expected 200 on permanent 409, got %d", code)
		}
		rec, _ := store.GetContactEmailDeliveryForTest(subID)
		if rec.Status != pg.ContactEmailStatusFailed || rec.DraftSubject != nil {
			t.Fatalf("expected failed with wiped draft, got %+v", rec)
		}
	})

	t.Run("SIGTERM cancelled request context still commits terminal sent via WithoutCancel", func(t *testing.T) {
		store := pg.NewMemoryStore()
		ctx, cancel := context.WithCancel(context.Background())
		sender := &stubMailSender{
			sendFn: func(_ context.Context, _ mail.Message) (mail.SendResult, error) {
				cancel()
				return mail.SendResult{ProviderMessageID: "re_msg_sigterm"}, nil
			},
		}
		llmStub := &stubStructuredLLM{text: `{"subject":"Thanks","paragraphs":["Appreciate your message.","Will follow up soon."]}`}
		subID := contracts.NewUUIDv4()
		seedPendingDelivery(t, store, subID, "Grace", "grace@example.com", "SIGTERM commit test.", nil, now)

		deps := contactEmailDeps{
			store: store, provider: llmStub, mailSender: sender,
			fromAddress: mail.DefaultFromAddress, replyToAddress: "andrew@andrew-k.us",
			maxDailyAI: 50, nowFn: func() time.Time { return now },
		}
		if code := deps.processContactThankYou(ctx, subID, "c-sigterm"); code != http.StatusOK {
			t.Fatalf("expected 200 even after SIGTERM cancel, got %d", code)
		}
		rec, _ := store.GetContactEmailDeliveryForTest(subID)
		if rec.Status != pg.ContactEmailStatusSent || rec.DraftSubject != nil || rec.ProviderMessageID == nil || *rec.ProviderMessageID != "re_msg_sigterm" {
			t.Fatalf("expected committed sent + wiped draft after SIGTERM, got %+v", rec)
		}
	})

	t.Run("retry horizon past 20h fails terminally without dialing Resend", func(t *testing.T) {
		store := pg.NewMemoryStore()
		sender := &stubMailSender{}
		subID := contracts.NewUUIDv4()
		seedPendingDelivery(t, store, subID, "Grace", "grace@example.com", "Old submission.", nil, now.Add(-21*time.Hour))

		deps := contactEmailDeps{
			store: store, mailSender: sender,
			fromAddress: mail.DefaultFromAddress, replyToAddress: "andrew@andrew-k.us",
			nowFn: func() time.Time { return now },
		}
		if code := deps.processContactThankYou(context.Background(), subID, "c-21h"); code != http.StatusOK || sender.count() != 0 {
			t.Fatalf("expected 200 + 0 sends past 20h horizon, got code=%d sends=%d", code, sender.count())
		}
		rec, _ := store.GetContactEmailDeliveryForTest(subID)
		if rec.Status != pg.ContactEmailStatusFailed || rec.LastErrorCode == nil || *rec.LastErrorCode != "retry_horizon_expired" {
			t.Fatalf("expected failed/retry_horizon_expired, got %+v", rec)
		}
	})

	t.Run("stale lease worker fenced by attempt_count affects 0 rows", func(t *testing.T) {
		store := pg.NewMemoryStore()
		subID := contracts.NewUUIDv4()
		seedPendingDelivery(t, store, subID, "Grace", "grace@example.com", "Stale lease fencing test.", nil, now)

		claim1, err := store.ClaimContactEmailDeliveryTx(context.Background(), subID, now, 30*time.Second, 20*time.Hour, 6)
		if err != nil || claim1.Outcome != pg.ClaimClaimed || claim1.AttemptCount != 1 {
			t.Fatalf("claim1 failed: %+v err=%v", claim1, err)
		}

		// Lease expires; worker 2 claims attempt 2 and completes delivery.
		afterExpiry := now.Add(45 * time.Second)
		claim2, err := store.ClaimContactEmailDeliveryTx(context.Background(), subID, afterExpiry, 30*time.Second, 20*time.Hour, 6)
		if err != nil || claim2.Outcome != pg.ClaimClaimed || claim2.AttemptCount != 2 {
			t.Fatalf("claim2 failed: %+v err=%v", claim2, err)
		}
		ok, err := store.CompleteContactEmailDeliveryTx(context.Background(), subID, claim2.AttemptCount, pg.ContactEmailStatusSent, pg.ContactEmailModeAI, "re_msg_2", afterExpiry)
		if err != nil || !ok {
			t.Fatalf("worker 2 complete failed: ok=%v err=%v", ok, err)
		}

		// Stale worker 1 fenced writes must all affect 0 rows.
		if persisted, _ := store.PersistContactEmailDraftTx(context.Background(), subID, claim1.AttemptCount, pg.ContactEmailModeAI, "stale", []string{"stale"}, afterExpiry.Add(time.Minute), afterExpiry); persisted {
			t.Fatal("stale worker 1 PersistContactEmailDraftTx should affect 0 rows")
		}
		if completed, _ := store.CompleteContactEmailDeliveryTx(context.Background(), subID, claim1.AttemptCount, pg.ContactEmailStatusSent, pg.ContactEmailModeAI, "re_msg_1", afterExpiry); completed {
			t.Fatal("stale worker 1 CompleteContactEmailDeliveryTx should affect 0 rows")
		}
		if failed, _ := store.MarkContactEmailFailedTx(context.Background(), subID, claim1.AttemptCount, "stale_err", afterExpiry); failed {
			t.Fatal("stale worker 1 MarkContactEmailFailedTx should affect 0 rows")
		}

		rec, _ := store.GetContactEmailDeliveryForTest(subID)
		if rec.Status != pg.ContactEmailStatusSent || rec.AttemptCount != 2 || rec.ProviderMessageID == nil || *rec.ProviderMessageID != "re_msg_2" || rec.DraftSubject != nil {
			t.Fatalf("expected worker 2 coupled tuple preserved, got %+v", rec)
		}
	})

	t.Run("missing submission aborts cleanly with 200 and zero Resend dials", func(t *testing.T) {
		store := pg.NewMemoryStore()
		sender := &stubMailSender{}
		subID := contracts.NewUUIDv4()
		// Reserve delivery row without seeding contact_submissions (simulates admin ON DELETE CASCADE).
		_, _ = store.ReserveContactEmailSlotTx(context.Background(), pg.ReserveContactEmailInput{
			SubmissionID: subID, IdempotencyKey: "contact-thank-you/" + subID,
			IPKey: "contact_email:ip:del", RecipientKey: "contact_email:rcpt:del", DayKey: "contact_email:day:2026-11-28",
			MaxPerIP: 10, IPWindow: time.Hour, MaxPerRecipient: 10, RecipientWindow: 24 * time.Hour, MaxPerDay: 80, Now: now,
		})
		deps := contactEmailDeps{
			store: store, mailSender: sender,
			fromAddress: mail.DefaultFromAddress, replyToAddress: "andrew@andrew-k.us",
			nowFn: func() time.Time { return now },
		}
		if code := deps.processContactThankYou(context.Background(), subID, "c-del"); code != http.StatusOK || sender.count() != 0 {
			t.Fatalf("expected 200 + 0 sends on deleted submission, got code=%d sends=%d", code, sender.count())
		}
	})

	t.Run("LLM error falls back to deterministic template", func(t *testing.T) {
		store := pg.NewMemoryStore()
		sender := &stubMailSender{}
		llmStub := &stubStructuredLLM{err: errors.New("upstream timeout")}
		subID := contracts.NewUUIDv4()
		seedPendingDelivery(t, store, subID, "Grace", "grace@example.com", "LLM error fallback test.", nil, now)

		deps := contactEmailDeps{
			store: store, provider: llmStub, mailSender: sender,
			fromAddress: mail.DefaultFromAddress, replyToAddress: "andrew@andrew-k.us",
			maxDailyAI: 50, nowFn: func() time.Time { return now },
		}
		if code := deps.processContactThankYou(context.Background(), subID, "c-llmerr"); code != http.StatusOK || sender.count() != 2 {
			t.Fatalf("expected 200 + 2 sends (visitor fallback + owner), got code=%d sends=%d", code, sender.count())
		}
		rec, _ := store.GetContactEmailDeliveryForTest(subID)
		if rec.Status != pg.ContactEmailStatusFallbackSent {
			t.Fatalf("expected fallback_sent, got %+v", rec)
		}
	})
}
