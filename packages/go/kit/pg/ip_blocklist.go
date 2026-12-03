package pg

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrInvalidCIDR = errors.New("invalid IP address or CIDR block")

type IPBlockRule struct {
	ID        int32
	CIDR      string
	Reason    string
	Source    string
	CreatedBy *string
	ExpiresAt *time.Time
	HitCount  int32
	LastHitAt *time.Time
	CreatedAt time.Time
}

// NormalizeCIDRInput parses either a bare IP address (converting IPv4 to /32 and IPv6 to /128)
// or a CIDR prefix, returning the canonical masked prefix string.
func NormalizeCIDRInput(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ErrInvalidCIDR
	}
	if strings.Contains(trimmed, "/") {
		prefix, err := netip.ParsePrefix(trimmed)
		if err != nil {
			return "", fmt.Errorf("%w: %s", ErrInvalidCIDR, trimmed)
		}
		return prefix.Masked().String(), nil
	}
	addr, err := netip.ParseAddr(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrInvalidCIDR, trimmed)
	}
	addr = addr.Unmap()
	return netip.PrefixFrom(addr, addr.BitLen()).String(), nil
}

// ListActiveIPBlockCIDRs returns all non-expired CIDR strings from ip_blocklist.
func (s *Store) ListActiveIPBlockCIDRs(ctx context.Context) ([]string, error) {
	store := s
	if store == nil || store.pool == nil {
		return nil, nil
	}
	rows, err := store.pool.Query(
		ctx,
		`SELECT cidr::text
		 FROM ip_blocklist
		 WHERE expires_at IS NULL OR expires_at > now()
		 ORDER BY id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	cidrs := make([]string, 0)
	for rows.Next() {
		var c string
		if scanErr := rows.Scan(&c); scanErr != nil {
			return nil, scanErr
		}
		cidrs = append(cidrs, c)
	}
	return cidrs, rows.Err()
}

// IsIPBlocked checks whether clientIP matches any active CIDR rule in ip_blocklist.
func (s *Store) IsIPBlocked(ctx context.Context, clientIP string) (bool, string, error) {
	store := s
	if store == nil || store.pool == nil {
		return false, "", nil
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(clientIP))
	if err != nil {
		return false, "", nil
	}
	var matchedCIDR string
	queryErr := store.pool.QueryRow(
		ctx,
		`SELECT cidr::text
		 FROM ip_blocklist
		 WHERE (expires_at IS NULL OR expires_at > now())
		   AND cidr >>= $1::inet
		 ORDER BY masklen(cidr) DESC
		 LIMIT 1`,
		addr.Unmap().String(),
	).Scan(&matchedCIDR)
	if errors.Is(queryErr, pgx.ErrNoRows) {
		return false, "", nil
	}
	if queryErr != nil {
		return false, "", queryErr
	}
	return true, matchedCIDR, nil
}

// RecordBlockedIPHit increments hit_count and updates last_hit_at for a matched CIDR rule.
func (s *Store) RecordBlockedIPHit(ctx context.Context, matchedCIDR string) (bool, error) {
	store := s
	if store == nil || store.pool == nil {
		return false, nil
	}
	norm, err := NormalizeCIDRInput(matchedCIDR)
	if err != nil {
		return false, nil
	}
	tag, err := store.pool.Exec(
		ctx,
		`UPDATE ip_blocklist
		 SET hit_count = hit_count + 1,
		     last_hit_at = now(),
		     updated_at = now()
		 WHERE cidr = $1::cidr`,
		norm,
	)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// AutoBlockIPOnAbuse inserts or refreshes a time-boxed single-IP block when automated abuse is detected.
func (s *Store) AutoBlockIPOnAbuse(ctx context.Context, clientIP, reason string, ttl time.Duration) error {
	store := s
	if store == nil || store.pool == nil {
		return nil
	}
	norm, err := NormalizeCIDRInput(clientIP)
	if err != nil {
		return nil
	}
	expiresAt := time.Now().UTC().Add(ttl)
	_, err = store.pool.Exec(
		ctx,
		`INSERT INTO ip_blocklist (cidr, reason, source, created_by, expires_at, updated_at)
		 VALUES ($1::cidr, $2, 'auto_contact_abuse', 'system', $3, now())
		 ON CONFLICT (cidr) DO UPDATE SET
		   expires_at = CASE
		     WHEN ip_blocklist.expires_at IS NULL THEN NULL
		     ELSE GREATEST(ip_blocklist.expires_at, EXCLUDED.expires_at)
		   END,
		   updated_at = now()`,
		norm,
		stripNulString(reason),
		expiresAt,
	)
	return err
}

// ListIPBlockRules returns all rules ordered by active status and hit count for the Admin UI.
func (s *Store) ListIPBlockRules(ctx context.Context) ([]IPBlockRule, error) {
	store := s
	if store == nil || store.pool == nil {
		return nil, nil
	}
	rows, err := store.pool.Query(
		ctx,
		`SELECT id, cidr::text, reason, source, created_by, expires_at, hit_count, last_hit_at, created_at
		 FROM ip_blocklist
		 ORDER BY (expires_at IS NULL OR expires_at > now()) DESC, hit_count DESC, created_at DESC
		 LIMIT 200`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]IPBlockRule, 0)
	for rows.Next() {
		var r IPBlockRule
		if scanErr := rows.Scan(
			&r.ID, &r.CIDR, &r.Reason, &r.Source, &r.CreatedBy,
			&r.ExpiresAt, &r.HitCount, &r.LastHitAt, &r.CreatedAt,
		); scanErr != nil {
			return nil, scanErr
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpsertIPBlockRule creates or updates a manual CIDR block rule.
func (s *Store) UpsertIPBlockRule(
	ctx context.Context,
	rawCIDR, reason, source, createdBy string,
	ttlHours *int32,
) (IPBlockRule, error) {
	store := s
	norm, err := NormalizeCIDRInput(rawCIDR)
	if err != nil {
		return IPBlockRule{}, err
	}
	cleanReason := strings.TrimSpace(stripNulString(reason))
	if cleanReason == "" {
		cleanReason = "Blocked via Admin Analytics"
	}
	if len(cleanReason) > 300 {
		cleanReason = cleanReason[:300]
	}
	var expiresAt *time.Time
	if ttlHours != nil && *ttlHours > 0 {
		t := time.Now().UTC().Add(time.Duration(*ttlHours) * time.Hour)
		expiresAt = &t
	}
	var createdByPtr *string
	if cb := strings.TrimSpace(stripNulString(createdBy)); cb != "" {
		createdByPtr = &cb
	}
	if store == nil || store.pool == nil {
		return IPBlockRule{
			CIDR:      norm,
			Reason:    cleanReason,
			Source:    source,
			CreatedBy: createdByPtr,
			ExpiresAt: expiresAt,
			CreatedAt: time.Now().UTC(),
		}, nil
	}

	var out IPBlockRule
	err = store.pool.QueryRow(
		ctx,
		`INSERT INTO ip_blocklist (cidr, reason, source, created_by, expires_at, updated_at)
		 VALUES ($1::cidr, $2, $3, $4, $5, now())
		 ON CONFLICT (cidr) DO UPDATE SET
		   reason = EXCLUDED.reason,
		   source = EXCLUDED.source,
		   created_by = COALESCE(EXCLUDED.created_by, ip_blocklist.created_by),
		   expires_at = EXCLUDED.expires_at,
		   updated_at = now()
		 RETURNING id, cidr::text, reason, source, created_by, expires_at, hit_count, last_hit_at, created_at`,
		norm,
		cleanReason,
		source,
		createdByPtr,
		expiresAt,
	).Scan(
		&out.ID, &out.CIDR, &out.Reason, &out.Source, &out.CreatedBy,
		&out.ExpiresAt, &out.HitCount, &out.LastHitAt, &out.CreatedAt,
	)
	return out, err
}

// DeleteIPBlockRule removes a rule by ID.
func (s *Store) DeleteIPBlockRule(ctx context.Context, id int32) (bool, error) {
	store := s
	if store == nil || store.pool == nil {
		return false, nil
	}
	tag, err := store.pool.Exec(ctx, `DELETE FROM ip_blocklist WHERE id = $1`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}
