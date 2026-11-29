package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/AndrewK4758/aklapper/packages/go/kit/contracts"
	adminv1 "github.com/AndrewK4758/aklapper/packages/go/kit/gen/admin/v1"
	"github.com/AndrewK4758/aklapper/packages/go/kit/gen/admin/v1/adminv1connect"
	"github.com/AndrewK4758/aklapper/packages/go/kit/grpckit"
	"github.com/AndrewK4758/aklapper/packages/go/kit/internalauth"
	"github.com/AndrewK4758/aklapper/packages/go/kit/pg"
	"golang.org/x/net/http2"
)

func newTestH2CClient() *http.Client {
	return &http.Client{
		Transport: &http2.Transport{
			AllowHTTP: true,
			DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			},
		},
	}
}

func makeInternalAuthHeader(t *testing.T, secret string) (string, string) {
	t.Helper()
	tok, err := internalauth.Sign(internalauth.RoleAdmin, "admin-session:"+contracts.NewUUIDv4(), time.Minute, secret)
	if err != nil {
		t.Fatalf("sign internal auth token: %v", err)
	}
	return grpckit.MetadataInternalAuth, tok
}

func TestInboxStreamCursorCodecAndValidation(t *testing.T) {
	subTime := time.Date(2026, 11, 29, 5, 10, 0, 123456000, time.UTC)
	delTime := time.Date(2026, 11, 29, 5, 11, 0, 654321000, time.UTC)
	subID := contracts.NewUUIDv4()
	delID := contracts.NewUUIDv4()

	cur := inboxStreamCursor{
		subTime: subTime,
		subID:   subID,
		delTime: delTime,
		delID:   delID,
	}
	encoded := formatInboxStreamCursor(cur)
	if !strings.HasPrefix(encoded, "v1|") {
		t.Fatalf("expected v1 prefix, got %q", encoded)
	}
	parsed, ok := parseInboxStreamCursor(encoded)
	if !ok {
		t.Fatalf("expected valid cursor %q to parse", encoded)
	}
	if !parsed.subTime.Equal(subTime) || parsed.subID != subID || !parsed.delTime.Equal(delTime) || parsed.delID != delID {
		t.Fatalf("cursor round-trip mismatch: got %+v want %+v", parsed, cur)
	}

	invalidCases := []string{
		"",
		"corrupt-token",
		"v2|" + subTime.Format(time.RFC3339Nano) + "|" + subID + "|" + delTime.Format(time.RFC3339Nano) + "|" + delID,
		encoded + "\r\n",
		strings.Repeat("a", maxInboxCursorLen+1),
		"v1|not-a-time|" + subID + "|" + delTime.Format(time.RFC3339Nano) + "|" + delID,
		"v1|" + subTime.Format(time.RFC3339Nano) + "|not-a-uuid|" + delTime.Format(time.RFC3339Nano) + "|" + delID,
	}
	for _, bad := range invalidCases {
		if _, ok := parseInboxStreamCursor(bad); ok {
			t.Fatalf("expected malformed cursor %q to be rejected", bad)
		}
	}
}

func TestInboxStreamQueriesExcludeSensitiveColumns(t *testing.T) {
	for _, q := range []string{inboxStreamSubmissionsPollSQL, inboxStreamDeliveriesPollSQL} {
		lower := strings.ToLower(q)
		for _, forbidden := range []string{"attachment_content_base64", "draft_subject", "draft_paragraphs_json"} {
			if strings.Contains(lower, forbidden) {
				t.Fatalf("stream query must never select %q: %s", forbidden, q)
			}
		}
	}
}

func testTokenAuthCheck(secret string) func(context.Context, http.Header) error {
	return func(ctx context.Context, header http.Header) error {
		tok := ""
		if header != nil {
			tok = strings.TrimSpace(header.Get(grpckit.MetadataInternalAuth))
		}
		claims, err := internalauth.Verify(tok, secret)
		if err != nil || claims.Role != internalauth.RoleAdmin {
			return newAdminError(connect.CodeUnauthenticated, contracts.ErrCodeUnauthorized, http.StatusUnauthorized, "Verified admin session required.", "Sign in.", resolveCorrID(ctx), nil)
		}
		return nil
	}
}

func TestStreamInboxEventsImmediateConnectedMalformedCursorAndRotate(t *testing.T) {
	const secret = "test-inbox-stream-secret"
	store := pg.NewMemoryStore()
	srv := newAdminInboxServiceServer(adminServiceDeps{
		store:       store,
		adminSecret: secret,
	})
	srv.authCheck = testTokenAuthCheck(secret)
	srv.streamPollInterval = 5 * time.Second
	srv.streamMaxLifetime = 120 * time.Millisecond

	mux := http.NewServeMux()
	path, handler := adminv1connect.NewAdminInboxServiceHandler(srv)
	mux.Handle(path, grpckit.NewGRPCOnlyMiddleware(handler))
	baseURL := startAdminTestH2C(t, mux)

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origOut)

	client := adminv1connect.NewAdminInboxServiceClient(newTestH2CClient(), baseURL, connect.WithGRPC())

	// Unauthenticated request must fail closed.
	unauthStream, err := client.StreamInboxEvents(context.Background(), connect.NewRequest(&adminv1.StreamInboxEventsRequest{}))
	if err == nil {
		if unauthStream.Receive() {
			t.Fatal("expected unauthenticated stream to fail")
		}
		err = unauthStream.Err()
		_ = unauthStream.Close()
	}
	if connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("expected CodeUnauthenticated, got %v", err)
	}

	// Authenticated request with malformed cursor should immediately emit connected before poll interval,
	// log invalid_cursor_fallback, and emit rotate upon max lifetime.
	badCursor := "corrupt-token"
	req := connect.NewRequest(&adminv1.StreamInboxEventsRequest{Cursor: &badCursor})
	k, v := makeInternalAuthHeader(t, secret)
	req.Header().Set(k, v)

	started := time.Now()
	stream, err := client.StreamInboxEvents(context.Background(), req)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	defer func() { _ = stream.Close() }()

	if !stream.Receive() {
		t.Fatalf("expected connected frame, got err=%v", stream.Err())
	}
	if time.Since(started) > time.Second {
		t.Fatalf("connected frame took too long (%v); must flush before poll interval", time.Since(started))
	}
	first := stream.Msg()
	if first.GetConnected() == nil || !strings.HasPrefix(first.GetCursor(), "v1|") {
		t.Fatalf("expected leading connected frame with v1 cursor, got %+v", first)
	}

	if !stream.Receive() {
		t.Fatalf("expected rotate frame after max lifetime, got err=%v", stream.Err())
	}
	rot := stream.Msg()
	if rot.GetRotate() == nil || rot.GetRotate().GetReason() != "max_lifetime" {
		t.Fatalf("expected rotate frame, got %+v", rot)
	}
	if stream.Receive() {
		t.Fatalf("expected stream EOF after rotate, got %+v", stream.Msg())
	}
	if err := stream.Err(); err != nil {
		t.Fatalf("expected clean nil error after rotate, got %v", err)
	}

	logs := logBuf.String()
	for _, want := range []string{
		`"event":"admin_api.inbox.invalid_cursor_fallback"`,
		`"event":"admin_api.inbox.stream_capacity_decision"`,
		`"event":"admin_api.inbox.stream_closed"`,
	} {
		if !strings.Contains(logs, want) {
			t.Fatalf("expected seam log %s in output: %s", want, logs)
		}
	}
	if len(srv.streamSem) != 0 {
		t.Fatalf("expected semaphore released after rotate, active=%d", len(srv.streamSem))
	}
}

func TestStreamInboxEventsConcurrencyCapAndCancelRelease(t *testing.T) {
	const secret = "test-inbox-cap-secret"
	srv := newAdminInboxServiceServer(adminServiceDeps{
		store:       pg.NewMemoryStore(),
		adminSecret: secret,
	})
	srv.authCheck = testTokenAuthCheck(secret)
	srv.streamSem = make(chan struct{}, 1)
	srv.streamPollInterval = 5 * time.Second
	srv.streamMaxLifetime = 30 * time.Second

	mux := http.NewServeMux()
	path, handler := adminv1connect.NewAdminInboxServiceHandler(srv)
	mux.Handle(path, grpckit.NewGRPCOnlyMiddleware(handler))
	baseURL := startAdminTestH2C(t, mux)

	client := adminv1connect.NewAdminInboxServiceClient(newTestH2CClient(), baseURL, connect.WithGRPC())

	ctx1, cancel1 := context.WithCancel(context.Background())
	req1 := connect.NewRequest(&adminv1.StreamInboxEventsRequest{})
	k, v := makeInternalAuthHeader(t, secret)
	req1.Header().Set(k, v)

	stream1, err := client.StreamInboxEvents(ctx1, req1)
	if err != nil {
		t.Fatalf("open stream1: %v", err)
	}
	if !stream1.Receive() || stream1.Msg().GetConnected() == nil {
		t.Fatalf("expected stream1 connected frame, err=%v", stream1.Err())
	}

	// Second concurrent stream exceeds cap=1 -> ResourceExhausted.
	req2 := connect.NewRequest(&adminv1.StreamInboxEventsRequest{})
	k2, v2 := makeInternalAuthHeader(t, secret)
	req2.Header().Set(k2, v2)
	stream2, err2 := client.StreamInboxEvents(context.Background(), req2)
	if err2 == nil {
		if stream2.Receive() {
			t.Fatal("expected stream2 to be rejected at cap")
		}
		err2 = stream2.Err()
		_ = stream2.Close()
	}
	if connect.CodeOf(err2) != connect.CodeResourceExhausted {
		t.Fatalf("expected CodeResourceExhausted at cap, got %v", err2)
	}

	// Cancel stream1 and verify slot releases cleanly so a new stream succeeds.
	cancel1()
	_ = stream1.Close()

	deadline := time.Now().Add(2 * time.Second)
	for len(srv.streamSem) != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(srv.streamSem) != 0 {
		t.Fatalf("expected stream1 semaphore slot released after cancel, active=%d", len(srv.streamSem))
	}
}

func TestStreamInboxEventsLivePGCursorPollingAndReconnect(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping live PG19 inbox stream test")
	}
	ctx := context.Background()
	store, err := pg.OpenLazyPool(ctx, dsn, 4, true)
	if err != nil {
		t.Fatalf("open PG pool: %v", err)
	}
	defer store.Close()

	const secret = "test-inbox-live-pg-secret"
	srv := newAdminInboxServiceServer(adminServiceDeps{
		store:       store,
		adminSecret: secret,
	})
	srv.authCheck = testTokenAuthCheck(secret)
	srv.streamPollInterval = 40 * time.Millisecond
	srv.streamMaxLifetime = 15 * time.Second

	mux := http.NewServeMux()
	path, handler := adminv1connect.NewAdminInboxServiceHandler(srv)
	mux.Handle(path, grpckit.NewGRPCOnlyMiddleware(handler))
	baseURL := startAdminTestH2C(t, mux)

	client := adminv1connect.NewAdminInboxServiceClient(newTestH2CClient(), baseURL, connect.WithGRPC())

	sub1 := contracts.NewUUIDv4()
	sub2 := contracts.NewUUIDv4()
	pool := store.Pool()
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM contact_submissions WHERE id = ANY($1::uuid[])`, []string{sub1, sub2})
	})

	streamCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req := connect.NewRequest(&adminv1.StreamInboxEventsRequest{})
	k, v := makeInternalAuthHeader(t, secret)
	req.Header().Set(k, v)

	stream, err := client.StreamInboxEvents(streamCtx, req)
	if err != nil {
		t.Fatalf("open live stream: %v", err)
	}
	defer func() { _ = stream.Close() }()

	if !stream.Receive() || stream.Msg().GetConnected() == nil {
		t.Fatalf("expected connected frame, err=%v", stream.Err())
	}
	anchorCursor := stream.Msg().GetCursor()

	// Insert two submissions sharing the exact same created_at to verify (created_at, id) tie-breaker ordering.
	sameTS := time.Now().UTC().Add(50 * time.Millisecond).Truncate(time.Microsecond)
	orderedIDs := []string{sub1, sub2}
	if orderedIDs[0] > orderedIDs[1] {
		orderedIDs[0], orderedIDs[1] = orderedIDs[1], orderedIDs[0]
	}
	for _, id := range []string{orderedIDs[1], orderedIDs[0]} {
		if _, err := pool.Exec(
			ctx,
			`INSERT INTO contact_submissions (id, name, email, message, created_at) VALUES ($1::uuid, 'Stream Test', 'stream@example.com', 'Live SSE cursor ordering verification.', $2)`,
			id, sameTS,
		); err != nil {
			t.Fatalf("insert submission %s: %v", id, err)
		}
	}

	gotSubIDs := make([]string, 0, 2)
	for len(gotSubIDs) < 2 {
		if !stream.Receive() {
			t.Fatalf("expected submission_created event, err=%v", stream.Err())
		}
		if created := stream.Msg().GetSubmissionCreated(); created != nil {
			gotSubIDs = append(gotSubIDs, created.GetId())
		}
	}
	if gotSubIDs[0] != orderedIDs[0] || gotSubIDs[1] != orderedIDs[1] {
		t.Fatalf("expected ascending (created_at, id) order %v, got %v", orderedIDs, gotSubIDs)
	}

	// Persist an email delivery update and confirm email_delivery_updated arrives.
	delUpdatedAt := time.Now().UTC().Add(100 * time.Millisecond).Truncate(time.Microsecond)
	if _, err := pool.Exec(
		ctx,
		`INSERT INTO contact_email_deliveries (submission_id, status, delivery_mode, attempt_count, idempotency_key, provider_message_id, sent_at, updated_at)
		 VALUES ($1::uuid, 'sent', 'ai', 1, $2, 're_sse_1', $3, $3)`,
		orderedIDs[0], "contact-thank-you/"+orderedIDs[0], delUpdatedAt,
	); err != nil {
		t.Fatalf("insert delivery: %v", err)
	}

	var gotDelivery *adminv1.InboxEmailDeliveryUpdated
	for gotDelivery == nil {
		if !stream.Receive() {
			t.Fatalf("expected email_delivery_updated event, err=%v", stream.Err())
		}
		gotDelivery = stream.Msg().GetEmailDeliveryUpdated()
	}
	if gotDelivery.GetSubmissionId() != orderedIDs[0] || gotDelivery.GetEmailDelivery().GetStatus() != "sent" {
		t.Fatalf("unexpected delivery event: %+v", gotDelivery)
	}

	// Reconnect from anchorCursor and verify catch-up replays both submissions and the delivery update.
	cancel()
	_ = stream.Close()

	catchupCtx, cancelCatchup := context.WithTimeout(ctx, 5*time.Second)
	defer cancelCatchup()
	req2 := connect.NewRequest(&adminv1.StreamInboxEventsRequest{Cursor: &anchorCursor})
	k2, v2 := makeInternalAuthHeader(t, secret)
	req2.Header().Set(k2, v2)

	stream2, err := client.StreamInboxEvents(catchupCtx, req2)
	if err != nil {
		t.Fatalf("open catchup stream: %v", err)
	}
	defer func() { _ = stream2.Close() }()

	replayedSubs := 0
	replayedDel := 0
	for replayedSubs < 2 || replayedDel < 1 {
		if !stream2.Receive() {
			t.Fatalf("catchup stream ended early: subs=%d del=%d err=%v", replayedSubs, replayedDel, stream2.Err())
		}
		if stream2.Msg().GetSubmissionCreated() != nil {
			replayedSubs++
		}
		if stream2.Msg().GetEmailDeliveryUpdated() != nil {
			replayedDel++
		}
	}
}
