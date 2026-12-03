package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/AndrewK4758/aklapper/packages/go/kit/contracts"
	adminv1 "github.com/AndrewK4758/aklapper/packages/go/kit/gen/admin/v1"
	"github.com/AndrewK4758/aklapper/packages/go/kit/pg"
	"github.com/jackc/pgx/v5"
)

func ipBlockRuleToProto(r pg.IPBlockRule) *adminv1.IpBlockRule {
	out := &adminv1.IpBlockRule{
		Id:        r.ID,
		Cidr:      r.CIDR,
		Reason:    r.Reason,
		Source:    r.Source,
		CreatedBy: r.CreatedBy,
		HitCount:  r.HitCount,
		CreatedAt: formatRFC3339Millis(r.CreatedAt),
	}
	if r.ExpiresAt != nil {
		s := formatRFC3339Millis(*r.ExpiresAt)
		out.ExpiresAt = &s
	}
	if r.LastHitAt != nil {
		s := formatRFC3339Millis(*r.LastHitAt)
		out.LastHitAt = &s
	}
	return out
}

func (s *adminAnalyticsServiceServer) GetAnalyticsSessionDetail(
	ctx context.Context,
	req *connect.Request[adminv1.GetAnalyticsSessionDetailRequest],
) (*connect.Response[adminv1.GetAnalyticsSessionDetailResponse], error) {
	corrID := resolveCorrID(ctx)
	if _, err := s.deps.requireAdminAuth(ctx, req.Header(), ""); err != nil {
		return nil, err
	}
	sessionID := strings.TrimSpace(req.Msg.GetSessionId())
	if sessionID == "" {
		return nil, newAdminError(
			connect.CodeInvalidArgument,
			contracts.ErrCodeValidation,
			http.StatusBadRequest,
			"Session ID is required.",
			"Select a valid session and retry.",
			corrID,
			nil,
		)
	}

	pool := s.deps.store.Pool()
	var v adminv1.AnalyticsRecentVisitor
	var startedAt, lastSeenAt time.Time
	var trailRaw string
	err := pool.QueryRow(ctx, `
		SELECT
			s.session_id, s.started_at, COALESCE(s.last_seen_at, s.started_at) AS last_seen_at,
			s.is_bot, s.has_client_events, s.asn, LEFT(s.ip_hash, 10),
			GREATEST(0, EXTRACT(EPOCH FROM (COALESCE(s.last_seen_at, s.started_at) - s.started_at))::int),
			s.country, s.region, s.city, s.asn_org, s.referrer_host, s.referrer_category,
			s.landing_path, s.ref_param, s.utm_source, s.utm_medium, s.utm_campaign,
			s.device_type, s.os_name, s.browser_name,
			COALESCE(ec.page_view_count, 0)::int, COALESCE(ec.event_count, 0)::int,
			COALESCE(atc.ask_turn_count, 0)::int, c.contact_id, c.contact_name, c.contact_email,
			COALESCE(tr.trail, '[]'::jsonb)::text
		FROM analytics_sessions s
		LEFT JOIN LATERAL (
			SELECT COUNT(*) FILTER (WHERE e.type = 'page_view')::int AS page_view_count,
			       COUNT(*)::int AS event_count
			FROM analytics_events e WHERE e.session_id = s.session_id
		) ec ON true
		LEFT JOIN LATERAL (
			SELECT cs.id::text AS contact_id, cs.name AS contact_name, cs.email AS contact_email, cs.guest_session_id AS contact_guest_session_id
			FROM contact_submissions cs WHERE cs.analytics_session_id = s.session_id
			ORDER BY cs.created_at DESC LIMIT 1
		) c ON true
		LEFT JOIN LATERAL (
			SELECT COUNT(*)::int AS ask_turn_count
			FROM ask_turns at
			WHERE COALESCE(c.contact_guest_session_id, s.guest_session_id) IS NOT NULL
			  AND at.session_id = COALESCE(c.contact_guest_session_id, s.guest_session_id)
		) atc ON true
		LEFT JOIN LATERAL (
			SELECT COALESCE(
				jsonb_agg(
					jsonb_build_object(
						'type', ev.type, 'name', ev.name, 'path', ev.path,
						'detail', COALESCE(
							NULLIF(BTRIM(ev.metadata_json->>'target'), ''),
							NULLIF(BTRIM(ev.metadata_json->>'command'), ''),
							NULLIF(BTRIM(ev.metadata_json->>'slug'), ''),
							NULLIF(BTRIM(ev.metadata_json->>'surface'), ''),
							NULLIF(BTRIM(ev.metadata_json->>'navigation'), '')
						),
						'createdAt', to_char(ev.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"')
					) ORDER BY ev.created_at ASC, ev.id ASC
				), '[]'::jsonb
			) AS trail
			FROM (
				SELECT id, type, name, path, metadata_json, created_at
				FROM analytics_events e WHERE e.session_id = s.session_id
				ORDER BY e.created_at ASC, e.id ASC LIMIT 200
			) ev
		) tr ON true
		WHERE s.session_id = $1`, sessionID,
	).Scan(
		&v.SessionId, &startedAt, &lastSeenAt, &v.IsBot, &v.HasClientEvents, &v.Asn, &v.IpHashPrefix, &v.DurationSeconds,
		&v.Country, &v.Region, &v.City, &v.AsnOrg, &v.ReferrerHost, &v.ReferrerCategory,
		&v.LandingPath, &v.RefParam, &v.UtmSource, &v.UtmMedium, &v.UtmCampaign,
		&v.DeviceType, &v.OsName, &v.BrowserName,
		&v.PageViewCount, &v.EventCount, &v.AskTurnCount,
		&v.ContactId, &v.ContactName, &v.ContactEmail, &trailRaw,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, newAdminError(
			connect.CodeNotFound,
			contracts.ErrCodeNotFound,
			http.StatusNotFound,
			"Analytics session not found.",
			"Refresh the analytics dashboard and try again.",
			corrID,
			nil,
		)
	}
	if err != nil {
		return nil, mapAdminStoreError(err, corrID)
	}
	v.StartedAt = formatRFC3339Millis(startedAt)
	v.LastSeenAt = formatRFC3339Millis(lastSeenAt)

	fullTrail := parseTrailJSON(trailRaw, 200)
	if len(fullTrail) > 15 {
		v.Trail = fullTrail[len(fullTrail)-15:]
	} else {
		v.Trail = fullTrail
	}

	return connect.NewResponse(&adminv1.GetAnalyticsSessionDetailResponse{
		Visitor:   &v,
		FullTrail: fullTrail,
	}), nil
}

func (s *adminAnalyticsServiceServer) SetAnalyticsSessionBotFlag(
	ctx context.Context,
	req *connect.Request[adminv1.SetAnalyticsSessionBotFlagRequest],
) (*connect.Response[adminv1.SetAnalyticsSessionBotFlagResponse], error) {
	corrID := resolveCorrID(ctx)
	if _, err := s.deps.requireAdminAuth(ctx, req.Header(), ""); err != nil {
		return nil, err
	}
	sessionID := strings.TrimSpace(req.Msg.GetSessionId())
	if sessionID == "" {
		return nil, newAdminError(
			connect.CodeInvalidArgument,
			contracts.ErrCodeValidation,
			http.StatusBadRequest,
			"Session ID is required.",
			"Select a valid session and retry.",
			corrID,
			nil,
		)
	}

	pool := s.deps.store.Pool()
	var updated int64
	if req.Msg.GetApplyToAsnOrg() {
		var asnOrg *string
		err := pool.QueryRow(ctx, `SELECT asn_org FROM analytics_sessions WHERE session_id = $1`, sessionID).Scan(&asnOrg)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, newAdminError(connect.CodeNotFound, contracts.ErrCodeNotFound, http.StatusNotFound, "Analytics session not found.", "Refresh and try again.", corrID, nil)
		}
		if err != nil {
			return nil, mapAdminStoreError(err, corrID)
		}
		if asnOrg != nil && strings.TrimSpace(*asnOrg) != "" {
			tag, execErr := pool.Exec(
				ctx,
				`UPDATE analytics_sessions SET is_bot = $1 WHERE app = 'portal' AND BTRIM(asn_org) = BTRIM($2)`,
				req.Msg.GetIsBot(),
				*asnOrg,
			)
			if execErr != nil {
				return nil, mapAdminStoreError(execErr, corrID)
			}
			updated = tag.RowsAffected()
		} else {
			tag, execErr := pool.Exec(ctx, `UPDATE analytics_sessions SET is_bot = $1 WHERE session_id = $2`, req.Msg.GetIsBot(), sessionID)
			if execErr != nil {
				return nil, mapAdminStoreError(execErr, corrID)
			}
			updated = tag.RowsAffected()
		}
	} else {
		tag, execErr := pool.Exec(ctx, `UPDATE analytics_sessions SET is_bot = $1 WHERE session_id = $2`, req.Msg.GetIsBot(), sessionID)
		if execErr != nil {
			return nil, mapAdminStoreError(execErr, corrID)
		}
		updated = tag.RowsAffected()
	}

	return connect.NewResponse(&adminv1.SetAnalyticsSessionBotFlagResponse{
		UpdatedCount: int32(updated),
	}), nil
}

func (s *adminAnalyticsServiceServer) UpsertIpBlockRule(
	ctx context.Context,
	req *connect.Request[adminv1.UpsertIpBlockRuleRequest],
) (*connect.Response[adminv1.UpsertIpBlockRuleResponse], error) {
	corrID := resolveCorrID(ctx)
	adminSession, err := s.deps.requireAdminAuth(ctx, req.Header(), "")
	if err != nil {
		return nil, err
	}
	rule, err := s.deps.store.UpsertIPBlockRule(
		ctx,
		req.Msg.GetCidr(),
		req.Msg.GetReason(),
		"manual",
		adminSession.Handle,
		req.Msg.TtlHours,
	)
	if errors.Is(err, pg.ErrInvalidCIDR) {
		return nil, newAdminError(
			connect.CodeInvalidArgument,
			contracts.ErrCodeValidation,
			http.StatusBadRequest,
			"Invalid IP address or CIDR block.",
			"Enter a valid IPv4/IPv6 address or CIDR range (for example, 80.94.95.0/24).",
			corrID,
			nil,
		)
	}
	if err != nil {
		return nil, mapAdminStoreError(err, corrID)
	}
	return connect.NewResponse(&adminv1.UpsertIpBlockRuleResponse{
		Rule: ipBlockRuleToProto(rule),
	}), nil
}

func (s *adminAnalyticsServiceServer) DeleteIpBlockRule(
	ctx context.Context,
	req *connect.Request[adminv1.DeleteIpBlockRuleRequest],
) (*connect.Response[adminv1.DeleteIpBlockRuleResponse], error) {
	corrID := resolveCorrID(ctx)
	if _, err := s.deps.requireAdminAuth(ctx, req.Header(), ""); err != nil {
		return nil, err
	}
	deleted, err := s.deps.store.DeleteIPBlockRule(ctx, req.Msg.GetId())
	if err != nil {
		return nil, mapAdminStoreError(err, corrID)
	}
	return connect.NewResponse(&adminv1.DeleteIpBlockRuleResponse{
		Deleted: deleted,
	}), nil
}

func parseTrailJSON(trailRaw string, maxItems int) []*adminv1.AnalyticsTrailEvent {
	var parsedTrail []struct {
		Type      string  `json:"type"`
		Name      string  `json:"name"`
		Path      string  `json:"path"`
		Detail    *string `json:"detail"`
		CreatedAt string  `json:"createdAt"`
	}
	out := make([]*adminv1.AnalyticsTrailEvent, 0)
	if err := json.Unmarshal([]byte(trailRaw), &parsedTrail); err == nil {
		for i, item := range parsedTrail {
			if i >= maxItems {
				break
			}
			out = append(out, &adminv1.AnalyticsTrailEvent{
				Type:      item.Type,
				Name:      item.Name,
				Path:      item.Path,
				Detail:    item.Detail,
				CreatedAt: item.CreatedAt,
			})
		}
	}
	return out
}
