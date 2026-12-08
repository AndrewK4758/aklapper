package main

import (
	"time"

	"github.com/AndrewK4758/aklapper/packages/go/kit/formtoken"
)

// Thin service adapters delegating shared HMAC-SHA256 verification and nonce formatting to
// packages/go/kit/formtoken so portal services enforce identical wire invariants.
const (
	contactTokenVersion    = formtoken.TokenVersion
	defaultContactTokenTTL = formtoken.DefaultTTL
	defaultContactMinDwell = formtoken.DefaultMinDwell
)

type contactTokenConfig struct {
	secret   string
	ttl      time.Duration
	minDwell time.Duration
}

func (c contactTokenConfig) toKit() formtoken.Config {
	return formtoken.Config{
		Secret:   c.secret,
		TTL:      c.ttl,
		MinDwell: c.minDwell,
	}
}

func (c contactTokenConfig) nonceWindow() time.Duration {
	return c.toKit().NonceWindow()
}

func resolveContactTokenConfig(explicitSecret string) (contactTokenConfig, error) {
	cfg, err := formtoken.ResolveConfig(explicitSecret)
	if err != nil {
		return contactTokenConfig{}, err
	}
	return contactTokenConfig{
		secret:   cfg.Secret,
		ttl:      cfg.TTL,
		minDwell: cfg.MinDwell,
	}, nil
}

func contactTokenMAC(secret, payloadB64 string) []byte {
	return formtoken.MAC(secret, payloadB64)
}

func verifyContactFormToken(token string, now time.Time, cfg contactTokenConfig) (string, error) {
	return formtoken.Verify(token, now, cfg.toKit())
}

func buildContactNonceScopeKey(nonceHex string) string {
	return formtoken.NonceScopeKey(nonceHex)
}

func contactTokenRejectionReason(err error) string {
	return formtoken.RejectionReason(err)
}
