import {
  type AdminAnalyticsBreakdownsData,
  type AdminAnalyticsFilter,
  type AdminAnalyticsSummaryData,
  parseAdminAnalyticsFilter,
  type StreamResult,
} from '@aklapper/core';
import { classifyServerError } from '@aklapper/core/server-errors';
import {
  deleteAdminIpBlockRuleViaGrpc,
  getAdminAnalyticsBreakdownsViaGrpc,
  getAdminAnalyticsSessionDetailViaGrpc,
  getAdminAnalyticsSummaryViaGrpc,
  setAdminAnalyticsSessionBotFlagViaGrpc,
  upsertAdminIpBlockRuleViaGrpc,
} from '@aklapper/node-runtime/grpc';
import {
  createFallbackLogger,
  deferStreamResult,
  getOrCreateCorrelationId,
  getRequestContext,
  logDiagnosticError,
} from '@aklapper/node-runtime/ssr/stream';
import { RouteErrorBoundaryView, SuspenseElement } from '@aklapper/ui';
import { data, href } from 'react-router';

import { AdminAnalyticsBreakdowns, AdminAnalyticsPage } from '#pages/analytics';

import { runAdminStreamRpc } from '../admin-grpc.server';
import { requireAdminSession } from '../admin-ops.server';
import { reportAdminPublicError } from '../client-telemetry';
import { buildAdminPageMeta } from '../seo';
import type { Route } from './+types/analytics';

export interface AdminAnalyticsStreamData {
  readonly correlationId: string;
  readonly filter?: AdminAnalyticsFilter;
  readonly summaryPayload: Promise<StreamResult<AdminAnalyticsSummaryData>>;
  readonly breakdownsPayload: Promise<StreamResult<AdminAnalyticsBreakdownsData>>;
}

export async function loader({
  request,
  context,
}: Route.LoaderArgs): Promise<AdminAnalyticsStreamData> {
  const correlationId = getOrCreateCorrelationId(request, context);
  const reqCtx = getRequestContext(context);
  const { session } = await requireAdminSession(request, {
    context,
    source: 'admin.analytics.loader',
  });

  const url = new URL(request.url);
  const { filter, clampedFields } = parseAdminAnalyticsFilter(url.searchParams);
  if (clampedFields.length > 0) {
    const logger = reqCtx?.logger ?? createFallbackLogger('admin-analytics');
    logger.warn(
      {
        seam_type: 'UNSOUND_CONDITION',
        event: 'admin.analytics.invalid_filter_clamped',
        clampedFields,
        correlationId,
      },
      'Clamped invalid admin analytics filter query parameters',
    );
  }

  const rpcCtx = {
    correlationId,
    ...(reqCtx?.logger ? { logger: reqCtx.logger } : {}),
    signal: reqCtx?.signal ?? request.signal,
  };

  return {
    correlationId,
    filter,
    summaryPayload: deferStreamResult(
      runAdminStreamRpc(() => getAdminAnalyticsSummaryViaGrpc(session.sessionId, filter, rpcCtx), {
        correlationId,
        source: 'admin.analytics.summary',
        ...(reqCtx?.logger ? { logger: reqCtx.logger } : {}),
      }),
      {
        request,
        context,
        source: 'admin.analytics.summary',
      },
    ),
    breakdownsPayload: deferStreamResult(
      runAdminStreamRpc(
        () => getAdminAnalyticsBreakdownsViaGrpc(session.sessionId, filter, rpcCtx),
        {
          correlationId,
          source: 'admin.analytics.breakdowns',
          ...(reqCtx?.logger ? { logger: reqCtx.logger } : {}),
        },
      ),
      {
        request,
        context,
        source: 'admin.analytics.breakdowns',
      },
    ),
  };
}

export async function action({ request, context }: Route.ActionArgs) {
  const correlationId = getOrCreateCorrelationId(request, context);
  const reqCtx = getRequestContext(context);
  const { session } = await requireAdminSession(request, {
    context,
    source: 'admin.analytics.action',
  });
  const rpcCtx = {
    correlationId,
    ...(reqCtx?.logger ? { logger: reqCtx.logger } : {}),
    signal: reqCtx?.signal ?? request.signal,
  };

  const formData = await request.formData();
  const intent = String(formData.get('intent') ?? '').trim();

  try {
    if (intent === 'set_bot_flag') {
      const targetSessionId = String(formData.get('sessionId') ?? '').trim();
      const isBot = String(formData.get('isBot') ?? '') === 'true';
      const applyToAsnOrg = String(formData.get('applyToAsnOrg') ?? '') === 'true';
      const res = await setAdminAnalyticsSessionBotFlagViaGrpc(
        session.sessionId,
        { targetSessionId, isBot, applyToAsnOrg },
        rpcCtx,
      );
      return data({ ok: true, intent, updatedCount: res.updatedCount }, { status: 200 });
    }

    if (intent === 'upsert_ip_block') {
      const cidr = String(formData.get('cidr') ?? '').trim();
      const reason = String(formData.get('reason') ?? '').trim();
      const rawTtl = Number.parseInt(String(formData.get('ttlHours') ?? '0'), 10);
      const ttlHours = Number.isInteger(rawTtl) && rawTtl > 0 ? rawTtl : undefined;
      const rule = await upsertAdminIpBlockRuleViaGrpc(
        session.sessionId,
        { cidr, reason, ...(ttlHours !== undefined ? { ttlHours } : {}) },
        rpcCtx,
      );
      return data({ ok: true, intent, rule }, { status: 200 });
    }

    if (intent === 'delete_ip_block') {
      const id = Number.parseInt(String(formData.get('id') ?? ''), 10);
      if (!Number.isInteger(id) || id <= 0) {
        return data({ ok: false, error: 'Invalid block rule ID.' }, { status: 400 });
      }
      const res = await deleteAdminIpBlockRuleViaGrpc(session.sessionId, id, rpcCtx);
      return data({ ok: true, intent, deleted: res.deleted }, { status: 200 });
    }

    if (intent === 'session_detail') {
      const targetSessionId = String(formData.get('sessionId') ?? '').trim();
      const detail = await getAdminAnalyticsSessionDetailViaGrpc(
        session.sessionId,
        targetSessionId,
        rpcCtx,
      );
      return data({ ok: true, intent: 'session_detail' as const, detail }, { status: 200 });
    }

    return data({ ok: false, error: 'Unsupported analytics action.' }, { status: 400 });
  } catch (error) {
    const { publicError, diagnostic } = classifyServerError(error, {
      correlationId,
      source: 'admin.analytics.action',
    });
    logDiagnosticError(reqCtx?.logger ?? createFallbackLogger('admin-analytics'), diagnostic);
    return data(
      {
        ok: false,
        error: publicError.message,
        errorMeta: {
          code: publicError.code,
          action: publicError.action,
          correlationId: publicError.correlationId,
        },
      },
      { status: publicError.status },
    );
  }
}

export function meta({ matches, location }: Route.MetaArgs) {
  return buildAdminPageMeta({
    matches,
    pathname: location.pathname,
    title: 'Analytics Telemetry // admin.andrew-k.us',
    description:
      'First-party visitor analytics, Core Web Vitals percentiles, and Agensi conversion metrics.',
  });
}

export default function AdminAnalyticsRoute({ loaderData }: Route.ComponentProps) {
  const breakdownsSlot = (
    <SuspenseElement<AdminAnalyticsBreakdownsData>
      resolve={loaderData.breakdownsPayload}
      correlationId={loaderData.correlationId}
      homeHref={href('/')}
      loadingLabel='Loading analytics breakdowns...'
      onStreamError={error => {
        reportAdminPublicError(error, { phase: 'stream' });
        console.error(
          JSON.stringify({
            event: 'admin.secondary_stream.degraded',
            slot: 'analytics.breakdowns',
            code: error.code,
            correlationId: error.correlationId,
          }),
        );
      }}
    >
      {breakdowns => <AdminAnalyticsBreakdowns data={breakdowns} filter={loaderData.filter} />}
    </SuspenseElement>
  );

  return (
    <SuspenseElement<AdminAnalyticsSummaryData>
      resolve={loaderData.summaryPayload}
      correlationId={loaderData.correlationId}
      homeHref={href('/')}
      loadingLabel='Loading analytics telemetry...'
      onStreamError={error => {
        reportAdminPublicError(error, { phase: 'stream' });
      }}
    >
      {summary => <AdminAnalyticsPage data={summary} breakdownsSlot={breakdownsSlot} />}
    </SuspenseElement>
  );
}

export function ErrorBoundary({ error, loaderData }: Route.ErrorBoundaryProps) {
  return (
    <RouteErrorBoundaryView
      error={error}
      correlationId={loaderData?.correlationId}
      homeHref={href('/')}
      onError={publicError => {
        reportAdminPublicError(publicError, { phase: 'boundary' });
      }}
    />
  );
}
