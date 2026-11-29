package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AndrewK4758/aklapper/packages/go/kit/cloudtasks"
	"github.com/AndrewK4758/aklapper/packages/go/kit/contracts"
	"github.com/AndrewK4758/aklapper/packages/go/kit/internalauth"
	"github.com/AndrewK4758/aklapper/packages/go/kit/pg"
)

type stubContactEnqueuer struct {
	mu       sync.Mutex
	payloads []cloudtasks.TaskPayload
	err      error
}

func (s *stubContactEnqueuer) EnqueueContactThankYou(_ context.Context, payload cloudtasks.TaskPayload) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.payloads = append(s.payloads, payload)
	return s.err
}

func (s *stubContactEnqueuer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.payloads)
}

func capturePortalLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(orig) })
	return &buf
}

func TestContactEmailHappyPathAndRedactedLogs(t *testing.T) {
	store := pg.NewMemoryStore()
	secret := "test-portal-secret-32-bytes-minimum"
	enq := &stubContactEnqueuer{}
	fixedNow := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	logs := capturePortalLogs(t)

	dispatcher := newContactEmailDispatcher(store, contactEmailConfig{
		Enabled:         true,
		MaxPerIP:        3,
		MaxPerRecipient: 2,
		MaxPerDay:       80,
	}, enq, secret)

	subID := contracts.NewUUIDv4()
	dispatcher.dispatchContactThankYou(context.Background(), subID, "198.51.100.10", "grace@example.com", "corr-1", fixedNow)

	if enq.count() != 1 {
		t.Fatalf("expected 1 enqueued task, got %d", enq.count())
	}
	if enq.payloads[0].SubmissionID != subID || enq.payloads[0].CorrelationID != "corr-1" {
		t.Fatalf("unexpected task payload: %+v", enq.payloads[0])
	}

	rec, ok := store.GetContactEmailDeliveryForTest(subID)
	if !ok {
		t.Fatal("expected contact_email_deliveries row")
	}
	if rec.Status != pg.ContactEmailStatusPending {
		t.Fatalf("expected status pending, got %q", rec.Status)
	}
	if rec.IdempotencyKey != "contact-thank-you/"+subID {
		t.Fatalf("unexpected idempotency_key %q", rec.IdempotencyKey)
	}

	logText := logs.String()
	if !strings.Contains(logText, "portal.contact_email.dispatch_decision") || !strings.Contains(logText, `"branch":"enqueued"`) {
		t.Fatalf("expected dispatch_decision enqueued log, got: %s", logText)
	}
	for _, pii := range []string{"grace@example.com", "198.51.100.10"} {
		if strings.Contains(logText, pii) {
			t.Fatalf("expected zero PII in portal logs, found %q in: %s", pii, logText)
		}
	}
}

func TestContactEmailEnqueueFailureAndNonPendingGuard(t *testing.T) {
	store := pg.NewMemoryStore()
	secret := "test-portal-secret-32-bytes-minimum"
	enq := &stubContactEnqueuer{err: errors.New("cloud tasks 503")}
	fixedNow := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	logs := capturePortalLogs(t)

	dispatcher := newContactEmailDispatcher(store, contactEmailConfig{
		Enabled:         true,
		MaxPerIP:        3,
		MaxPerRecipient: 2,
		MaxPerDay:       80,
	}, enq, secret)

	subID := contracts.NewUUIDv4()
	dispatcher.dispatchContactThankYou(context.Background(), subID, "198.51.100.11", "grace@example.com", "corr-2", fixedNow)

	rec, ok := store.GetContactEmailDeliveryForTest(subID)
	if !ok || rec.Status != pg.ContactEmailStatusFailed {
		t.Fatalf("expected failed delivery row on enqueue error, got ok=%v rec=%+v", ok, rec)
	}
	if rec.LastErrorCode == nil || *rec.LastErrorCode != "enqueue_failed" {
		t.Fatalf("expected last_error_code enqueue_failed, got %v", rec.LastErrorCode)
	}
	if !strings.Contains(logs.String(), "portal.contact_email.enqueue_failed") {
		t.Fatalf("expected DELTA_AUDIT_GAP enqueue_failed log, got: %s", logs.String())
	}

	// Non-pending guard: transitioning out of pending must affect 0 rows on MarkContactEmailEnqueueFailedTx.
	enq.err = nil
	subID2 := contracts.NewUUIDv4()
	dispatcher.dispatchContactThankYou(context.Background(), subID2, "198.51.100.12", "ada@example.com", "corr-3", fixedNow)

	claimRes, err := store.ClaimContactEmailDeliveryTx(context.Background(), subID2, fixedNow, 90*time.Second, 20*time.Hour, 6)
	if err != nil {
		t.Fatalf("claim failed: err=%v", err)
	}
	if claimRes.Outcome != pg.ClaimClaimed {
		t.Fatalf("claim failed: outcome=%q", claimRes.Outcome)
	}
	updated, err := store.MarkContactEmailEnqueueFailedTx(context.Background(), subID2, fixedNow)
	if err != nil {
		t.Fatalf("MarkContactEmailEnqueueFailedTx err: %v", err)
	}
	if updated {
		t.Fatal("expected MarkContactEmailEnqueueFailedTx to affect 0 rows once status left pending")
	}
}

func TestContactEmailDuplicate409TreatedAsSuccess(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":409,"status":"ALREADY_EXISTS"}}`))
	}))
	defer ts.Close()

	ctClient := &cloudtasks.Client{
		QueuePath:           "projects/demo/locations/us-central1/queues/contact-thank-you-email",
		TargetURL:           "https://ai-ask.example.run.app",
		ServiceAccountEmail: "tasks-invoker@demo.iam.gserviceaccount.com",
		BaseURL:             ts.URL,
		AccessToken:         "test-token",
		Timeout:             1500 * time.Millisecond,
	}

	store := pg.NewMemoryStore()
	secret := "test-portal-secret-32-bytes-minimum"
	dispatcher := newContactEmailDispatcher(store, contactEmailConfig{
		Enabled:         true,
		CloudTasksQueue: ctClient.QueuePath,
		AIAskURL:        ctClient.TargetURL,
		TasksInvokerSA:  ctClient.ServiceAccountEmail,
		MaxPerIP:        3,
		MaxPerRecipient: 2,
		MaxPerDay:       80,
	}, ctClient, secret)

	subID := contracts.NewUUIDv4()
	dispatcher.dispatchContactThankYou(context.Background(), subID, "198.51.100.13", "grace409@example.com", "corr-409", time.Now().UTC())
	rec, ok := store.GetContactEmailDeliveryForTest(subID)
	if !ok || rec.Status != pg.ContactEmailStatusPending {
		t.Fatalf("expected status pending on Cloud Tasks 409, got ok=%v rec=%+v", ok, rec)
	}
}

func TestContactEmailProdMissingQueueFailsClosed(t *testing.T) {
	store := pg.NewMemoryStore()
	secret := "test-portal-secret-32-bytes-minimum"
	logs := capturePortalLogs(t)

	dispatcher := newContactEmailDispatcher(store, contactEmailConfig{
		Enabled:      true,
		IsProduction: true,
	}, nil, secret)

	subID := contracts.NewUUIDv4()
	dispatcher.dispatchContactThankYou(context.Background(), subID, "198.51.100.14", "grace-prod@example.com", "corr-prod", time.Now().UTC())
	rec, ok := store.GetContactEmailDeliveryForTest(subID)
	if !ok || rec.Status != pg.ContactEmailStatusSkippedUnconfigured {
		t.Fatalf("expected skipped_unconfigured in prod without queue, got ok=%v rec=%+v", ok, rec)
	}
	if !strings.Contains(logs.String(), "portal.contact_email.queue_unconfigured_in_prod") {
		t.Fatalf("expected UNSOUND_CONDITION log, got: %s", logs.String())
	}
}

func TestContactEmailNonProdDirectDispatchDrainsCleanly(t *testing.T) {
	secret := "test-portal-secret-32-bytes-minimum"
	var received atomic.Int32
	gate := make(chan struct{})
	var gotAuth string
	var gotPayload cloudtasks.TaskPayload
	var mu sync.Mutex

	aiAsk := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/internal/tasks/contact-thank-you" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		<-gate
		mu.Lock()
		gotAuth = r.Header.Get(internalauth.HeaderName)
		_ = json.NewDecoder(r.Body).Decode(&gotPayload)
		mu.Unlock()
		received.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer aiAsk.Close()

	store := pg.NewMemoryStore()
	dispatcher := newContactEmailDispatcher(store, contactEmailConfig{
		Enabled:          true,
		IsProduction:     false,
		AIAskURL:         aiAsk.URL,
		MaxPerIP:         3,
		MaxPerRecipient:  2,
		MaxPerDay:        80,
		DirectHTTPClient: aiAsk.Client(),
	}, nil, secret)

	subID := contracts.NewUUIDv4()
	dispatcher.dispatchContactThankYou(context.Background(), subID, "198.51.100.15", "grace-dev@example.com", "corr-dev", time.Now().UTC())
	close(gate)
	dispatcher.Wait()

	if received.Load() != 1 {
		t.Fatalf("expected 1 direct dispatch after Wait(), got %d", received.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if gotPayload.SubmissionID != subID {
		t.Fatalf("expected submissionId %q, got %q", subID, gotPayload.SubmissionID)
	}
	claims, err := internalauth.Verify(gotAuth, secret)
	if err != nil || claims.Role != internalauth.RoleService {
		t.Fatalf("expected valid service X-Internal-Auth, got claims=%+v err=%v", claims, err)
	}
}

func TestContactEmailDisabledAndCapsAndConcurrency(t *testing.T) {
	secret := "test-portal-secret-32-bytes-minimum"
	fixedNow := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	t.Run("disabled records skipped_unconfigured with zero dials", func(t *testing.T) {
		store := pg.NewMemoryStore()
		enq := &stubContactEnqueuer{}
		dispatcher := newContactEmailDispatcher(store, contactEmailConfig{Enabled: false}, enq, secret)
		subID := contracts.NewUUIDv4()
		dispatcher.dispatchContactThankYou(context.Background(), subID, "198.51.100.20", "grace@example.com", "corr-off", fixedNow)
		rec, ok := store.GetContactEmailDeliveryForTest(subID)
		if !ok || rec.Status != pg.ContactEmailStatusSkippedUnconfigured || rec.DeliveryMode != pg.ContactEmailModeNone || rec.OwnerNotifyStatus != pg.ContactEmailStatusSkippedUnconfigured {
			t.Fatalf("expected skipped_unconfigured/none for visitor and owner, got %+v", rec)
		}
		if enq.count() != 0 {
			t.Fatalf("expected 0 enqueues when disabled, got %d", enq.count())
		}
	})

	t.Run("recipient plus-tag cap suppresses 3rd visitor thank-you but still enqueues owner notification", func(t *testing.T) {
		store := pg.NewMemoryStore()
		enq := &stubContactEnqueuer{}
		dispatcher := newContactEmailDispatcher(store, contactEmailConfig{
			Enabled:         true,
			MaxPerIP:        3,
			MaxPerRecipient: 2,
			MaxPerDay:       45,
		}, enq, secret)
		dispatcher.dispatchContactThankYou(context.Background(), contracts.NewUUIDv4(), "198.51.100.21", "victim+1@example.com", "c1", fixedNow)
		dispatcher.dispatchContactThankYou(context.Background(), contracts.NewUUIDv4(), "198.51.100.22", "victim+2@example.com", "c2", fixedNow)
		sub3 := contracts.NewUUIDv4()
		dispatcher.dispatchContactThankYou(context.Background(), sub3, "198.51.100.23", "VICTIM+3@example.com", "c3", fixedNow)

		rec3, _ := store.GetContactEmailDeliveryForTest(sub3)
		if rec3.Status != pg.ContactEmailStatusSkippedCap || rec3.LastErrorCode == nil || *rec3.LastErrorCode != "cap_rcpt" {
			t.Fatalf("expected skipped_cap/cap_rcpt, got %+v", rec3)
		}
		if rec3.OwnerNotifyStatus != pg.ContactEmailStatusPending {
			t.Fatalf("expected owner_notify_status=pending, got %+v", rec3)
		}
		if enq.count() != 3 {
			t.Fatalf("expected 3 enqueues total (including owner notification on cap_rcpt), got %d", enq.count())
		}
	})

	t.Run("daily cap suppresses excess visitor send but still enqueues owner notification", func(t *testing.T) {
		store := pg.NewMemoryStore()
		enq := &stubContactEnqueuer{}
		dispatcher := newContactEmailDispatcher(store, contactEmailConfig{
			Enabled:         true,
			MaxPerIP:        3,
			MaxPerRecipient: 2,
			MaxPerDay:       1,
		}, enq, secret)
		dispatcher.dispatchContactThankYou(context.Background(), contracts.NewUUIDv4(), "198.51.100.31", "day1@example.com", "d1", fixedNow)
		sub2 := contracts.NewUUIDv4()
		dispatcher.dispatchContactThankYou(context.Background(), sub2, "198.51.100.32", "day2@example.com", "d2", fixedNow)
		rec2, _ := store.GetContactEmailDeliveryForTest(sub2)
		if rec2.Status != pg.ContactEmailStatusSkippedCap || rec2.LastErrorCode == nil || *rec2.LastErrorCode != "cap_day" {
			t.Fatalf("expected skipped_cap/cap_day, got %+v", rec2)
		}
		if enq.count() != 2 {
			t.Fatalf("expected 2 enqueues total (including owner notification on cap_day), got %d", enq.count())
		}
	})

	t.Run("enqueue failure after visitor skipped_cap preserves visitor cap status and fails owner", func(t *testing.T) {
		store := pg.NewMemoryStore()
		enq := &stubContactEnqueuer{}
		dispatcher := newContactEmailDispatcher(store, contactEmailConfig{
			Enabled:         true,
			MaxPerIP:        1,
			MaxPerRecipient: 2,
			MaxPerDay:       45,
		}, enq, secret)
		dispatcher.dispatchContactThankYou(context.Background(), contracts.NewUUIDv4(), "198.51.100.41", "first@example.com", "f1", fixedNow)
		enq.err = errors.New("cloud tasks unavailable")
		sub2 := contracts.NewUUIDv4()
		dispatcher.dispatchContactThankYou(context.Background(), sub2, "198.51.100.41", "second@example.com", "f2", fixedNow)
		rec2, _ := store.GetContactEmailDeliveryForTest(sub2)
		if rec2.Status != pg.ContactEmailStatusSkippedCap || rec2.LastErrorCode == nil || *rec2.LastErrorCode != "cap_ip" {
			t.Fatalf("expected visitor skipped_cap/cap_ip preserved, got %+v", rec2)
		}
		if rec2.OwnerNotifyStatus != pg.ContactEmailStatusFailed || rec2.OwnerNotifyLastErrorCode == nil || *rec2.OwnerNotifyLastErrorCode != "enqueue_failed" {
			t.Fatalf("expected owner failed/enqueue_failed, got %+v", rec2)
		}
	})

	t.Run("concurrent IP race enforces exact cap_ip", func(t *testing.T) {
		store := pg.NewMemoryStore()
		enq := &stubContactEnqueuer{}
		dispatcher := newContactEmailDispatcher(store, contactEmailConfig{
			Enabled:         true,
			MaxPerIP:        3,
			MaxPerRecipient: 2,
			MaxPerDay:       80,
		}, enq, secret)
		dispatcher.dispatchContactThankYou(context.Background(), contracts.NewUUIDv4(), "198.51.100.55", "p1@example.com", "p1", fixedNow)
		dispatcher.dispatchContactThankYou(context.Background(), contracts.NewUUIDv4(), "198.51.100.55", "p2@example.com", "p2", fixedNow)

		var wg sync.WaitGroup
		ids := []string{contracts.NewUUIDv4(), contracts.NewUUIDv4()}
		emails := []string{"a@example.com", "b@example.com"}
		for i := range 2 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				dispatcher.dispatchContactThankYou(context.Background(), ids[idx], "198.51.100.55", emails[idx], "race", fixedNow)
			}(i)
		}
		wg.Wait()

		pendingCount := 0
		capIPCount := 0
		for _, id := range ids {
			rec, _ := store.GetContactEmailDeliveryForTest(id)
			if rec.Status == pg.ContactEmailStatusPending {
				pendingCount++
			} else if rec.Status == pg.ContactEmailStatusSkippedCap && rec.LastErrorCode != nil && *rec.LastErrorCode == "cap_ip" {
				capIPCount++
			}
		}
		if pendingCount != 1 || capIPCount != 1 {
			t.Fatalf("expected 1 pending + 1 skipped_cap(cap_ip), got pending=%d capIP=%d", pendingCount, capIPCount)
		}
	})
}
