package aiask_e2e_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/AndrewK4758/aklapper/packages/go/kit/contracts"
	aiaskv1 "github.com/AndrewK4758/aklapper/packages/go/kit/gen/ai_ask/v1"
	"github.com/AndrewK4758/aklapper/packages/go/kit/gen/ai_ask/v1/ai_askv1connect"
	"github.com/AndrewK4758/aklapper/packages/go/kit/grpckit"
	"github.com/AndrewK4758/aklapper/packages/go/kit/httpkit"
	"github.com/AndrewK4758/aklapper/packages/go/kit/httpkit/e2etest"
	"github.com/AndrewK4758/aklapper/packages/go/kit/internalauth"
	"github.com/AndrewK4758/aklapper/packages/go/kit/llm"
	"github.com/AndrewK4758/aklapper/packages/go/kit/pg"
	"github.com/AndrewK4758/aklapper/packages/go/kit/qdrant"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

func make768Vec(val float32) []float32 {
	v := make([]float32, llm.ExpectedEmbeddingDims)
	for i := range v {
		v[i] = val
	}
	return v
}

func randomUUIDv4(t *testing.T) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("generate random uuid: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func randomRunSuffix(t *testing.T) string {
	t.Helper()
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("generate run suffix: %v", err)
	}
	return hex.EncodeToString(b[:])
}

func guestHeaders(t *testing.T, sub, secret string) map[string]string {
	t.Helper()
	tok, err := internalauth.Sign(internalauth.RoleGuest, sub, time.Minute, secret)
	if err != nil {
		t.Fatalf("sign guest token: %v", err)
	}
	return map[string]string{internalauth.HeaderName: tok}
}

func envWithout(drop ...string) []string {
	blocked := map[string]bool{}
	for _, k := range drop {
		blocked[k] = true
	}
	var out []string
	for _, kv := range os.Environ() {
		idx := strings.IndexByte(kv, '=')
		if idx <= 0 || blocked[kv[:idx]] {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func TestAiAskEndToEnd(t *testing.T) {
	if strings.TrimSpace(os.Getenv("DATABASE_URL")) == "" {
		t.Fatal("DATABASE_URL must be set for ai-ask-e2e (live PG19 strict startup)")
	}

	var embedFail atomic.Bool
	var chatFail atomic.Bool
	var chatModeJD atomic.Bool
	var qdrantEmpty atomic.Bool
	var qdrantLowScore atomic.Bool
	var qdrantStatusFail atomic.Bool

	llmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/embeddings":
			if embedFail.Load() {
				http.Error(w, "embed unavailable", http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"embedding": make768Vec(0.25)}},
			})
		case "/v1/chat/completions":
			if chatFail.Load() {
				http.Error(w, "chat backend error", http.StatusInternalServerError)
				return
			}
			var reqBody map[string]any
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			if reqBody["stream"] == true {
				w.Header().Set("Content-Type", "text/event-stream")
				flusher, _ := w.(http.Flusher)
				_, _ = fmt.Fprint(w, "data: {\"model\":\"e2e-chat\",\"choices\":[{\"delta\":{\"content\":\"Grounded stream Pro\"}}]}\n\n")
				flusher.Flush()
				_, _ = fmt.Fprint(w, "data: {\"model\":\"e2e-chat\",\"choices\":[{\"delta\":{\"content\":\"ject-Mercury-NDA answer.\"},\"finish_reason\":\"stop\"}]}\n\n")
				flusher.Flush()
				_, _ = fmt.Fprint(w, "data: {\"model\":\"e2e-chat\",\"choices\":[],\"usage\":{\"total_tokens\":57}}\n\n")
				flusher.Flush()
				_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
				flusher.Flush()
				return
			}
			content := "Grounded answer citing Portfolio Architecture."
			if chatModeJD.Load() {
				content = `{"answer":"Strong match for Go microservices and React SSR.","matchScore":88,"strengths":["Go microservices on GKE","PostgreSQL 19 & Qdrant RAG"],"gaps":["Rust embedded experience not indexed"]}`
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]any{"content": content}}},
				"usage":   map[string]any{"total_tokens": 42},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(llmServer.Close)

	var prunedCount atomic.Int32
	qdrantServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/collections/portfolio_docs":
			if qdrantStatusFail.Load() {
				http.Error(w, "qdrant secret internal connection error", http.StatusBadGateway)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result": map[string]any{
					"status":       "green",
					"points_count": 3,
					"config": map[string]any{
						"params": map[string]any{
							"vectors": map[string]any{
								"size":     llm.ExpectedEmbeddingDims,
								"distance": "Cosine",
							},
						},
					},
				},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/collections/portfolio_docs":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"result":true}`))
		case r.Method == http.MethodPut && r.URL.Path == "/collections/portfolio_docs/points":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/collections/portfolio_docs/points/scroll":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result": map[string]any{
					"points":           []map[string]any{{"id": qdrant.PortfolioPointID("stale-e2e-point", 0)}},
					"next_page_offset": nil,
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/collections/portfolio_docs/points/delete":
			var body struct {
				Points []any `json:"points"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			prunedCount.Add(int32(len(body.Points)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/collections/portfolio_docs/points/search":
			if qdrantEmpty.Load() {
				_ = json.NewEncoder(w).Encode(map[string]any{"result": []any{}})
				return
			}
			score := 0.94
			if qdrantLowScore.Load() {
				score = 0.22
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result": []map[string]any{{
					"id":    qdrant.PortfolioPointID("curated:architecture", 0),
					"score": score,
					"payload": map[string]any{
						"docId":    "curated:architecture",
						"title":    "Portfolio Architecture",
						"snippet":  "Monorepo built with Go, Node 26, React Router SSR, Kubernetes GKE, and PostgreSQL 19.",
						"category": "architecture",
					},
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(qdrantServer.Close)

	const secret = "e2e-ai-ask-secret"
	runSuffix := randomRunSuffix(t)
	baseURL := e2etest.StartBinary(
		t,
		"../ai-ask",
		"APP_ENV=production",
		"AI_PROVIDER=local",
		"INTERNAL_AUTH_SECRET="+secret,
		"GRPC_PORT=",
		"AI_PRIVACY_DENYLIST=[\"Project-Mercury-NDA\"]",
		"DOSSIER_PRIVACY_DENYLIST=",
		"VERTEX_THINKING_LEVEL=",
		"VERTEX_THINKING_BUDGET=",
		"AI_DEV_UNLIMITED=true",
		"LOCAL_LLM_BASE_URL="+llmServer.URL+"/v1",
		"LOCAL_LLM_CHAT_MODEL=e2e-chat",
		"LOCAL_LLM_EMBED_MODEL=embedding",
		"QDRANT_URL="+qdrantServer.URL,
	)

	t.Run("Binary fails closed on empty DATABASE_URL or production missing INTERNAL_AUTH_SECRET", func(t *testing.T) {
		absDir, err := filepath.Abs("../ai-ask")
		if err != nil {
			t.Fatalf("resolve ../ai-ask: %v", err)
		}
		binPath := filepath.Join(t.TempDir(), "ai-ask-strict-check")
		c := exec.Command("go", "build", "-o", binPath, ".")
		c.Dir = absDir
		if o, buildErr := c.CombinedOutput(); buildErr != nil {
			t.Fatalf("build strict binary: %v\n%s", buildErr, string(o))
		}

		noDB := exec.Command(binPath)
		noDB.Env = append(envWithout("DATABASE_URL"), "DATABASE_URL=", "APP_ENV=production", "INTERNAL_AUTH_SECRET="+secret)
		if _, err := noDB.CombinedOutput(); err == nil {
			t.Fatal("expected ai-ask startup failure when DATABASE_URL is empty")
		}

		noSecret := exec.Command(binPath)
		noSecret.Env = append(envWithout("INTERNAL_AUTH_SECRET"), "APP_ENV=production", "INTERNAL_AUTH_SECRET=")
		if _, err := noSecret.CombinedOutput(); err == nil {
			t.Fatal("expected ai-ask startup failure when APP_ENV=production and INTERNAL_AUTH_SECRET empty")
		}
	})

	t.Run("GET /health, /healthz, and /v1/ask/status enforce signed internal auth and return healthy and redacted 503", func(t *testing.T) {
		resH, healthH := e2etest.DoJSON[httpkit.HealthResponse](t, http.MethodGet, baseURL+"/health", nil, nil)
		if resH.StatusCode != http.StatusOK || !healthH.OK || healthH.Service != "ai-ask" {
			t.Fatalf("unexpected health (%d): %+v", resH.StatusCode, healthH)
		}
		res, health := e2etest.DoJSON[httpkit.HealthResponse](t, http.MethodGet, baseURL+"/healthz", nil, nil)
		if res.StatusCode != http.StatusOK || !health.OK || health.Service != "ai-ask" {
			t.Fatalf("unexpected healthz (%d): %+v", res.StatusCode, health)
		}

		resUnauth, _ := e2etest.DoJSON[httpkit.ErrorResponse](t, http.MethodGet, baseURL+"/v1/ask/status", nil, nil)
		if resUnauth.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 without internal auth header, got %d", resUnauth.StatusCode)
		}

		serviceTok, err := internalauth.Sign(internalauth.RoleService, "e2e-portal", time.Minute, secret)
		if err != nil {
			t.Fatalf("sign service token: %v", err)
		}
		serviceHeaders := map[string]string{internalauth.HeaderName: serviceTok}

		resS, out := e2etest.DoJSON[contracts.AskServiceStatus](t, http.MethodGet, baseURL+"/v1/ask/status", nil, serviceHeaders)
		if resS.StatusCode != http.StatusOK || out.Status != "ready" || !out.PGConnected {
			t.Fatalf("unexpected status (%d): %+v", resS.StatusCode, out)
		}

		qdrantStatusFail.Store(true)
		defer qdrantStatusFail.Store(false)
		res503, body := e2etest.DoRequest(t, http.MethodGet, baseURL+"/v1/ask/status", nil, serviceHeaders)
		if res503.StatusCode != http.StatusServiceUnavailable || strings.Contains(string(body), "secret internal connection") {
			t.Fatalf("expected redacted 503 status, got (%d): %s", res503.StatusCode, string(body))
		}
	})

	t.Run("POST /v1/ask/reindex indexes 768-dim UUIDv5 points with admin auth", func(t *testing.T) {
		resF, _ := e2etest.DoRequest(t, http.MethodPost, baseURL+"/v1/ask/reindex", nil, nil)
		if resF.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403, got %d", resF.StatusCode)
		}

		tok, _ := internalauth.Sign(internalauth.RoleAdmin, "e2e-admin", time.Minute, secret)
		resOK, out := e2etest.DoJSON[map[string]any](
			t, http.MethodPost, baseURL+"/v1/ask/reindex", nil, map[string]string{internalauth.HeaderName: tok},
		)
		if resOK.StatusCode != http.StatusOK || int(out["vectorSize"].(float64)) != llm.ExpectedEmbeddingDims {
			t.Fatalf("unexpected reindex (%d): %+v", resOK.StatusCode, out)
		}
		if prunedCount.Load() != 1 {
			t.Fatalf("expected 1 stale point pruned in E2E reindex, got %d", prunedCount.Load())
		}
	})

	t.Run("POST /v1/ask authenticates, grounds QA & JD Match, polls /v1/ask/turns/:id, and fails closed 502 on backend failure", func(t *testing.T) {
		resUnauth, _ := e2etest.DoJSON[contracts.PublicAppError](
			t, http.MethodPost, baseURL+"/v1/ask", map[string]string{"question": "What stack?"}, nil,
		)
		if resUnauth.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 without X-Internal-Auth, got %d", resUnauth.StatusCode)
		}

		attemptQA := randomUUIDv4(t)
		headers := guestHeaders(t, "e2e-qa-guest-"+runSuffix, secret)
		resQA, outQA := e2etest.DoJSON[contracts.AskResponse](
			t, http.MethodPost, baseURL+"/v1/ask",
			map[string]string{"mode": "qa", "attemptId": attemptQA, "question": "What stack powers this portfolio?"},
			headers,
		)
		if resQA.StatusCode != http.StatusOK || !outQA.Grounded || outQA.TokensUsed != 42 || outQA.Quota == nil || outQA.Quota.TokensUsed != 42 {
			t.Fatalf("unexpected QA response (%d): %+v", resQA.StatusCode, outQA)
		}

		// Recovery GET /v1/ask/turns/:attemptId returns completed turn without extra debit
		resPoll, pollOut := e2etest.DoJSON[contracts.AskTurnState](
			t, http.MethodGet, baseURL+"/v1/ask/turns/"+attemptQA, nil, headers,
		)
		if resPoll.StatusCode != http.StatusOK || pollOut.Status != contracts.TurnStatusCompleted || pollOut.Response == nil {
			t.Fatalf("unexpected turn lookup (%d): %+v", resPoll.StatusCode, pollOut)
		}

		// AI JD Match
		chatModeJD.Store(true)
		defer chatModeJD.Store(false)
		resJD, outJD := e2etest.DoJSON[contracts.AskResponse](
			t, http.MethodPost, baseURL+"/v1/ask",
			map[string]string{"mode": "jd_match", "jobDescription": "Principal engineer building Go microservices on GKE with React SSR and PostgreSQL."},
			guestHeaders(t, "e2e-jd-guest-"+runSuffix, secret),
		)
		if resJD.StatusCode != http.StatusOK || !outJD.Grounded || outJD.MatchScore == nil || *outJD.MatchScore != 88 {
			t.Fatalf("unexpected JD response (%d): %+v", resJD.StatusCode, outJD)
		}

		// Upstream failure -> HTTP 502 (not 200 abstention) + quota refund
		embedFail.Store(true)
		failHeaders := guestHeaders(t, "e2e-fail-guest-"+runSuffix, secret)
		resFail, failErr := e2etest.DoJSON[contracts.PublicAppError](
			t, http.MethodPost, baseURL+"/v1/ask",
			map[string]string{"mode": "qa", "question": "Should fail closed 502"},
			failHeaders,
		)
		embedFail.Store(false)
		if resFail.StatusCode != http.StatusBadGateway || failErr.Code != contracts.ErrCodeUpstreamUnavailable {
			t.Fatalf("expected 502 PublicAppError on embed error, got (%d): %+v", resFail.StatusCode, failErr)
		}
		_ = pg.DefaultAskTurnReserveTokens // compile check that pg kit aligns cleanly
	})

	t.Run("POST /v1/ask enforces guest session 10-turn quota with HTTP 429", func(t *testing.T) {
		headers := guestHeaders(t, "e2e-quota-guest-"+runSuffix, secret)
		for i := range 10 {
			res, _ := e2etest.DoJSON[contracts.AskResponse](
				t, http.MethodPost, baseURL+"/v1/ask",
				map[string]string{"question": "Check quota turn tracking"},
				headers,
			)
			if res.StatusCode != http.StatusOK {
				t.Fatalf("turn %d expected 200, got %d", i+1, res.StatusCode)
			}
		}
		resOver, body := e2etest.DoJSON[map[string]any](
			t, http.MethodPost, baseURL+"/v1/ask",
			map[string]string{"question": "Eleventh turn rejected"},
			headers,
		)
		if resOver.StatusCode != http.StatusTooManyRequests || body["quota"] == nil {
			t.Fatalf("expected 429 with quota, got (%d): %+v", resOver.StatusCode, body)
		}
	})

	t.Run("Single-port $PORT multiplexes legacy HTTP SSE, ConnectRPC AskService, and native grpc-go Health/Check", func(t *testing.T) {
		headers := guestHeaders(t, "e2e-stream-guest-"+runSuffix, secret)
		headers["Content-Type"] = "application/json"
		resSSE, rawSSE := e2etest.DoRequest(
			t, http.MethodPost, baseURL+"/v1/ask/stream",
			[]byte(`{"mode":"qa","question":"Stream grounded architecture summary"}`),
			headers,
		)
		sseText := string(rawSSE)
		if resSSE.StatusCode != http.StatusOK || resSSE.Header.Get("Connection") != "" {
			t.Fatalf("unexpected SSE status=%d conn=%q body=%s", resSSE.StatusCode, resSSE.Header.Get("Connection"), sseText)
		}
		if strings.Contains(sseText, "Project-Mercury-NDA") || !strings.Contains(sseText, "[REDACTED]") || !strings.Contains(sseText, "event: done") {
			t.Fatalf("expected redacted SSE stream with done event, got:\n%s", sseText)
		}

		// Native google.golang.org/grpc client wire interoperability against single-port h2c Health/Check.
		parsedBase, err := url.Parse(baseURL)
		if err != nil {
			t.Fatalf("parse baseURL: %v", err)
		}
		conn, err := grpc.NewClient(
			parsedBase.Host,
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		)
		if err != nil {
			t.Fatalf("dial live single-port gRPC: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close() })

		hc := healthpb.NewHealthClient(conn)
		hRes, err := hc.Check(context.Background(), &healthpb.HealthCheckRequest{Service: "ai_ask.v1.AskService"})
		if err != nil || hRes.GetStatus() != healthpb.HealthCheckResponse_SERVING {
			t.Fatalf("live single-port gRPC health check failed: res=%v err=%v", hRes, err)
		}

		// ConnectRPC gRPC client over single-port h2c.
		h2cHTTP := grpckit.NewH2CClient()
		t.Cleanup(h2cHTTP.CloseIdleConnections)
		cfg := grpckit.ClientAuthConfig{Role: internalauth.RoleGuest, Subject: "e2e-grpc-guest-" + runSuffix, Secret: secret, TTL: time.Minute}
		askClient := ai_askv1connect.NewAskServiceClient(
			h2cHTTP,
			baseURL,
			connect.WithGRPC(),
			connect.WithInterceptors(grpckit.NewClientAuthInterceptor(cfg)),
		)

		attemptStream := randomUUIDv4(t)
		st, err := askClient.StreamAsk(context.Background(), connect.NewRequest(&aiaskv1.StreamAskRequest{
			Mode: "qa", AttemptId: attemptStream, Question: "Stream over single-port gRPC",
		}))
		if err != nil {
			t.Fatalf("live gRPC StreamAsk: %v", err)
		}
		defer func() { _ = st.Close() }()
		var deltaBuf strings.Builder
		var gotStatus, gotDone bool
		for st.Receive() {
			ch := st.Msg()
			if ch.GetStatus() != nil {
				gotStatus = true
			}
			if d := ch.GetDelta(); d != nil {
				deltaBuf.WriteString(d.GetText())
			}
			if done := ch.GetDone(); done != nil {
				gotDone = done.GetGrounded() && done.GetTokensUsed() >= 57
			}
		}
		if st.Err() != nil {
			t.Fatalf("gRPC StreamAsk err: %v", st.Err())
		}
		if !gotStatus || !gotDone || strings.Contains(deltaBuf.String(), "Project-Mercury-NDA") || !strings.Contains(deltaBuf.String(), "[REDACTED]") {
			t.Fatalf("unexpected live gRPC stream output: gotStatus=%v gotDone=%v text=%q", gotStatus, gotDone, deltaBuf.String())
		}

		// Unary Ask, GetTurn, GetAskStatus, and admin Reindex over single-port gRPC.
		turnRes, err := askClient.GetTurn(context.Background(), connect.NewRequest(&aiaskv1.GetTurnRequest{AttemptId: attemptStream}))
		if err != nil || turnRes.Msg.GetStatus() != contracts.TurnStatusCompleted {
			t.Fatalf("live gRPC GetTurn failed: %+v err=%v", turnRes, err)
		}
		unaryRes, err := askClient.Ask(context.Background(), connect.NewRequest(&aiaskv1.AskRequest{
			Mode: "qa", Question: "Unary Ask over single-port gRPC",
		}))
		if err != nil || unaryRes.Msg.GetCompleted() == nil || !unaryRes.Msg.GetCompleted().GetGrounded() {
			t.Fatalf("live gRPC unary Ask failed: %+v err=%v", unaryRes, err)
		}
		adminClient := ai_askv1connect.NewAskServiceClient(
			h2cHTTP,
			baseURL,
			connect.WithGRPC(),
			connect.WithInterceptors(grpckit.NewClientAuthInterceptor(grpckit.ClientAuthConfig{
				Role: internalauth.RoleAdmin, Subject: "e2e-admin-grpc", Secret: secret, TTL: time.Minute,
			})),
		)
		reindexRes, err := adminClient.Reindex(context.Background(), connect.NewRequest(&aiaskv1.ReindexRequest{}))
		if err != nil || reindexRes.Msg.GetVectorSize() != llm.ExpectedEmbeddingDims {
			t.Fatalf("live gRPC admin Reindex failed: %+v err=%v", reindexRes, err)
		}
	})

	t.Run("Single-port Cloud Run mode starts cleanly when GRPC_PORT is empty", func(t *testing.T) {
		singleURL := e2etest.StartBinary(
			t,
			"../ai-ask",
			"APP_ENV=production",
			"AI_PROVIDER=local",
			"INTERNAL_AUTH_SECRET="+secret,
			"GRPC_PORT=",
			"DOSSIER_PRIVACY_DENYLIST=",
			"VERTEX_THINKING_LEVEL=",
			"VERTEX_THINKING_BUDGET=",
			"LOCAL_LLM_BASE_URL="+llmServer.URL+"/v1",
			"QDRANT_URL="+qdrantServer.URL,
		)
		res, health := e2etest.DoJSON[httpkit.HealthResponse](t, http.MethodGet, singleURL+"/healthz", nil, nil)
		if res.StatusCode != http.StatusOK || !health.OK {
			t.Fatalf("expected single-port Cloud Run mode healthy, got %d %+v", res.StatusCode, health)
		}

		// Production Cloud Run binary must fail closed (401) on unauthenticated contact-thank-you task callbacks.
		resUnauthTask, _ := e2etest.DoRequest(
			t,
			http.MethodPost,
			singleURL+"/internal/tasks/contact-thank-you",
			[]byte(`{"submissionId":"00000000-0000-4000-8000-000000000001","correlationId":"e2e-prod-unauth"}`),
			map[string]string{"Content-Type": "application/json"},
		)
		if resUnauthTask.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 on unauthenticated production /internal/tasks/contact-thank-you, got %d", resUnauthTask.StatusCode)
		}
	})

	t.Run("POST /internal/tasks/contact-thank-you transitions seeded delivery to skipped_unconfigured when Resend is unset", func(t *testing.T) {
		ctx := context.Background()
		store, err := pg.OpenFromEnvStrict(ctx)
		if err != nil {
			t.Fatalf("pg.OpenFromEnvStrict: %v", err)
		}
		defer store.Close()

		subRec, _, err := store.InsertContactSubmissionNoReturning(ctx, pg.ContactSubmissionInsertInput{
			Name:    "Ada Lovelace",
			Email:   "ada.e2e@example.com",
			Message: "Testing end-to-end contact thank-you callback on live ai-ask binary.",
		})
		if err != nil {
			t.Fatalf("seed contact_submissions: %v", err)
		}
		subID := subRec.ID
		resSlot, err := store.ReserveContactEmailSlotTx(ctx, pg.ReserveContactEmailInput{
			SubmissionID:   subID,
			IdempotencyKey: "contact-thank-you/" + subID,
			IPKey:          "contact_email:ip:e2e-ai-ask-" + subID,
			RecipientKey:   "contact_email:rcpt:e2e-ai-ask-" + subID,
			DayKey:         "contact_email:day:" + time.Now().UTC().Format("2006-01-02"),
			Now:            time.Now().UTC(),
		})
		if err != nil || !resSlot.Allowed {
			t.Fatalf("ReserveContactEmailSlotTx failed: res=%+v err=%v", resSlot, err)
		}

		devURL := e2etest.StartBinary(
			t,
			"../ai-ask",
			"APP_ENV=development",
			"AI_PROVIDER=local",
			"INTERNAL_AUTH_SECRET="+secret,
			"GRPC_PORT=",
			"DOSSIER_PRIVACY_DENYLIST=",
			"RESEND_API_KEY=",
			"CONTACT_EMAIL_FROM=",
			"CONTACT_EMAIL_OWNER_TO=",
			"LOCAL_LLM_BASE_URL="+llmServer.URL+"/v1",
			"QDRANT_URL="+qdrantServer.URL,
		)
		serviceTok, err := internalauth.Sign(internalauth.RoleService, "e2e-portal", time.Minute, secret)
		if err != nil {
			t.Fatalf("sign service token: %v", err)
		}
		payload := fmt.Sprintf(`{"submissionId":%q,"correlationId":"e2e-task-corr"}`, subID)
		resTask, body := e2etest.DoRequest(
			t,
			http.MethodPost,
			devURL+"/internal/tasks/contact-thank-you",
			[]byte(payload),
			map[string]string{
				"Content-Type":          "application/json",
				internalauth.HeaderName: serviceTok,
			},
		)
		if resTask.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 on non-prod unconfigured contact-thank-you callback, got %d: %s", resTask.StatusCode, string(body))
		}
		var gotStatus, gotMode string
		if err := store.Pool().QueryRow(ctx, `SELECT status, delivery_mode FROM contact_email_deliveries WHERE submission_id = $1::uuid`, subID).Scan(&gotStatus, &gotMode); err != nil {
			t.Fatalf("query contact_email_deliveries: %v", err)
		}
		if gotStatus != pg.ContactEmailStatusSkippedUnconfigured || gotMode != pg.ContactEmailModeNone {
			t.Fatalf("expected skipped_unconfigured/none after unconfigured callback, got status=%q mode=%q", gotStatus, gotMode)
		}
	})
}
