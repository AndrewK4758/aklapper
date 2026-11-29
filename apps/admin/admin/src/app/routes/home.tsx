import type { AdminOverviewLoaderData, StreamResult } from '@aklapper/core';
import { getAdminOverviewDataViaGrpc } from '@aklapper/node-runtime/grpc';
import {
  deferStreamResult,
  getOrCreateCorrelationId,
  getRequestContext,
} from '@aklapper/node-runtime/ssr/stream';
import { RouteErrorBoundaryView, SuspenseElement } from '@aklapper/ui';
import { href } from 'react-router';

import { AdminHomePage } from '#pages/home';

import type { RegistrationOptionsJSON } from '../../pages/login/webauthnClient';
import { runAdminStreamRpc } from '../admin-grpc.server';
import { buildOverviewHealthSummary, requireAdminSession } from '../admin-ops.server';
import { reportAdminPublicError } from '../client-telemetry';
import { buildAdminPageMeta } from '../seo';
import type { Route } from './+types/home';

export interface AdminHomeStreamData {
  readonly correlationId: string;
  readonly payload: Promise<StreamResult<AdminOverviewLoaderData>>;
}

export async function loader({ request, context }: Route.LoaderArgs): Promise<AdminHomeStreamData> {
  const correlationId = getOrCreateCorrelationId(request, context);
  const reqCtx = getRequestContext(context);
  const { status, session } = await requireAdminSession(request, {
    context,
    source: 'admin.home.loader',
  });

  return {
    correlationId,
    payload: deferStreamResult(
      runAdminStreamRpc(
        async () => {
          const health = await buildOverviewHealthSummary(
            session.sessionId,
            correlationId,
            reqCtx?.logger,
          );
          return getAdminOverviewDataViaGrpc(
            session.sessionId,
            {
              handle: session.handle,
              passkeyCount: status.passkeyCount,
              totpEnabled: status.totpEnabled,
              ...health,
            },
            {
              correlationId,
              ...(reqCtx?.logger ? { logger: reqCtx.logger } : {}),
              signal: reqCtx?.signal ?? request.signal,
            },
          );
        },
        {
          correlationId,
          source: 'admin.home.loader',
          ...(reqCtx?.logger ? { logger: reqCtx.logger } : {}),
        },
      ),
      {
        request,
        context,
        source: 'admin.home.loader',
      },
    ),
  };
}

export function meta({ matches, location }: Route.MetaArgs) {
  return buildAdminPageMeta({
    matches,
    pathname: location.pathname,
    title: 'Andrew Klapper Admin',
    description:
      'Isolated operations console for andrew-k.us passkey auth, CMS, inbox, quotas, and telemetry.',
  });
}

async function registerAdditionalPasskey(): Promise<void> {
  const optionsRes = await fetch('/api/auth/passkey/register/options', {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({}),
  });
  if (!optionsRes.ok) {
    const err = (await optionsRes.json().catch(() => ({}))) as { message?: string; error?: string };
    throw new Error(err.message ?? err.error ?? 'Failed to start passkey registration.');
  }
  const { challengeId, options } = (await optionsRes.json()) as {
    challengeId: string;
    options: RegistrationOptionsJSON;
  };
  const { createPasskeyCredential } = await import('../../pages/login/webauthnClient');
  const credential = await createPasskeyCredential(options);
  const verifyRes = await fetch('/api/auth/passkey/register/verify', {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({ challengeId, response: credential }),
  });
  if (!verifyRes.ok) {
    const err = (await verifyRes.json().catch(() => ({}))) as { message?: string; error?: string };
    throw new Error(err.message ?? err.error ?? 'Failed to verify new passkey.');
  }
}

export default function AdminHomeRoute({ loaderData }: Route.ComponentProps) {
  return (
    <SuspenseElement<AdminOverviewLoaderData>
      resolve={loaderData.payload}
      correlationId={loaderData.correlationId}
      homeHref={href('/')}
      loadingLabel='Loading operations overview...'
      onStreamError={error => {
        reportAdminPublicError(error, { phase: 'stream' });
      }}
    >
      {resolved => <AdminHomePage data={resolved} onRegisterPasskey={registerAdditionalPasskey} />}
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
