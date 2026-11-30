import { getOrCreateCorrelationId } from '@aklapper/node-runtime/ssr/stream';

import type { Route } from './+types/api.pricing-followup';

const DEFAULT_AI_ASK_URL = 'http://127.0.0.1:4103';
const UPSTREAM_TIMEOUT_MS = 12_000;

function resolveAiAskBaseUrl(): string {
  const configured = process.env['AI_ASK_URL']?.trim();
  return (configured && configured.length > 0 ? configured : DEFAULT_AI_ASK_URL).replace(
    /\/+$/,
    '',
  );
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

  const correlationId = getOrCreateCorrelationId(request, context);
  const rawBody = await request.text();
  const forwardedFor = request.headers.get('X-Forwarded-For')?.trim();

  const headers = new Headers({
    'Content-Type': 'application/json',
    'X-Correlation-Id': correlationId,
  });
  if (forwardedFor) {
    headers.set('X-Forwarded-For', forwardedFor);
  }

  try {
    const upstream = await fetch(`${resolveAiAskBaseUrl()}/v1/pricing-followup`, {
      method: 'POST',
      headers,
      body: rawBody,
      signal: AbortSignal.timeout(UPSTREAM_TIMEOUT_MS),
    });

    const responseHeaders = new Headers({
      'Content-Type': upstream.headers.get('Content-Type') ?? 'application/json',
      'X-Correlation-Id': correlationId,
    });
    const retryAfter = upstream.headers.get('Retry-After');
    if (retryAfter) {
      responseHeaders.set('Retry-After', retryAfter);
    }

    const upstreamBody = await upstream.text();
    return new Response(upstreamBody, {
      status: upstream.status,
      headers: responseHeaders,
    });
  } catch {
    return Response.json(
      {
        code: 'ERR_UPSTREAM_UNAVAILABLE',
        status: 503,
        message: 'Pricing guide email service is temporarily unavailable.',
        action: 'You can open the guide directly at /pricing-guide.',
        correlationId,
      },
      {
        status: 503,
        headers: { 'X-Correlation-Id': correlationId },
      },
    );
  }
}
