package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/AndrewK4758/aklapper/packages/go/kit/contracts"
	"github.com/AndrewK4758/aklapper/packages/go/kit/pg"
)

func TestInboxEmailDeliveryQueryExcludesDraftColumns(t *testing.T) {
	lower := strings.ToLower(contactEmailDeliverySelectSQL)
	if strings.Contains(lower, "draft_subject") || strings.Contains(lower, "draft_paragraphs_json") {
		t.Fatalf("contactEmailDeliverySelectSQL must NEVER select draft_* columns: %s", contactEmailDeliverySelectSQL)
	}
	for _, col := range []string{"submission_id", "status", "delivery_mode", "attempt_count", "provider_message_id", "last_error_code", "sent_at", "updated_at"} {
		if !strings.Contains(lower, col) {
			t.Fatalf("expected column %q in contactEmailDeliverySelectSQL", col)
		}
	}
}

func TestLoadEmailDeliveryMapEmptyAndMemoryStore(t *testing.T) {
	srv := newAdminInboxServiceServer(adminServiceDeps{store: pg.NewMemoryStore()})
	res, err := srv.loadEmailDeliveryMap(context.Background(), nil)
	if err != nil {
		t.Fatalf("unexpected error on empty IDs: %v", err)
	}
	if len(res) != 0 {
		t.Fatalf("expected empty map, got %d", len(res))
	}

	res2, err := srv.loadEmailDeliveryMap(context.Background(), []string{contracts.NewUUIDv4()})
	if err != nil {
		t.Fatalf("unexpected error on memory store: %v", err)
	}
	if len(res2) != 0 {
		t.Fatalf("expected empty map on memory store, got %d", len(res2))
	}
}

func TestLoadEmailDeliveryMapLivePG(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping live PG19 inbox email delivery test")
	}
	ctx := context.Background()
	store, err := pg.OpenLazyPool(ctx, dsn, 2, true)
	if err != nil {
		t.Fatalf("open PG pool: %v", err)
	}
	defer store.Close()

	pool := store.Pool()
	subWithDelivery := contracts.NewUUIDv4()
	subLegacy := contracts.NewUUIDv4()
	sentAt := time.Date(2026, 11, 28, 15, 30, 0, 0, time.UTC)

	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM contact_submissions WHERE id = ANY($1::uuid[])`, []string{subWithDelivery, subLegacy})
	})

	for _, id := range []string{subWithDelivery, subLegacy} {
		if _, err := pool.Exec(ctx, `INSERT INTO contact_submissions (id, name, email, message) VALUES ($1::uuid, 'Ada Lovelace', 'ada@example.com', 'Admin inbox delivery projection test.')`, id); err != nil {
			t.Fatalf("seed contact_submission %s: %v", id, err)
		}
	}
	if _, err := pool.Exec(
		ctx,
		`INSERT INTO contact_email_deliveries (submission_id, status, delivery_mode, attempt_count, idempotency_key, provider_message_id, sent_at, updated_at)
		 VALUES ($1::uuid, 'fallback_sent', 'fallback', 1, $2, 're_msg_live_1', $3, $3)`,
		subWithDelivery, "contact-thank-you/"+subWithDelivery, sentAt,
	); err != nil {
		t.Fatalf("seed contact_email_deliveries: %v", err)
	}

	srv := newAdminInboxServiceServer(adminServiceDeps{store: store})
	got, err := srv.loadEmailDeliveryMap(ctx, []string{subWithDelivery, subLegacy})
	if err != nil {
		t.Fatalf("loadEmailDeliveryMap failed: %v", err)
	}

	summary := got[subWithDelivery]
	if summary == nil {
		t.Fatal("expected delivery summary for subWithDelivery")
	}
	if summary.GetStatus() != "fallback_sent" || summary.GetDeliveryMode() != "fallback" || summary.GetAttemptCount() != 1 {
		t.Fatalf("unexpected delivery summary: %+v", summary)
	}
	if summary.GetProviderMessageId() != "re_msg_live_1" {
		t.Fatalf("expected provider_message_id re_msg_live_1, got %q", summary.GetProviderMessageId())
	}
	if summary.SentAt == nil || !strings.HasPrefix(*summary.SentAt, "2026-11-28T15:30:00") {
		t.Fatalf("unexpected sent_at: %v", summary.SentAt)
	}
	if got[subLegacy] != nil {
		t.Fatalf("expected nil delivery summary for legacy submission, got %+v", got[subLegacy])
	}
}
