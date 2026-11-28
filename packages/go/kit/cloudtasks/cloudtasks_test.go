package cloudtasks

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestEnqueueContactThankYouBuildsPIIFreeTaskAndCanonicalAudience(t *testing.T) {
	var capturedPath string
	var capturedBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedPath = r.URL.Path
		if r.Header.Get("Authorization") != "Bearer test-oauth-token" {
			t.Errorf("missing bearer token: %q", r.Header.Get("Authorization"))
		}
		_ = json.NewDecoder(r.Body).Decode(&capturedBody)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"name":"projects/p/locations/us-central1/queues/q/tasks/contact-thank-you-sub-1"}`))
	}))
	defer srv.Close()

	client := &Client{
		QueuePath:           "contact-thank-you-email",
		ProjectID:           "games-424800",
		Region:              "us-central1",
		TargetURL:           "https://ai-ask.example.run.app/",
		ServiceAccountEmail: "tasks-invoker@games-424800.iam.gserviceaccount.com",
		BaseURL:             srv.URL,
		AccessToken:         "test-oauth-token",
		HTTPClient:          srv.Client(),
	}

	err := client.EnqueueContactThankYou(context.Background(), TaskPayload{
		SubmissionID:  "11111111-2222-3333-4444-555555555555",
		CorrelationID: "corr-xyz",
	})
	if err != nil {
		t.Fatalf("EnqueueContactThankYou failed: %v", err)
	}
	wantPath := "/projects/games-424800/locations/us-central1/queues/contact-thank-you-email/tasks"
	if capturedPath != wantPath {
		t.Fatalf("capturedPath=%q, want %q", capturedPath, wantPath)
	}
	taskObj := capturedBody["task"].(map[string]any)
	httpReq := taskObj["httpRequest"].(map[string]any)
	if httpReq["url"] != "https://ai-ask.example.run.app/internal/tasks/contact-thank-you" {
		t.Fatalf("unexpected task url: %#v", httpReq["url"])
	}
	oidc := httpReq["oidcToken"].(map[string]any)
	if oidc["audience"] != "https://ai-ask.example.run.app" {
		t.Fatalf("expected canonical trimmed root audience, got %#v", oidc["audience"])
	}
	if oidc["serviceAccountEmail"] != "tasks-invoker@games-424800.iam.gserviceaccount.com" {
		t.Fatalf("unexpected serviceAccountEmail: %#v", oidc["serviceAccountEmail"])
	}
	rawBody, err := base64.StdEncoding.DecodeString(httpReq["body"].(string))
	if err != nil {
		t.Fatalf("decode task body: %v", err)
	}
	var payloadMap map[string]any
	if err := json.Unmarshal(rawBody, &payloadMap); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if len(payloadMap) != 2 || payloadMap["submissionId"] != "11111111-2222-3333-4444-555555555555" || payloadMap["correlationId"] != "corr-xyz" {
		t.Fatalf("expected strictly PII-free 2-field payload, got %#v", payloadMap)
	}
}

func TestEnqueueContactThankYouTreats409AlreadyExistsAsIdempotentSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"status":"ALREADY_EXISTS"}}`))
	}))
	defer srv.Close()

	client := &Client{
		QueuePath:           "projects/games-424800/locations/us-central1/queues/contact-thank-you-email",
		TargetURL:           "https://ai-ask.example.run.app",
		ServiceAccountEmail: "tasks-invoker@games-424800.iam.gserviceaccount.com",
		BaseURL:             srv.URL,
		AccessToken:         "test-token",
		HTTPClient:          srv.Client(),
	}
	if err := client.EnqueueContactThankYou(context.Background(), TaskPayload{
		SubmissionID:  "sub-dup",
		CorrelationID: "corr-dup",
	}); err != nil {
		t.Fatalf("expected 409 ALREADY_EXISTS to succeed idempotently, got %v", err)
	}
}

func signTestRS256JWT(t *testing.T, key *rsa.PrivateKey, kid, alg string, claims map[string]any) string {
	t.Helper()
	hdrBytes, _ := json.Marshal(map[string]string{"alg": alg, "typ": "JWT", "kid": kid})
	clmBytes, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." + base64.RawURLEncoding.EncodeToString(clmBytes)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestOIDCVerifierRS256ValidationAndFailClosed(t *testing.T) {
	privKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	pub := &privKey.PublicKey
	jwksPayload, _ := json.Marshal(map[string]any{
		"keys": []map[string]any{
			{
				"kty": "RSA",
				"alg": "RS256",
				"use": "sig",
				"kid": "key-1",
				"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
			},
		},
	})
	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwksPayload)
	}))
	defer jwksSrv.Close()

	now := time.Date(2026, 11, 28, 17, 0, 0, 0, time.UTC)
	verifier := &OIDCVerifier{
		Audience:      "https://ai-ask.example.run.app/",
		ExpectedEmail: "tasks-invoker@games-424800.iam.gserviceaccount.com",
		JWKSURL:       jwksSrv.URL,
		HTTPClient:    jwksSrv.Client(),
	}

	validToken := signTestRS256JWT(t, privKey, "key-1", "RS256", map[string]any{
		"iss":            "https://accounts.google.com",
		"aud":            "https://ai-ask.example.run.app",
		"exp":            now.Add(5 * time.Minute).Unix(),
		"iat":            now.Add(-1 * time.Minute).Unix(),
		"email":          "tasks-invoker@games-424800.iam.gserviceaccount.com",
		"email_verified": true,
	})
	if err := verifier.VerifyAuthorizationHeader(context.Background(), "Bearer "+validToken, now); err != nil {
		t.Fatalf("expected valid OIDC JWT to pass, got %v", err)
	}

	// Fail closed on missing Audience or ExpectedEmail
	emptyVerifier := &OIDCVerifier{JWKSURL: jwksSrv.URL, HTTPClient: jwksSrv.Client()}
	if err := emptyVerifier.VerifyAuthorizationHeader(context.Background(), "Bearer "+validToken, now); err == nil {
		t.Fatal("expected fail-closed error when Audience/ExpectedEmail empty")
	}

	badCases := []struct {
		name  string
		token string
	}{
		{
			"expired token",
			signTestRS256JWT(t, privKey, "key-1", "RS256", map[string]any{
				"iss": "https://accounts.google.com", "aud": "https://ai-ask.example.run.app",
				"exp": now.Add(-1 * time.Minute).Unix(), "email": verifier.ExpectedEmail, "email_verified": true,
			}),
		},
		{
			"wrong audience",
			signTestRS256JWT(t, privKey, "key-1", "RS256", map[string]any{
				"iss": "https://accounts.google.com", "aud": "https://other.run.app",
				"exp": now.Add(5 * time.Minute).Unix(), "email": verifier.ExpectedEmail, "email_verified": true,
			}),
		},
		{
			"wrong email",
			signTestRS256JWT(t, privKey, "key-1", "RS256", map[string]any{
				"iss": "https://accounts.google.com", "aud": "https://ai-ask.example.run.app",
				"exp": now.Add(5 * time.Minute).Unix(), "email": "other@example.com", "email_verified": true,
			}),
		},
		{
			"unverified email",
			signTestRS256JWT(t, privKey, "key-1", "RS256", map[string]any{
				"iss": "https://accounts.google.com", "aud": "https://ai-ask.example.run.app",
				"exp": now.Add(5 * time.Minute).Unix(), "email": verifier.ExpectedEmail, "email_verified": false,
			}),
		},
		{
			"wrong alg",
			signTestRS256JWT(t, privKey, "key-1", "HS256", map[string]any{
				"iss": "https://accounts.google.com", "aud": "https://ai-ask.example.run.app",
				"exp": now.Add(5 * time.Minute).Unix(), "email": verifier.ExpectedEmail, "email_verified": true,
			}),
		},
		{
			"tampered signature",
			validToken[:strings.LastIndex(validToken, ".")+1] + "AAAA",
		},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := verifier.VerifyAuthorizationHeader(context.Background(), "Bearer "+tc.token, now); err == nil {
				t.Fatalf("expected rejection for %s", tc.name)
			}
		})
	}
}
