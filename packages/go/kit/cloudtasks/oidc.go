package cloudtasks

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultGoogleJWKSURL = "https://www.googleapis.com/oauth2/v3/certs"
	defaultJWKSTTL       = 5 * time.Minute
	minForceRefreshGap   = 10 * time.Second
)

// OIDCVerifier verifies Google RS256 OIDC JWT Bearer tokens using cached JWKS keys.
type OIDCVerifier struct {
	Audience      string
	ExpectedEmail string
	JWKSURL       string
	HTTPClient    *http.Client

	mu              sync.RWMutex
	keys            map[string]*rsa.PublicKey
	expiresAt       time.Time
	lastForceUpdate time.Time
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

type jwtClaims struct {
	Iss           string `json:"iss"`
	Aud           any    `json:"aud"`
	Exp           int64  `json:"exp"`
	Nbf           int64  `json:"nbf"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
}

func (v *OIDCVerifier) httpClient() *http.Client {
	if v != nil && v.HTTPClient != nil {
		return v.HTTPClient
	}
	return &http.Client{Timeout: 5 * time.Second}
}

func (v *OIDCVerifier) jwksURL() string {
	if v != nil && strings.TrimSpace(v.JWKSURL) != "" {
		return strings.TrimSpace(v.JWKSURL)
	}
	return DefaultGoogleJWKSURL
}

// VerifyAuthorizationHeader validates a Bearer RS256 Google OIDC JWT against Audience and ExpectedEmail.
func (v *OIDCVerifier) VerifyAuthorizationHeader(ctx context.Context, authHeader string, now time.Time) error {
	if v == nil {
		return errors.New("oidc verifier is nil")
	}
	expectedEmail := strings.TrimSpace(v.ExpectedEmail)
	if strings.TrimSpace(v.Audience) == "" || expectedEmail == "" {
		return errors.New("oidc verifier missing required audience or expected email")
	}
	expectedAudience, err := CanonicalOIDCAudience(v.Audience)
	if err != nil {
		expectedAudience = strings.TrimRight(strings.TrimSpace(v.Audience), "/")
	}

	rawHeader := strings.TrimSpace(authHeader)
	if len(rawHeader) < 7 || !strings.EqualFold(rawHeader[:7], "Bearer ") {
		return errors.New("missing bearer authorization header")
	}
	token := strings.TrimSpace(rawHeader[7:])
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return errors.New("malformed jwt structure")
	}

	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return errors.New("invalid jwt header encoding")
	}
	var hdr jwtHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return errors.New("invalid jwt header json")
	}
	if hdr.Alg != "RS256" {
		return fmt.Errorf("unsupported jwt alg %q", hdr.Alg)
	}
	if strings.TrimSpace(hdr.Kid) == "" {
		return errors.New("jwt header missing kid")
	}

	pubKey, err := v.getKey(ctx, hdr.Kid, now)
	if err != nil {
		return err
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return errors.New("invalid jwt signature encoding")
	}
	signingInput := parts[0] + "." + parts[1]
	digest := sha256.Sum256([]byte(signingInput))
	if err := rsa.VerifyPKCS1v15(pubKey, crypto.SHA256, digest[:], sigBytes); err != nil {
		return errors.New("jwt rs256 signature verification failed")
	}

	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return errors.New("invalid jwt claims encoding")
	}
	var claims jwtClaims
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return errors.New("invalid jwt claims json")
	}

	if claims.Iss != "https://accounts.google.com" && claims.Iss != "accounts.google.com" {
		return fmt.Errorf("untrusted jwt issuer %q", claims.Iss)
	}
	if !audienceMatches(claims.Aud, expectedAudience) {
		return errors.New("jwt audience mismatch")
	}
	nowUnix := now.Unix()
	if claims.Exp == 0 || nowUnix >= claims.Exp {
		return errors.New("jwt expired")
	}
	if claims.Nbf != 0 && nowUnix < claims.Nbf {
		return errors.New("jwt not yet valid")
	}
	if !claims.EmailVerified {
		return errors.New("jwt email not verified")
	}
	if strings.TrimSpace(claims.Email) != expectedEmail {
		return errors.New("jwt email mismatch")
	}
	return nil
}

func audienceMatches(audClaim any, expected string) bool {
	switch val := audClaim.(type) {
	case string:
		return strings.TrimRight(strings.TrimSpace(val), "/") == expected
	case []any:
		for _, item := range val {
			if s, ok := item.(string); ok && strings.TrimRight(strings.TrimSpace(s), "/") == expected {
				return true
			}
		}
	}
	return false
}

func (v *OIDCVerifier) getKey(ctx context.Context, kid string, now time.Time) (*rsa.PublicKey, error) {
	v.mu.RLock()
	if v.keys != nil && now.Before(v.expiresAt) {
		if k, ok := v.keys[kid]; ok {
			v.mu.RUnlock()
			return k, nil
		}
	}
	v.mu.RUnlock()

	v.mu.Lock()
	defer v.mu.Unlock()

	if v.keys != nil && now.Before(v.expiresAt) {
		if k, ok := v.keys[kid]; ok {
			return k, nil
		}
		// Unknown kid while cache is still fresh: allow bounded key-rotation refresh.
		if !v.lastForceUpdate.IsZero() && now.Sub(v.lastForceUpdate) < minForceRefreshGap {
			return nil, fmt.Errorf("unknown jwks kid %q", kid)
		}
		v.lastForceUpdate = now
	}

	keys, ttl, err := v.fetchJWKS(ctx)
	if err != nil {
		return nil, err
	}
	v.keys = keys
	v.expiresAt = now.Add(ttl)

	k, ok := v.keys[kid]
	if !ok {
		return nil, fmt.Errorf("unknown jwks kid %q", kid)
	}
	return k, nil
}

func (v *OIDCVerifier) fetchJWKS(ctx context.Context) (map[string]*rsa.PublicKey, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.jwksURL(), nil)
	if err != nil {
		return nil, 0, fmt.Errorf("build jwks request: %w", err)
	}
	resp, err := v.httpClient().Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("fetch jwks: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return nil, 0, fmt.Errorf("jwks endpoint returned status %d", resp.StatusCode)
	}

	var parsed struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, 0, fmt.Errorf("decode jwks: %w", err)
	}

	out := make(map[string]*rsa.PublicKey, len(parsed.Keys))
	for _, jwk := range parsed.Keys {
		if jwk.Kty != "RSA" || jwk.Kid == "" || jwk.N == "" || jwk.E == "" {
			continue
		}
		nBytes, err := base64.RawURLEncoding.DecodeString(jwk.N)
		if err != nil {
			continue
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(jwk.E)
		if err != nil {
			continue
		}
		eVal := 0
		for _, b := range eBytes {
			eVal = (eVal << 8) | int(b)
		}
		if eVal <= 0 {
			continue
		}
		out[jwk.Kid] = &rsa.PublicKey{
			N: new(big.Int).SetBytes(nBytes),
			E: eVal,
		}
	}
	if len(out) == 0 {
		return nil, 0, errors.New("jwks contained zero usable rsa keys")
	}

	ttl := parseCacheControlMaxAge(resp.Header.Get("Cache-Control"))
	if ttl <= 0 {
		ttl = defaultJWKSTTL
	}
	return out, ttl, nil
}

func parseCacheControlMaxAge(header string) time.Duration {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(strings.ToLower(part), "max-age=") {
			secs, err := strconv.Atoi(strings.TrimSpace(part[len("max-age="):]))
			if err == nil && secs > 0 {
				return time.Duration(secs) * time.Second
			}
		}
	}
	return 0
}
