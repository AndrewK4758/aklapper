import {
  mintContactFormToken,
  resolveContactFormTokenSecret,
} from '@aklapper/node-runtime/contact-form-token';
import { clearGcpIdentityTokenCacheForTest } from '@aklapper/node-runtime/http';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { action, loader } from './api.pricing-followup';

function makeValidToken(ageMs = 4_000): string {
  return mintContactFormToken({
    secret: resolveContactFormTokenSecret(process.env),
    nowMs: Date.now() - ageMs,
  });
}

function makePostRequest(payload: unknown, headers: Record<string, string> = {}): Request {
  const body = typeof payload === 'string' ? payload : JSON.stringify(payload);
  return new Request('https://andrew-k.us/api/pricing-followup', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      ...headers,
    },
    body,
  });
}

function invokeAction(request: Request, context: unknown = {}): Promise<Response> {
  return action({
    request,
    params: {},
    context: context as never,
    url: new URL('https://andrew-k.us/api/pricing-followup'),
    pattern: '/api/pricing-followup',
  } as never);
}

describe('portal /api/pricing-followup proxy route', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    clearGcpIdentityTokenCacheForTest();
    delete process.env['AI_ASK_URL'];
    delete process.env['NODE_ENV'];
    delete process.env['APP_ENV'];
    delete process.env['CONTACT_FORM_TOKEN_SECRET'];
    delete process.env['INTERNAL_AUTH_SECRET'];
  });

  it('rejects GET with 405 Method Not Allowed', () => {
    const res = loader();
    expect(res.status).toBe(405);
    expect(res.headers.get('Allow')).toBe('POST');
  });

  it('rejects oversized (>8 KiB), malformed, and non-object JSON payloads without waking ai-ask', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch');

    const oversized = JSON.stringify({
      email: 'buyer@example.com',
      formToken: makeValidToken(),
      padding: 'a'.repeat(8_200),
    });
    const r1 = await invokeAction(makePostRequest(oversized));
    expect(r1.status).toBe(400);
    expect(((await r1.json()) as { code: string }).code).toBe('ERR_VALIDATION');

    const r2 = await invokeAction(makePostRequest('{bad json'));
    expect(r2.status).toBe(400);

    const r3 = await invokeAction(makePostRequest('["array-not-object"]'));
    expect(r3.status).toBe(400);

    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it('silently sinkholes populated companyUrl and legacy website with 200 and zero upstream fetch', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch');

    for (const field of ['companyUrl', 'website'] as const) {
      const res = await invokeAction(
        makePostRequest({
          email: 'bot@example.com',
          [field]: 'https://spam.example',
        }),
      );
      expect(res.status).toBe(200);
      const body = (await res.json()) as { ok: boolean; status: string; guideUrl: string };
      expect(body).toEqual({
        ok: true,
        status: 'sent',
        guideUrl: 'https://andrew-k.us/pricing-guide',
      });
    }

    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it('fast-fails missing, tampered, and sub-dwell formTokens with 400 ERR_VALIDATION and zero upstream fetch', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch');

    const cases = [
      { email: 'visitor@example.com' },
      { email: 'visitor@example.com', formToken: 'v1.bad.token' },
      { email: 'visitor@example.com', formToken: makeValidToken(400) },
      { email: 'visitor@example.com', formToken: makeValidToken(35 * 60_000) },
    ];

    for (const payload of cases) {
      const res = await invokeAction(makePostRequest(payload));
      expect(res.status).toBe(400);
      const body = (await res.json()) as { code: string; action: string; correlationId: string };
      expect(body.code).toBe('ERR_VALIDATION');
      expect(body.action).toBeTruthy();
      expect(body.correlationId).toBeTruthy();
    }

    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it('fails closed with 500 ERR_INTERNAL when production signing secret is unset', async () => {
    process.env['NODE_ENV'] = 'production';
    delete process.env['CONTACT_FORM_TOKEN_SECRET'];
    delete process.env['INTERNAL_AUTH_SECRET'];

    const fetchSpy = vi.spyOn(globalThis, 'fetch');
    const res = await invokeAction(
      makePostRequest({
        email: 'visitor@example.com',
        formToken: 'v1.placeholder.token',
      }),
    );

    expect(res.status).toBe(500);
    const body = (await res.json()) as { code: string };
    expect(body.code).toBe('ERR_INTERNAL');
    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it('forwards valid POST payload via proxyJson and preserves Retry-After header from ai-ask', async () => {
    process.env['AI_ASK_URL'] = 'http://127.0.0.1:4199';
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(JSON.stringify({ code: 'ERR_RATE_LIMITED', message: 'Slow down' }), {
        status: 429,
        headers: {
          'Content-Type': 'application/json',
          'Retry-After': '3600',
        },
      }),
    );

    const token = makeValidToken();
    const res = await invokeAction(
      makePostRequest(
        { email: 'buyer@example.com', formToken: token },
        { 'X-Forwarded-For': '203.0.113.42' },
      ),
    );

    expect(res.status).toBe(429);
    expect(res.headers.get('Retry-After')).toBe('3600');
    expect(res.headers.get('X-Correlation-Id')).toBeTruthy();
    expect(fetchSpy).toHaveBeenCalledTimes(1);
    const [url, init] = fetchSpy.mock.calls[0] ?? [];
    expect(url).toBe('http://127.0.0.1:4199/v1/pricing-followup');
    const forwardedHeaders = new Headers(init?.headers);
    expect(forwardedHeaders.get('X-Forwarded-For')).toBe('203.0.113.42');
  });

  it('attaches Cloud Run OIDC token for *.run.app targets and normalizes non-JSON GFE HTML responses', async () => {
    process.env['AI_ASK_URL'] = 'https://ai-ask-test.us-central1.run.app';
    const fetchSpy = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(
        new Response('mock-oidc-jwt', {
          status: 200,
          headers: { 'Content-Type': 'text/plain' },
        }),
      )
      .mockResolvedValueOnce(
        new Response('<html><body>403 Forbidden by GFE</body></html>', {
          status: 403,
          headers: { 'Content-Type': 'text/html' },
        }),
      );

    const res = await invokeAction(
      makePostRequest({ email: 'buyer@example.com', formToken: makeValidToken() }),
    );

    expect(fetchSpy).toHaveBeenCalledTimes(2);
    const upstreamCallInit = fetchSpy.mock.calls[1]?.[1];
    const upstreamHeaders = new Headers(upstreamCallInit?.headers);
    expect(upstreamHeaders.get('authorization')).toBe('Bearer mock-oidc-jwt');

    expect(res.status).toBe(503);
    const body = (await res.json()) as { code: string; message: string };
    expect(body.code).toBe('ERR_UPSTREAM_UNAVAILABLE');
    expect(body.message).not.toContain('Forbidden by GFE');

    // JSON 403 from an intermediary must also normalize to 503 rather than leaking raw 403 JSON.
    vi.spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(
        new Response('mock-oidc-jwt-2', {
          status: 200,
          headers: { 'Content-Type': 'text/plain' },
        }),
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ error: 'iam_forbidden' }), {
          status: 403,
          headers: { 'Content-Type': 'application/json' },
        }),
      );
    const json403Res = await invokeAction(
      makePostRequest({ email: 'buyer@example.com', formToken: makeValidToken() }),
    );
    expect(json403Res.status).toBe(503);
    expect(((await json403Res.json()) as { code: string }).code).toBe('ERR_UPSTREAM_UNAVAILABLE');
  });

  it('returns 503 PublicAppError when GCP OIDC metadata server fails for *.run.app', async () => {
    process.env['AI_ASK_URL'] = 'https://ai-ask-test.us-central1.run.app';
    vi.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('metadata unreachable'));

    const res = await invokeAction(
      makePostRequest({ email: 'buyer@example.com', formToken: makeValidToken() }),
    );

    expect(res.status).toBe(503);
    const body = (await res.json()) as { code: string };
    expect(body.code).toBe('ERR_UPSTREAM_UNAVAILABLE');
  });

  it('returns 503 PublicAppError when ai-ask is unreachable', async () => {
    vi.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('ECONNREFUSED'));
    const res = await invokeAction(
      makePostRequest({ email: 'buyer@example.com', formToken: makeValidToken() }),
    );

    expect(res.status).toBe(503);
    const body = (await res.json()) as { code: string };
    expect(body.code).toBe('ERR_UPSTREAM_UNAVAILABLE');
  });

  it('trims trailing slashes on AI_ASK_URL before calling /v1/pricing-followup', async () => {
    process.env['AI_ASK_URL'] = 'http://127.0.0.1:4199///';
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );

    const res = await invokeAction(
      makePostRequest({ email: 'buyer@example.com', formToken: makeValidToken() }),
    );
    expect(res.status).toBe(200);
    const [url] = fetchSpy.mock.calls[0] ?? [];
    expect(url).toBe('http://127.0.0.1:4199/v1/pricing-followup');
  });
});
