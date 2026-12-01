package portalapi_e2e_test

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/AndrewK4758/aklapper/packages/go/kit/contracts"
	portalv1 "github.com/AndrewK4758/aklapper/packages/go/kit/gen/portal/v1"
	"github.com/AndrewK4758/aklapper/packages/go/kit/gen/portal/v1/portalv1connect"
	"github.com/AndrewK4758/aklapper/packages/go/kit/grpckit"
	"github.com/AndrewK4758/aklapper/packages/go/kit/httpkit/e2etest"
	"github.com/AndrewK4758/aklapper/packages/go/kit/internalauth"
	"github.com/jackc/pgx/v5"
)

// mintE2EContactFormToken independently encodes the v1 wire format so the binary's verifier is
// exercised against a black-box client implementation.
func mintE2EContactFormToken(t *testing.T, secret string, issuedAt time.Time) (token, nonceHex string) {
	t.Helper()
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("rand: %v", err)
	}
	nonceHex = hex.EncodeToString(buf)
	payloadB64 := base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(issuedAt.UnixMilli(), 10) + "." + nonceHex))
	keyMAC := hmac.New(sha256.New, []byte(secret))
	keyMAC.Write([]byte("aklapper:contact-form-token:v1"))
	mac := hmac.New(sha256.New, keyMAC.Sum(nil))
	mac.Write([]byte("v1." + payloadB64))
	return "v1." + payloadB64 + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nonceHex
}

func freshE2EContactFormToken(t *testing.T, secret string) string {
	t.Helper()
	token, _ := mintE2EContactFormToken(t, secret, time.Now().Add(-3*time.Second))
	return token
}

func e2eSHA256Prefix(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])[:32]
}

type contactAntiSpamHarness struct {
	t       *testing.T
	secret  string
	client  portalv1connect.ContactServiceClient
	admin   *pgx.Conn
	message string
}

func (h *contactAntiSpamHarness) submit(ctx context.Context, ip, token string) (*connect.Response[portalv1.SubmitContactResponse], error) {
	req := connect.NewRequest(&portalv1.SubmitContactRequest{
		Name:      "Ada Lovelace",
		Email:     "ada@analytical-engine.org",
		Message:   h.message,
		FormToken: &token,
	})
	req.Header().Set(grpckit.MetadataInternalClientIP, signClientIP(h.t, ip, h.secret))
	return h.client.SubmitContact(ctx, req)
}

func (h *contactAntiSpamHarness) seedBucket(ctx context.Context, scopeKey string, turns int, age time.Duration) {
	h.t.Helper()
	if _, err := h.admin.Exec(ctx,
		`INSERT INTO rate_limit_buckets (scope_key, window_start, turns_used, tokens_used)
		 VALUES ($1, $2, $3, 0)
		 ON CONFLICT (scope_key) DO UPDATE SET window_start = EXCLUDED.window_start, turns_used = EXCLUDED.turns_used`,
		scopeKey, time.Now().UTC().Add(-age), turns,
	); err != nil {
		h.t.Fatalf("seed bucket %s: %v", scopeKey, err)
	}
}

func (h *contactAntiSpamHarness) bucketTurns(ctx context.Context, scopeKey string) int {
	h.t.Helper()
	var turns int
	err := h.admin.QueryRow(ctx, `SELECT turns_used FROM rate_limit_buckets WHERE scope_key = $1`, scopeKey).Scan(&turns)
	if err != nil && err != pgx.ErrNoRows {
		h.t.Fatalf("read bucket %s: %v", scopeKey, err)
	}
	return turns
}

func (h *contactAntiSpamHarness) persistedCount(ctx context.Context) int {
	h.t.Helper()
	var count int
	if err := h.admin.QueryRow(ctx, `SELECT count(*) FROM contact_submissions WHERE message = $1`, h.message).Scan(&count); err != nil {
		h.t.Fatalf("count contact submissions: %v", err)
	}
	return count
}

func expectRateLimited(t *testing.T, err error, minRetry, maxRetry int32) {
	t.Helper()
	if connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("expected CodeResourceExhausted, got %v", err)
	}
	env := extractErrorDetail(t, err)
	if env.GetError().GetCode() != contracts.ErrCodeRateLimited || env.GetError().GetStatus() != 429 {
		t.Fatalf("expected 429 ERR_RATE_LIMITED, got %+v", env.GetError())
	}
	if retry := env.GetRetryAfterSeconds(); retry < minRetry || retry > maxRetry {
		t.Fatalf("retry_after_seconds = %d, want within [%d, %d]", retry, minRetry, maxRetry)
	}
}

func TestContactAntiSpamReplayAndMultiWindowLivePG19(t *testing.T) {
	portalDSN := requirePortalDatabaseURL(t)
	adminDSN := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if adminDSN == "" {
		t.Fatal("DATABASE_URL (owner) must be set to seed and verify rate_limit_buckets")
	}
	const testSecret = "portal-api-e2e-antispam-secret-0123456789"
	runID := strings.ReplaceAll(contracts.NewUUIDv4(), "-", "")
	baseURL := e2etest.StartBinary(
		t,
		"../portal-api",
		"PORTAL_DATABASE_URL="+portalDSN,
		"DATABASE_URL=",
		"INTERNAL_AUTH_SECRET="+testSecret,
		"ANALYTICS_DAILY_SALT=portal-api-e2e-antispam-salt-"+runID,
		"AGENSI_SYNC_DISABLED=true",
		"CONTACT_MIN_DWELL_MS=0",
	)

	ctx := context.Background()
	admin, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		t.Fatalf("connect owner DB: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), `DELETE FROM rate_limit_buckets WHERE scope_key = 'contact:global:1h'`)
		_ = admin.Close(context.Background())
	})
	if _, err := admin.Exec(ctx, `DELETE FROM rate_limit_buckets WHERE scope_key = 'contact:global:1h'`); err != nil {
		t.Fatalf("reset global bucket: %v", err)
	}

	h := &contactAntiSpamHarness{
		t:      t,
		secret: testSecret,
		client: portalv1connect.NewContactServiceClient(grpckit.NewH2CClient(), baseURL,
			connect.WithGRPC(),
			connect.WithInterceptors(grpckit.NewClientAuthInterceptor(grpckit.ClientAuthConfig{
				Role:    internalauth.RoleService,
				Subject: "portal-api-e2e-antispam",
				Secret:  testSecret,
			})),
		),
		admin:   admin,
		message: "Anti-spam replay and window verification " + runID,
	}
	// Canonicalize so the hashed bucket keys match the server's normalized client IP (e.g. leading zeros dropped).
	ip := func(suffix string) string {
		return netip.MustParseAddr("2001:db8:" + runID[:4] + ":" + runID[4:8] + "::" + suffix).String()
	}

	t.Run("replayed token is rejected durably without duplicating the submission", func(t *testing.T) {
		token, nonceHex := mintE2EContactFormToken(t, testSecret, time.Now().Add(-3*time.Second))
		if _, err := h.submit(ctx, ip("a1"), token); err != nil {
			t.Fatalf("first submission with fresh token failed: %v", err)
		}
		_, replayErr := h.submit(ctx, ip("a2"), token)
		if connect.CodeOf(replayErr) != connect.CodeInvalidArgument {
			t.Fatalf("expected CodeInvalidArgument on replay, got %v", replayErr)
		}
		env := extractErrorDetail(t, replayErr)
		if env.GetError().GetStatus() != 400 || !strings.Contains(env.GetError().GetMessage(), "already been submitted") {
			t.Fatalf("expected 400 nonce replay message, got %+v", env.GetError())
		}
		if got := h.bucketTurns(ctx, "contact:nonce:"+e2eSHA256Prefix(nonceHex)); got != 2 {
			t.Fatalf("nonce bucket turns_used = %d, want 2", got)
		}
		if got := h.persistedCount(ctx); got != 1 {
			t.Fatalf("persisted submissions = %d, want exactly 1", got)
		}
	})

	t.Run("server-side field errors do not burn the nonce", func(t *testing.T) {
		token := freshE2EContactFormToken(t, testSecret)
		badReq := connect.NewRequest(&portalv1.SubmitContactRequest{
			Name:      "Ada Lovelace",
			Email:     "not-an-email",
			Message:   h.message,
			FormToken: &token,
		})
		badReq.Header().Set(grpckit.MetadataInternalClientIP, signClientIP(t, ip("a9"), testSecret))
		_, badErr := h.client.SubmitContact(ctx, badReq)
		if connect.CodeOf(badErr) != connect.CodeInvalidArgument {
			t.Fatalf("expected CodeInvalidArgument for invalid email, got %v", badErr)
		}
		if len(extractErrorDetail(t, badErr).GetError().GetFieldErrors()["email"].GetMessages()) == 0 {
			t.Fatalf("expected field_errors.email on server-side validation failure")
		}
		if _, err := h.submit(ctx, ip("a9"), token); err != nil {
			t.Fatalf("corrected resubmit with the same token must succeed, got %v", err)
		}
	})

	t.Run("concurrent identical tokens claim the nonce exactly once", func(t *testing.T) {
		token := freshE2EContactFormToken(t, testSecret)
		const racers = 8
		var wg sync.WaitGroup
		results := make(chan error, racers)
		for i := 0; i < racers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, err := h.submit(ctx, ip("b"+strconv.Itoa(i)), token)
				results <- err
			}(i)
		}
		wg.Wait()
		close(results)
		accepted, rejected := 0, 0
		for err := range results {
			switch {
			case err == nil:
				accepted++
			case connect.CodeOf(err) == connect.CodeInvalidArgument:
				rejected++
			default:
				t.Fatalf("unexpected racer error: %v", err)
			}
		}
		if accepted != 1 || rejected != racers-1 {
			t.Fatalf("accepted=%d rejected=%d, want 1/%d", accepted, rejected, racers-1)
		}
	})

	t.Run("per-IP 60-second burst returns 429 with Retry-After", func(t *testing.T) {
		before := h.persistedCount(ctx)
		for i := 0; i < 2; i++ {
			if _, err := h.submit(ctx, ip("c1"), freshE2EContactFormToken(t, testSecret)); err != nil {
				t.Fatalf("submission %d within burst cap failed: %v", i+1, err)
			}
		}
		_, err := h.submit(ctx, ip("c1"), freshE2EContactFormToken(t, testSecret))
		expectRateLimited(t, err, 1, 60)
		if got := h.persistedCount(ctx); got != before+2 {
			t.Fatalf("persisted submissions = %d, want %d", got, before+2)
		}
	})

	t.Run("per-IP hourly cap blocks slow pacing without touching the global bucket", func(t *testing.T) {
		hash := e2eSHA256Prefix(ip("d1"))
		h.seedBucket(ctx, "contact:ip:1h:"+hash, 3, 10*time.Minute)
		globalBefore := h.bucketTurns(ctx, "contact:global:1h")
		_, err := h.submit(ctx, ip("d1"), freshE2EContactFormToken(t, testSecret))
		expectRateLimited(t, err, 2900, 3000)
		if got := h.bucketTurns(ctx, "contact:global:1h"); got != globalBefore {
			t.Fatalf("global bucket moved from %d to %d on a per-IP rejection", globalBefore, got)
		}
	})

	t.Run("per-IP 24-hour cap blocks with a day-scale Retry-After", func(t *testing.T) {
		hash := e2eSHA256Prefix(ip("e1"))
		h.seedBucket(ctx, "contact:ip:24h:"+hash, 6, 5*time.Hour)
		_, err := h.submit(ctx, ip("e1"), freshE2EContactFormToken(t, testSecret))
		expectRateLimited(t, err, 68000, 68400)
	})

	t.Run("site-wide hourly circuit breaker trips for a fresh IP", func(t *testing.T) {
		h.seedBucket(ctx, "contact:global:1h", 25, time.Minute)
		_, err := h.submit(ctx, ip("f1"), freshE2EContactFormToken(t, testSecret))
		expectRateLimited(t, err, 3400, 3600)
	})
}
