package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AndrewK4758/aklapper/packages/go/kit/cloudtasks"
	"github.com/AndrewK4758/aklapper/packages/go/kit/mail"
	"github.com/AndrewK4758/aklapper/packages/go/kit/pg"
)

type selectiveMailSender struct {
	mu       sync.Mutex
	sent     []mail.Message
	failFunc func(msg mail.Message, callIdx int) error
}

func (s *selectiveMailSender) Name() string     { return "selective-stub" }
func (s *selectiveMailSender) Configured() bool { return true }
func (s *selectiveMailSender) Send(_ context.Context, msg mail.Message) (mail.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	callIdx := len(s.sent) + 1
	if s.failFunc != nil {
		if err := s.failFunc(msg, callIdx); err != nil {
			return mail.SendResult{}, err
		}
	}
	s.sent = append(s.sent, msg)
	return mail.SendResult{ProviderMessageID: "msg-id"}, nil
}

func (s *selectiveMailSender) messages() []mail.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]mail.Message(nil), s.sent...)
}

func strPtr(v string) *string { return &v }
func int64Ptr(v int64) *int64 { return &v }

func seedSubmissionAndPendingDelivery(t *testing.T, store *pg.Store, sub pg.ContactSubmissionForEmail, now time.Time) {
	t.Helper()
	store.SeedContactSubmissionForTest(sub)
	res, err := store.ReserveContactEmailSlotTx(context.Background(), pg.ReserveContactEmailInput{
		SubmissionID:   sub.ID,
		IdempotencyKey: "contact-thank-you/" + sub.ID,
		IPKey:          "contact_email:ip:test-" + sub.ID,
		RecipientKey:   "contact_email:rcpt:test-" + sub.ID,
		DayKey:         "contact_email:day:" + now.UTC().Format("2006-01-02"),
		Now:            now,
	})
	if err != nil || !res.Allowed {
		t.Fatalf("seed delivery failed: res=%+v err=%v", res, err)
	}
}

func TestContactOwnerNotifyHappyPathAndReplayDeduplication(t *testing.T) {
	store := pg.NewMemoryStore()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	subID := "11111111-2222-4333-8444-555555555555"
	seedSubmissionAndPendingDelivery(t, store, pg.ContactSubmissionForEmail{
		ID:                  subID,
		Name:                "Jane Doe",
		Email:               "jane@example.com",
		Phone:               strPtr("+1-555-0100"),
		Message:             "Interested in consulting",
		AttachmentName:      strPtr("brief.pdf"),
		AttachmentSizeBytes: int64Ptr(24576),
		CreatedAt:           now,
	}, now)

	sender := &selectiveMailSender{}
	deps := contactEmailDeps{
		store:          store,
		mailSender:     sender,
		fromAddress:    mail.DefaultFromAddress,
		replyToAddress: defaultContactEmailReplyTo,
		ownerToAddress: "andrew@andrew-k.us",
		maxDailyOwner:  50,
		adminBaseURL:   "https://admin.andrew-k.us",
		nowFn:          func() time.Time { return now },
	}

	status := deps.processContactThankYou(context.Background(), subID, "corr-happy")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	msgs := sender.messages()
	if len(msgs) != 2 {
		t.Fatalf("expected 2 emails (visitor + owner), got %d", len(msgs))
	}
	visitorMsg, ownerMsg := msgs[0], msgs[1]
	if visitorMsg.IdempotencyKey != "contact-thank-you/"+subID {
		t.Fatalf("unexpected visitor idempotency key: %q", visitorMsg.IdempotencyKey)
	}
	if ownerMsg.IdempotencyKey != "contact-owner-notify/"+subID {
		t.Fatalf("unexpected owner idempotency key: %q", ownerMsg.IdempotencyKey)
	}
	if ownerMsg.To != "andrew@andrew-k.us" || ownerMsg.ReplyTo != "jane@example.com" {
		t.Fatalf("unexpected owner headers: to=%q replyTo=%q", ownerMsg.To, ownerMsg.ReplyTo)
	}
	if strings.Contains(ownerMsg.HTMLBody, "Reply directly to andrew@andrew-k.us.") ||
		strings.Contains(ownerMsg.TextBody, "Reply directly to andrew@andrew-k.us.") {
		t.Fatalf("owner email must omit visitor footer line")
	}
	if !strings.Contains(ownerMsg.TextBody, "brief.pdf") || !strings.Contains(ownerMsg.TextBody, "24576") {
		t.Fatalf("owner email missing attachment metadata")
	}
	if !strings.Contains(ownerMsg.TextBody, "https://admin.andrew-k.us/inbox?selected="+subID) {
		t.Fatalf("owner email missing admin inbox link")
	}

	rec, _ := store.GetContactEmailDeliveryForTest(subID)
	if rec.OwnerNotifyStatus != pg.ContactEmailStatusSent || rec.OwnerNotifyProviderMessageID == nil || rec.OwnerNotifySentAt == nil {
		t.Fatalf("expected owner sent with provider id and sent_at, got %+v", rec)
	}

	// Replay must return 200 with zero additional sends.
	replayStatus := deps.processContactThankYou(context.Background(), subID, "corr-replay")
	if replayStatus != http.StatusOK || len(sender.messages()) != 2 {
		t.Fatalf("expected replay 200 with 0 new sends, got status=%d total=%d", replayStatus, len(sender.messages()))
	}
}

func TestContactOwnerNotifyTransientRetryDoesNotResendVisitorOrDoubleBurnCap(t *testing.T) {
	store := pg.NewMemoryStore()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	subID := "22222222-3333-4444-8555-666666666666"
	seedSubmissionAndPendingDelivery(t, store, pg.ContactSubmissionForEmail{
		ID:        subID,
		Name:      "Bob Builder",
		Email:     "bob@example.com",
		Message:   "Need help with infra",
		CreatedAt: now,
	}, now)

	ownerFailures := 0
	sender := &selectiveMailSender{
		failFunc: func(msg mail.Message, _ int) error {
			if strings.HasPrefix(msg.IdempotencyKey, "contact-owner-notify/") && ownerFailures == 0 {
				ownerFailures++
				return &mail.SendError{Err: mail.ErrTransient, Code: "provider_503", StatusCode: 503}
			}
			return nil
		},
	}
	deps := contactEmailDeps{
		store:          store,
		mailSender:     sender,
		ownerToAddress: "andrew@andrew-k.us",
		maxDailyOwner:  50,
		nowFn:          func() time.Time { return now },
	}

	// Attempt 1: visitor succeeds, owner fails transiently -> 503.
	if got := deps.processContactThankYou(context.Background(), subID, "corr-a1"); got != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on attempt 1, got %d", got)
	}
	rec1, _ := store.GetContactEmailDeliveryForTest(subID)
	if rec1.Status != pg.ContactEmailStatusFallbackSent && rec1.Status != pg.ContactEmailStatusSent {
		t.Fatalf("expected visitor terminal sent, got %s", rec1.Status)
	}
	if rec1.OwnerNotifyStatus != pg.ContactEmailStatusPending {
		t.Fatalf("expected owner lease released to pending, got %s", rec1.OwnerNotifyStatus)
	}

	// Attempt 2: visitor not re-sent, owner succeeds, cap count remains 1.
	if got := deps.processContactThankYou(context.Background(), subID, "corr-a2"); got != http.StatusOK {
		t.Fatalf("expected 200 on attempt 2, got %d", got)
	}
	msgs := sender.messages()
	if len(msgs) != 2 {
		t.Fatalf("expected exactly 2 total sends across retry, got %d", len(msgs))
	}
	if got := store.GetContactEmailBucketCountForTest("contact_email:owner_day:2026-11-29"); got != 1 {
		t.Fatalf("expected owner daily cap turns_used=1 (no double burn on retry), got %d", got)
	}
}

func TestContactOwnerNotifyIsolatesPermanentVisitorFailureAndSkippedCap(t *testing.T) {
	t.Run("permanent visitor failure still sends owner email", func(t *testing.T) {
		store := pg.NewMemoryStore()
		now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
		subID := "33333333-4444-4555-8666-777777777777"
		seedSubmissionAndPendingDelivery(t, store, pg.ContactSubmissionForEmail{
			ID:        subID,
			Name:      "Carol",
			Email:     "carol@example.com",
			Message:   "Permanent visitor fail test",
			CreatedAt: now,
		}, now)
		sender := &selectiveMailSender{
			failFunc: func(msg mail.Message, _ int) error {
				if strings.HasPrefix(msg.IdempotencyKey, "contact-thank-you/") {
					return &mail.SendError{Err: mail.ErrPermanent, Code: "provider_422", StatusCode: 422}
				}
				return nil
			},
		}
		deps := contactEmailDeps{store: store, mailSender: sender, ownerToAddress: "andrew@andrew-k.us", nowFn: func() time.Time { return now }}
		if got := deps.processContactThankYou(context.Background(), subID, "corr-perm"); got != http.StatusOK {
			t.Fatalf("expected 200, got %d", got)
		}
		rec, _ := store.GetContactEmailDeliveryForTest(subID)
		if rec.Status != pg.ContactEmailStatusFailed || rec.OwnerNotifyStatus != pg.ContactEmailStatusSent {
			t.Fatalf("expected visitor=failed owner=sent, got visitor=%s owner=%s", rec.Status, rec.OwnerNotifyStatus)
		}
		msgs := sender.messages()
		if len(msgs) != 1 || !strings.Contains(msgs[0].TextBody, "failed") {
			t.Fatalf("expected 1 owner email mentioning failed visitor status, got %+v", msgs)
		}
	})

	t.Run("visitor skipped_cap sends only owner notification", func(t *testing.T) {
		store := pg.NewMemoryStore()
		now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
		subID := "44444444-5555-4666-8777-888888888888"
		store.SeedContactSubmissionForTest(pg.ContactSubmissionForEmail{
			ID:        subID,
			Name:      "Dave",
			Email:     "dave@example.com",
			Message:   "Repeat legitimate message",
			CreatedAt: now,
		})
		store.SeedContactEmailBucketForTest("contact_email:ip:exhausted", 3, now)
		res, err := store.ReserveContactEmailSlotTx(context.Background(), pg.ReserveContactEmailInput{
			SubmissionID:   subID,
			IdempotencyKey: "contact-thank-you/" + subID,
			IPKey:          "contact_email:ip:exhausted",
			RecipientKey:   "contact_email:rcpt:dave",
			DayKey:         "contact_email:day:2026-11-29",
			Now:            now,
		})
		if err != nil || res.Allowed {
			t.Fatalf("expected visitor skipped_cap, got %+v err=%v", res, err)
		}

		sender := &selectiveMailSender{}
		deps := contactEmailDeps{store: store, mailSender: sender, ownerToAddress: "andrew@andrew-k.us", nowFn: func() time.Time { return now }}
		if got := deps.processContactThankYou(context.Background(), subID, "corr-cap"); got != http.StatusOK {
			t.Fatalf("expected 200, got %d", got)
		}
		msgs := sender.messages()
		if len(msgs) != 1 || !strings.HasPrefix(msgs[0].IdempotencyKey, "contact-owner-notify/") {
			t.Fatalf("expected only owner notification sent, got %d", len(msgs))
		}
		if !strings.Contains(msgs[0].TextBody, "skipped_cap") {
			t.Fatalf("expected owner email to show skipped_cap visitor outcome")
		}
		rec, _ := store.GetContactEmailDeliveryForTest(subID)
		if rec.Status != pg.ContactEmailStatusSkippedCap || rec.OwnerNotifyStatus != pg.ContactEmailStatusSent {
			t.Fatalf("expected visitor=skipped_cap owner=sent, got visitor=%s owner=%s", rec.Status, rec.OwnerNotifyStatus)
		}
	})
}

func TestContactOwnerNotifyHeaderInjectionCapAndUnconfiguredSeams(t *testing.T) {
	var logs bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(origOut) })

	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

	t.Run("header injection fails closed with zero PII in logs", func(t *testing.T) {
		logs.Reset()
		store := pg.NewMemoryStore()
		subID := "55555555-6666-4777-8888-999999999999"
		evilEmail := "evil@example.com\r\nBcc:victim@example.com"
		seedSubmissionAndPendingDelivery(t, store, pg.ContactSubmissionForEmail{
			ID:        subID,
			Name:      "SecretVisitorName",
			Email:     evilEmail,
			Message:   "SecretVisitorBody",
			CreatedAt: now,
		}, now)
		sender := &selectiveMailSender{}
		deps := contactEmailDeps{store: store, mailSender: sender, ownerToAddress: "andrew@andrew-k.us", nowFn: func() time.Time { return now }}
		if got := deps.processContactThankYou(context.Background(), subID, "corr-hdr"); got != http.StatusOK {
			t.Fatalf("expected 200 without retry, got %d", got)
		}
		if len(sender.messages()) != 0 {
			t.Fatalf("expected 0 emails dispatched on header injection, got %d", len(sender.messages()))
		}
		rec, _ := store.GetContactEmailDeliveryForTest(subID)
		if rec.OwnerNotifyStatus != pg.ContactEmailStatusFailed || rec.OwnerNotifyLastErrorCode == nil || *rec.OwnerNotifyLastErrorCode != "header_injection_rejected" {
			t.Fatalf("expected owner failed/header_injection_rejected, got %+v", rec)
		}
		logText := logs.String()
		if !strings.Contains(logText, "ai_ask.contact_owner_notify.header_injection_rejected") {
			t.Fatalf("expected BOUNDARY_FAULT log event, got: %s", logText)
		}
		for _, forbidden := range []string{"evil@example.com", "SecretVisitorName", "SecretVisitorBody"} {
			if strings.Contains(logText, forbidden) {
				t.Fatalf("log leaked raw PII %q: %s", forbidden, logText)
			}
		}
	})

	t.Run("owner daily cap 50 suppresses owner email and emits RULE_DIVERGENCE", func(t *testing.T) {
		logs.Reset()
		store := pg.NewMemoryStore()
		subID := "66666666-7777-4888-8999-aaaaaaaaaaaa"
		seedSubmissionAndPendingDelivery(t, store, pg.ContactSubmissionForEmail{
			ID:        subID,
			Name:      "Eve",
			Email:     "eve@example.com",
			Message:   "Owner cap test",
			CreatedAt: now,
		}, now)
		store.SeedContactEmailBucketForTest("contact_email:owner_day:2026-11-29", 50, now)
		sender := &selectiveMailSender{}
		deps := contactEmailDeps{store: store, mailSender: sender, ownerToAddress: "andrew@andrew-k.us", maxDailyOwner: 50, nowFn: func() time.Time { return now }}
		if got := deps.processContactThankYou(context.Background(), subID, "corr-owncap"); got != http.StatusOK {
			t.Fatalf("expected 200, got %d", got)
		}
		// Only visitor email sent, 0 owner emails.
		if len(sender.messages()) != 1 || !strings.HasPrefix(sender.messages()[0].IdempotencyKey, "contact-thank-you/") {
			t.Fatalf("expected only visitor email when owner cap exhausted, got %+v", sender.messages())
		}
		rec, _ := store.GetContactEmailDeliveryForTest(subID)
		if rec.OwnerNotifyStatus != pg.ContactEmailStatusSkippedCap || rec.OwnerNotifyLastErrorCode == nil || *rec.OwnerNotifyLastErrorCode != "cap_owner_day" {
			t.Fatalf("expected skipped_cap/cap_owner_day, got %+v", rec)
		}
		if store.GetContactEmailBucketCountForTest("contact_email:owner_day:2026-11-29") != 50 {
			t.Fatalf("expected bucket count to remain 50")
		}
		if !strings.Contains(logs.String(), "ai_ask.contact_owner_notify.cap_decision") || !strings.Contains(logs.String(), "skipped_cap_owner_day") {
			t.Fatalf("expected RULE_DIVERGENCE cap_decision log, got: %s", logs.String())
		}
	})

	t.Run("production unconfigured sender emits UNSOUND_CONDITION", func(t *testing.T) {
		logs.Reset()
		store := pg.NewMemoryStore()
		subID := "77777777-8888-4999-8aaa-bbbbbbbbbbbb"
		seedSubmissionAndPendingDelivery(t, store, pg.ContactSubmissionForEmail{
			ID:        subID,
			Name:      "Frank",
			Email:     "frank@example.com",
			Message:   "Prod unconfigured test",
			CreatedAt: now,
		}, now)
		deps := contactEmailDeps{store: store, mailSender: mail.NewNoopSender(), isProduction: true, nowFn: func() time.Time { return now }}
		if got := deps.processContactThankYou(context.Background(), subID, "corr-unconf"); got != http.StatusOK {
			t.Fatalf("expected 200, got %d", got)
		}
		rec, _ := store.GetContactEmailDeliveryForTest(subID)
		if rec.OwnerNotifyStatus != pg.ContactEmailStatusSkippedUnconfigured {
			t.Fatalf("expected owner skipped_unconfigured, got %s", rec.OwnerNotifyStatus)
		}
		if !strings.Contains(logs.String(), "ai_ask.contact_owner_notify.provider_unconfigured") {
			t.Fatalf("expected UNSOUND_CONDITION log, got: %s", logs.String())
		}
	})

	t.Run("unauthenticated task invocation returns 401 without mutating pending row", func(t *testing.T) {
		store := pg.NewMemoryStore()
		subID := "88888888-9999-4aaa-8bbb-cccccccccccc"
		seedSubmissionAndPendingDelivery(t, store, pg.ContactSubmissionForEmail{
			ID:        subID,
			Name:      "Grace",
			Email:     "grace@example.com",
			Message:   "Auth boundary test",
			CreatedAt: now,
		}, now)
		body, _ := json.Marshal(cloudtasks.TaskPayload{SubmissionID: subID, CorrelationID: "corr-401"})
		req := httptest.NewRequest(http.MethodPost, "/internal/tasks/contact-thank-you", bytes.NewReader(body))
		rr := httptest.NewRecorder()
		handleContactThankYouTask(contactEmailDeps{store: store, isProduction: true}).ServeHTTP(rr, req)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rr.Code)
		}
		rec, _ := store.GetContactEmailDeliveryForTest(subID)
		if rec.OwnerNotifyStatus != pg.ContactEmailStatusPending {
			t.Fatalf("expected owner status to remain pending, got %s", rec.OwnerNotifyStatus)
		}
	})
}

func TestContactOwnerNotifyDefersPhase2UntilVisitorPhaseIsTerminal(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

	t.Run("transient 503 visitor failure defers owner notification until visitor completes", func(t *testing.T) {
		store := pg.NewMemoryStore()
		subID := "99999999-aaaa-4bbb-8ccc-dddddddddddd"
		seedSubmissionAndPendingDelivery(t, store, pg.ContactSubmissionForEmail{
			ID:        subID,
			Name:      "Heidi",
			Email:     "heidi@example.com",
			Message:   "Transient visitor retry parity test",
			CreatedAt: now,
		}, now)

		visitorAttempts := 0
		sender := &selectiveMailSender{
			failFunc: func(msg mail.Message, _ int) error {
				if strings.HasPrefix(msg.IdempotencyKey, "contact-thank-you/") && visitorAttempts == 0 {
					visitorAttempts++
					return &mail.SendError{Err: mail.ErrTransient, Code: "provider_503", StatusCode: 503}
				}
				return nil
			},
		}
		deps := contactEmailDeps{
			store:          store,
			mailSender:     sender,
			ownerToAddress: "andrew@andrew-k.us",
			maxDailyOwner:  50,
			nowFn:          func() time.Time { return now },
		}

		// Attempt 1: visitor fails transiently (503) -> owner notification MUST NOT execute yet.
		if got := deps.processContactThankYou(context.Background(), subID, "corr-v503-1"); got != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 on visitor transient failure, got %d", got)
		}
		if len(sender.messages()) != 0 {
			t.Fatalf("expected 0 successful sends while visitor is non-terminal, got %d", len(sender.messages()))
		}
		rec1, _ := store.GetContactEmailDeliveryForTest(subID)
		if rec1.OwnerNotifyStatus != pg.ContactEmailStatusPending || rec1.OwnerNotifyAttemptCount != 0 {
			t.Fatalf("expected owner notification untouched (pending, attempt 0), got %+v", rec1)
		}

		// Attempt 2: visitor succeeds -> owner notification runs once with terminal visitor status.
		if got := deps.processContactThankYou(context.Background(), subID, "corr-v503-2"); got != http.StatusOK {
			t.Fatalf("expected 200 on retry, got %d", got)
		}
		msgs := sender.messages()
		if len(msgs) != 2 {
			t.Fatalf("expected 2 sends (visitor + owner) after terminal completion, got %d", len(msgs))
		}
		ownerMsg := msgs[1]
		if !strings.HasPrefix(ownerMsg.IdempotencyKey, "contact-owner-notify/") {
			t.Fatalf("expected second email to be owner notification, got key %q", ownerMsg.IdempotencyKey)
		}
		if strings.Contains(ownerMsg.TextBody, "sending") || strings.Contains(ownerMsg.TextBody, "processing") {
			t.Fatalf("owner email leaked non-terminal visitor status: %s", ownerMsg.TextBody)
		}
	})

	t.Run("active 409 visitor lease defers owner notification", func(t *testing.T) {
		store := pg.NewMemoryStore()
		subID := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
		seedSubmissionAndPendingDelivery(t, store, pg.ContactSubmissionForEmail{
			ID:        subID,
			Name:      "Ivan",
			Email:     "ivan@example.com",
			Message:   "Concurrent 409 lease test",
			CreatedAt: now,
		}, now)
		// Hold active visitor lease.
		claim, err := store.ClaimContactEmailDeliveryTx(context.Background(), subID, now, 90*time.Second, 20*time.Hour, 6)
		if err != nil || claim.Outcome != pg.ClaimClaimed {
			t.Fatalf("expected visitor lease claim, got %+v err=%v", claim, err)
		}

		sender := &selectiveMailSender{}
		deps := contactEmailDeps{
			store:          store,
			mailSender:     sender,
			ownerToAddress: "andrew@andrew-k.us",
			maxDailyOwner:  50,
			nowFn:          func() time.Time { return now.Add(10 * time.Second) },
		}
		if got := deps.processContactThankYou(context.Background(), subID, "corr-v409"); got != http.StatusConflict {
			t.Fatalf("expected 409 while visitor lease active, got %d", got)
		}
		if len(sender.messages()) != 0 {
			t.Fatalf("expected 0 emails sent while visitor lease active, got %d", len(sender.messages()))
		}
		rec, _ := store.GetContactEmailDeliveryForTest(subID)
		if rec.OwnerNotifyStatus != pg.ContactEmailStatusPending || rec.OwnerNotifyAttemptCount != 0 {
			t.Fatalf("expected owner untouched during 409 visitor conflict, got %+v", rec)
		}
	})
}
