package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/AndrewK4758/aklapper/packages/go/kit/pg"
)

func TestBuildPurgeStaleRateLimitBucketsArgs(t *testing.T) {
	now := time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC)
	args := buildPurgeStaleRateLimitBucketsArgs(now, 1)

	if !args.cutoff.Equal(now.Add(-1 * time.Hour)) {
		t.Fatalf("unexpected cutoff: %v", args.cutoff)
	}
	if args.globalToday != "global:2026-11-28" {
		t.Fatalf("unexpected globalToday: %q", args.globalToday)
	}
	if args.emailDayToday != "contact_email:day:2026-11-28" {
		t.Fatalf("unexpected emailDayToday: %q", args.emailDayToday)
	}
	if args.emailAIDayToday != "contact_email:ai_day:2026-11-28" {
		t.Fatalf("unexpected emailAIDayToday: %q", args.emailAIDayToday)
	}
	if args.emailOwnerDayToday != "contact_email:owner_day:2026-11-28" {
		t.Fatalf("unexpected emailOwnerDayToday: %q", args.emailOwnerDayToday)
	}
	if !args.rcptActiveCutoff.Equal(now.Add(-24 * time.Hour)) {
		t.Fatalf("unexpected rcptActiveCutoff: %v", args.rcptActiveCutoff)
	}
}

func TestPurgeStaleRateLimitBucketsPreservesActiveCapsLivePG(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping live PG19 purge guard test")
	}
	ctx := context.Background()
	store, err := pg.OpenLazyPool(ctx, dsn, 2, true)
	if err != nil {
		t.Fatalf("open PG pool: %v", err)
	}
	defer store.Close()

	pool := store.Pool()
	now := time.Now().UTC().Truncate(time.Second)
	today := now.Format("2006-01-02")
	yesterday := now.Add(-24 * time.Hour).Format("2006-01-02")

	dayKey := "contact_email:day:" + today
	aiDayKey := "contact_email:ai_day:" + today
	ownerDayKey := "contact_email:owner_day:" + today
	staleOwnerDayKey := "contact_email:owner_day:" + yesterday
	globalKey := "global:" + today
	rcptActiveKey := "contact_email:rcpt:purge-guard-active-6h"
	staleIPKey := "contact:ip:purge-guard-stale-48h"

	allKeys := []string{dayKey, aiDayKey, ownerDayKey, staleOwnerDayKey, globalKey, rcptActiveKey, staleIPKey}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM rate_limit_buckets WHERE scope_key = ANY($1::text[])`, allKeys)
	})

	seeds := []struct {
		key string
		ts  time.Time
	}{
		{dayKey, now.Add(-6 * time.Hour)},
		{aiDayKey, now.Add(-6 * time.Hour)},
		{ownerDayKey, now.Add(-6 * time.Hour)},
		{staleOwnerDayKey, now.Add(-26 * time.Hour)},
		{globalKey, now.Add(-6 * time.Hour)},
		{rcptActiveKey, now.Add(-6 * time.Hour)},
		{staleIPKey, now.Add(-48 * time.Hour)},
	}
	for _, s := range seeds {
		if _, err := pool.Exec(
			ctx,
			`INSERT INTO rate_limit_buckets (scope_key, window_start, turns_used, tokens_used)
			 VALUES ($1, $2, 5, 0)
			 ON CONFLICT (scope_key) DO UPDATE SET window_start = EXCLUDED.window_start, turns_used = 5`,
			s.key, s.ts,
		); err != nil {
			t.Fatalf("seed bucket %q: %v", s.key, err)
		}
	}

	purged, err := purgeStaleRateLimitBuckets(ctx, pool, now, 1)
	if err != nil {
		t.Fatalf("purgeStaleRateLimitBuckets failed: %v", err)
	}
	if purged < 1 {
		t.Fatalf("expected at least 1 purged stale bucket, got %d", purged)
	}

	// Verify stale buckets (48h contact:ip and prior-day owner_day) were deleted.
	for _, purgedKey := range []string{staleIPKey, staleOwnerDayKey} {
		var staleCount int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM rate_limit_buckets WHERE scope_key = $1`, purgedKey).Scan(&staleCount); err != nil {
			t.Fatalf("check stale bucket %q: %v", purgedKey, err)
		}
		if staleCount != 0 {
			t.Fatalf("expected stale bucket %q to be purged, got count=%d", purgedKey, staleCount)
		}
	}

	// Verify all 5 active buckets remain intact.
	for _, kept := range []string{dayKey, aiDayKey, ownerDayKey, globalKey, rcptActiveKey} {
		var count int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM rate_limit_buckets WHERE scope_key = $1`, kept).Scan(&count); err != nil {
			t.Fatalf("check kept bucket %q: %v", kept, err)
		}
		if count != 1 {
			t.Fatalf("expected active bucket %q to survive purge, got count=%d", kept, count)
		}
	}
}

func TestPurgeStaleRateLimitBucketsProtectsActiveContactDayAndNonceBucketsLivePG(t *testing.T) {
	now := time.Date(2026, 11, 30, 14, 0, 0, 0, time.UTC)
	if args := buildPurgeStaleRateLimitBucketsArgs(now, 1); !args.nonceActiveCutoff.Equal(now.Add(-31 * time.Minute)) {
		t.Fatalf("unexpected nonceActiveCutoff: %v", args.nonceActiveCutoff)
	}

	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dsn == "" {
		t.Fatal("DATABASE_URL must be set (run under run-with-ephemeral-pg) for the live PG19 contact purge guard test")
	}
	ctx := context.Background()
	store, err := pg.OpenLazyPool(ctx, dsn, 2, true)
	if err != nil {
		t.Fatalf("open PG pool: %v", err)
	}
	defer store.Close()
	pool := store.Pool()
	liveNow := time.Now().UTC().Truncate(time.Second)

	seeds := map[string]time.Duration{
		"contact:ip:24h:active01":  2 * time.Hour,
		"contact:ip:24h:expired01": 26 * time.Hour,
		"contact:nonce:fresh01":    10 * time.Minute,
		"contact:nonce:stale01":    2 * time.Hour,
	}
	keys := make([]string, 0, len(seeds))
	for key, age := range seeds {
		keys = append(keys, key)
		if _, err := pool.Exec(ctx,
			`INSERT INTO rate_limit_buckets (scope_key, window_start, turns_used, tokens_used)
			 VALUES ($1, $2, 1, 0)
			 ON CONFLICT (scope_key) DO UPDATE SET window_start = EXCLUDED.window_start, turns_used = 1`,
			key, liveNow.Add(-age),
		); err != nil {
			t.Fatalf("seed bucket %q: %v", key, err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM rate_limit_buckets WHERE scope_key = ANY($1::text[])`, keys)
	})

	if _, err := purgeStaleRateLimitBuckets(ctx, pool, liveNow, 1); err != nil {
		t.Fatalf("purgeStaleRateLimitBuckets failed: %v", err)
	}
	for key, wantPresent := range map[string]bool{
		"contact:ip:24h:active01":  true,
		"contact:nonce:fresh01":    true,
		"contact:ip:24h:expired01": false,
		"contact:nonce:stale01":    false,
	} {
		var count int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM rate_limit_buckets WHERE scope_key = $1`, key).Scan(&count); err != nil {
			t.Fatalf("check bucket %q: %v", key, err)
		}
		if (count == 1) != wantPresent {
			t.Fatalf("bucket %q present=%v, want %v", key, count == 1, wantPresent)
		}
	}
}
