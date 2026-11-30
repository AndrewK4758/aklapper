import { afterEach, describe, expect, it, vi } from 'vitest';

import { action, loader } from './api.pricing-followup';

describe('portal /api/pricing-followup proxy route', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    delete process.env['AI_ASK_URL'];
  });

  it('rejects GET with 405 Method Not Allowed', () => {
    const res = loader();
    expect(res.status).toBe(405);
    expect(res.headers.get('Allow')).toBe('POST');
  });

  it('forwards POST payload and Retry-After header from ai-ask', async () => {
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

    const req = new Request('https://andrew-k.us/api/pricing-followup', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        'X-Forwarded-For': '203.0.113.42',
      },
      body: JSON.stringify({ email: 'buyer@example.com' }),
    });

    const res = await action({
      request: req,
      params: {},
      context: {} as never,
      url: new URL('https://andrew-k.us/api/pricing-followup'),
      pattern: '/api/pricing-followup',
    } as never);

    expect(res.status).toBe(429);
    expect(res.headers.get('Retry-After')).toBe('3600');
    expect(res.headers.get('X-Correlation-Id')).toBeTruthy();
    expect(fetchSpy).toHaveBeenCalledTimes(1);
    const [url, init] = fetchSpy.mock.calls[0] ?? [];
    expect(url).toBe('http://127.0.0.1:4199/v1/pricing-followup');
    const forwardedHeaders = new Headers(init?.headers);
    expect(forwardedHeaders.get('X-Forwarded-For')).toBe('203.0.113.42');
  });

  it('returns 503 PublicAppError when ai-ask is unreachable', async () => {
    vi.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('ECONNREFUSED'));
    const req = new Request('https://andrew-k.us/api/pricing-followup', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ email: 'buyer@example.com' }),
    });

    const res = await action({
      request: req,
      params: {},
      context: {} as never,
      url: new URL('https://andrew-k.us/api/pricing-followup'),
      pattern: '/api/pricing-followup',
    } as never);

    expect(res.status).toBe(503);
    const body = (await res.json()) as { code: string };
    expect(body.code).toBe('ERR_UPSTREAM_UNAVAILABLE');
  });
});
