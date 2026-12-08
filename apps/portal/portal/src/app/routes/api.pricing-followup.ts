import { createPublicAppError, trimTrailingSlashes, type AppErrorCode } from '@aklapper/core';
import {
  CONTACT_FORM_TOKEN_FIELD_NAME,
  CONTACT_HONEYPOT_FIELD_NAME,
  ContactFormTokenSecretMissingError,
  resolveContactFormTokenSecret,
  resolveContactFormTokenTtlMs,
  resolveContactMinDwellMs,
  verifyContactFormToken,
} from '@aklapper/node-runtime/contact-form-token';
import { proxyJson } from '@aklapper/node-runtime/http';
import {
  createFallbackLogger,
  getOrCreateCorrelationId,
  getRequestContext,
} from '@aklapper/node-runtime/ssr/stream';

import type { Route } from './+types/api.pricing-followup';

const DEFAULT_AI_ASK_URL = 'http://127.0.0.1:4103';
const PRICING_GUIDE_PUBLIC_URL = 'https://andrew-k.us/pricing-guide';
const UPSTREAM_TIMEOUT_MS = 12_000;
const MAX_BODY_BYTES = 8_192;

function resolveAiAskBaseUrl(): string {
  const configured = process.env['AI_ASK_URL']?.trim();
  return trimTrailingSlashes(configured && configured.length > 0 ? configured : DEFAULT_AI_ASK_URL);
}

function jsonErrorResponse(
  status: number,
  code: AppErrorCode,
  message: string,
  action: string,
  correlationId: string,
): Response {
  return Response.json(createPublicAppError({ code, status, message, action, correlationId }), {
    status,
    headers: { 'X-Correlation-Id': correlationId },
  });
}

async function readBoundedTextBody(
  request: Request,
  maxBytes: number,
): Promise<{ readonly ok: true; readonly text: string } | { readonly ok: false }> {
  if (!request.body) {
    return { ok: true, text: '' };
  }
  const reader = request.body.getReader();
  const chunks: Uint8Array[] = [];
  let totalBytes = 0;
  try {
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      if (!value || value.byteLength === 0) continue;
      totalBytes += value.byteLength;
      if (totalBytes > maxBytes) {
        await reader.cancel().catch(() => undefined);
        return { ok: false };
      }
      chunks.push(value);
    }
  } catch {
    return { ok: false };
  }
  const merged = new Uint8Array(totalBytes);
  let offset = 0;
  for (const chunk of chunks) {
    merged.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return { ok: true, text: new TextDecoder().decode(merged) };
}

function readOptionalTrimmedString(record: Record<string, unknown>, key: string): string {
  const value = record[key];
  return typeof value === 'string' ? value.trim() : '';
}

export function loader(): Response {
  return new Response('Method Not Allowed', {
    status: 405,
    headers: {
      Allow: 'POST',
      'Content-Type': 'text/plain; charset=utf-8',
    },
  });
}

export async function action({ request, context }: Route.ActionArgs): Promise<Response> {
  if (request.method !== 'POST') {
    return loader();
  }

  const reqCtx = getRequestContext(context);
  const correlationId = getOrCreateCorrelationId(request, context);
  const logger = reqCtx?.logger ?? createFallbackLogger('portal-pricing-followup');

  const bounded = await readBoundedTextBody(request, MAX_BODY_BYTES);
  if (!bounded.ok) {
    return jsonErrorResponse(
      400,
      'ERR_VALIDATION',
      'Invalid pricing follow-up request.',
      'Check your email address and try again.',
      correlationId,
    );
  }

  let parsed: unknown;
  try {
    parsed = JSON.parse(bounded.text);
  } catch {
    return jsonErrorResponse(
      400,
      'ERR_VALIDATION',
      'Invalid JSON payload.',
      'Check your email address and try again.',
      correlationId,
    );
  }

  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    return jsonErrorResponse(
      400,
      'ERR_VALIDATION',
      'Invalid JSON payload.',
      'Check your email address and try again.',
      correlationId,
    );
  }

  const record = parsed as Record<string, unknown>;
  const companyUrl = readOptionalTrimmedString(record, CONTACT_HONEYPOT_FIELD_NAME);
  const legacyWebsite = readOptionalTrimmedString(record, 'website');
  if (companyUrl.length > 0 || legacyWebsite.length > 0) {
    logger.warn(
      {
        event: 'portal.pricing_followup.honeypot_sinkholed',
        seam_type: 'RULE_DIVERGENCE',
        branch: 'honeypot_sinkholed',
        correlationId,
      },
      'Pricing follow-up submission sinkholed by honeypot',
    );
    return Response.json(
      {
        ok: true,
        status: 'sent',
        guideUrl: PRICING_GUIDE_PUBLIC_URL,
      },
      {
        status: 200,
        headers: { 'X-Correlation-Id': correlationId },
      },
    );
  }

  let signingSecret: string;
  try {
    signingSecret = resolveContactFormTokenSecret(process.env, logger);
  } catch (error) {
    if (error instanceof ContactFormTokenSecretMissingError) {
      logger.error(
        {
          event: 'portal.pricing_followup.token_secret_missing',
          seam_type: 'UNSOUND_CONDITION',
          correlationId,
        },
        'Pricing follow-up signing secret is unset in production',
      );
      return jsonErrorResponse(
        500,
        'ERR_INTERNAL',
        'Unexpected server error.',
        'You can open the guide directly at /pricing-guide.',
        correlationId,
      );
    }
    throw error;
  }

  const formToken = readOptionalTrimmedString(record, CONTACT_FORM_TOKEN_FIELD_NAME);
  const verification = verifyContactFormToken(formToken, {
    secret: signingSecret,
    nowMs: Date.now(),
    ttlMs: resolveContactFormTokenTtlMs(),
    minDwellMs: resolveContactMinDwellMs(),
  });
  if (!verification.ok) {
    logger.warn(
      {
        event: 'portal.pricing_followup.token_rejected',
        seam_type: 'BOUNDARY_FAULT',
        branch: 'token_rejected',
        reason: verification.reason,
        correlationId,
      },
      'Pricing follow-up rejected by form token verification',
    );
    return jsonErrorResponse(
      400,
      'ERR_VALIDATION',
      'This pricing guide session is invalid or expired.',
      'Refresh and submit your email again.',
      correlationId,
    );
  }

  const forwardedFor = request.headers.get('X-Forwarded-For')?.trim();
  const upstreamHeaders: Record<string, string> = {
    'Content-Type': 'application/json',
    'X-Correlation-Id': correlationId,
  };
  if (forwardedFor) {
    upstreamHeaders['X-Forwarded-For'] = forwardedFor;
  }

  const upstream = await proxyJson({
    baseUrl: resolveAiAskBaseUrl(),
    path: '/v1/pricing-followup',
    method: 'POST',
    headers: upstreamHeaders,
    body: bounded.text,
    timeoutMs: UPSTREAM_TIMEOUT_MS,
    oidcAuth: 'auto',
  });

  if (
    upstream.error === 'GCP_OIDC_TOKEN_UNAVAILABLE' ||
    upstream.error === 'UPSTREAM_UNAVAILABLE' ||
    upstream.error === 'UPSTREAM_TIMEOUT' ||
    upstream.status === 401 ||
    upstream.status === 403 ||
    !upstream.data ||
    typeof upstream.data !== 'object' ||
    Array.isArray(upstream.data)
  ) {
    const status = upstream.error === 'UPSTREAM_TIMEOUT' ? 504 : 503;
    return jsonErrorResponse(
      status,
      'ERR_UPSTREAM_UNAVAILABLE',
      'Pricing guide email service is temporarily unavailable.',
      'You can open the guide directly at /pricing-guide.',
      correlationId,
    );
  }

  const responseHeaders = new Headers({
    'X-Correlation-Id': correlationId,
  });
  const retryAfter = upstream.headers.get('Retry-After');
  if (retryAfter) {
    responseHeaders.set('Retry-After', retryAfter);
  }

  return Response.json(upstream.data, {
    status: upstream.status,
    headers: responseHeaders,
  });
}
