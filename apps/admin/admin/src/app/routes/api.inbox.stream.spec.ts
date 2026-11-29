import { beforeEach, describe, expect, it, vi } from 'vitest';

const { requireAdminSessionMock, streamAdminInboxEventsViaGrpcMock } = vi.hoisted(() => ({
  requireAdminSessionMock: vi.fn<(...args: unknown[]) => unknown>(),
  streamAdminInboxEventsViaGrpcMock:
    vi.fn<
      (
        sessionId: string,
        opts: { readonly cursor?: string; readonly signal?: AbortSignal },
        ctx?: unknown,
      ) => AsyncIterable<unknown>
    >(),
}));

vi.mock('../admin-ops.server', () => ({
  requireAdminSession: requireAdminSessionMock,
}));

vi.mock('@aklapper/node-runtime/grpc', async importOriginal => {
  const original = await importOriginal<typeof import('@aklapper/node-runtime/grpc')>();
  return {
    ...original,
    streamAdminInboxEventsViaGrpc: streamAdminInboxEventsViaGrpcMock,
  };
});

import { extractBoundedInboxCursor, loader } from './api.inbox.stream';

describe('GET /api/inbox/stream resource route', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('prefers Last-Event-ID over ?cursor= and rejects oversized cursors', () => {
    const req1 = new Request('https://admin.andrew-k.us/api/inbox/stream?cursor=v1|from-query', {
      headers: { 'Last-Event-ID': 'v1|from-header' },
    });
    expect(extractBoundedInboxCursor(req1)).toBe('v1|from-header');

    const req2 = new Request('https://admin.andrew-k.us/api/inbox/stream?cursor=v1|from-query');
    expect(extractBoundedInboxCursor(req2)).toBe('v1|from-query');

    const req3 = new Request(
      `https://admin.andrew-k.us/api/inbox/stream?cursor=${'a'.repeat(300)}`,
    );
    expect(extractBoundedInboxCursor(req3)).toBeUndefined();
  });

  it('rejects unauthenticated requests with 401 before opening any upstream gRPC stream', async () => {
    requireAdminSessionMock.mockRejectedValueOnce(
      Response.json({ error: 'UNAUTHORIZED' }, { status: 401 }),
    );

    const req = new Request('https://admin.andrew-k.us/api/inbox/stream');
    let caught: unknown;
    try {
      await loader({ request: req, params: {}, context: {} } as never);
    } catch (err) {
      caught = err;
    }

    expect(caught).toBeInstanceOf(Response);
    const res = caught as Response;
    expect(res.status).toBe(401);
    expect(res.headers.get('content-type')).toContain('application/json');
    expect(streamAdminInboxEventsViaGrpcMock).not.toHaveBeenCalled();
  });

  it('returns fail-closed 503 when upstream auth verification is unavailable', async () => {
    requireAdminSessionMock.mockRejectedValueOnce(
      Response.json(
        {
          code: 'ERR_UPSTREAM_UNAVAILABLE',
          status: 503,
          message: 'Admin authentication service unavailable.',
          action: 'Retry shortly.',
          correlationId: 'corr-503-test',
        },
        { status: 503 },
      ),
    );

    const req = new Request('https://admin.andrew-k.us/api/inbox/stream');
    let caught: unknown;
    try {
      await loader({ request: req, params: {}, context: {} } as never);
    } catch (err) {
      caught = err;
    }

    expect(caught).toBeInstanceOf(Response);
    const res = caught as Response;
    expect(res.status).toBe(503);
    const body = (await res.json()) as { correlationId?: string };
    expect(body.correlationId).toBe('corr-503-test');
    expect(streamAdminInboxEventsViaGrpcMock).not.toHaveBeenCalled();
  });

  it('returns 200 text/event-stream with required headers, leading connected frame, and abort propagation', async () => {
    const cursor =
      'v1|2026-11-29T05:00:00Z|11111111-1111-4111-8111-111111111111|2026-11-29T05:00:00Z|11111111-1111-4111-8111-111111111111';
    requireAdminSessionMock.mockResolvedValueOnce({
      session: { sessionId: 'sess-123', userId: 'usr-1', role: 'admin' },
    });

    let capturedSignal: AbortSignal | undefined;
    streamAdminInboxEventsViaGrpcMock.mockImplementationOnce(
      (_sessionId: string, opts: { cursor?: string; signal?: AbortSignal }) => {
        capturedSignal = opts.signal;
        return (async function* () {
          yield {
            cursor,
            event: {
              case: 'connected',
              value: {
                cursor,
                serverTime: '2026-11-29T05:00:00Z',
              },
            },
          };
          await new Promise<void>(resolve => {
            opts.signal?.addEventListener('abort', () => resolve(), { once: true });
          });
        })();
      },
    );

    const controller = new AbortController();
    const req = new Request('https://admin.andrew-k.us/api/inbox/stream', {
      headers: { 'Last-Event-ID': cursor },
      signal: controller.signal,
    });

    const res = await loader({ request: req, params: {}, context: {} } as never);

    expect(res.status).toBe(200);
    expect(res.headers.get('content-type')).toBe('text/event-stream; charset=utf-8');
    expect(res.headers.get('cache-control')).toContain('no-cache');
    expect(res.headers.get('cache-control')).toContain('no-transform');
    expect(res.headers.get('x-accel-buffering')).toBe('no');
    expect(res.headers.get('x-correlation-id')).toBeTruthy();

    expect(streamAdminInboxEventsViaGrpcMock).toHaveBeenCalledWith(
      'sess-123',
      expect.objectContaining({ cursor }),
      expect.any(Object),
    );

    const reader = res.body?.getReader();
    expect(reader).toBeDefined();
    const firstChunk = await reader!.read();
    const text = new TextDecoder().decode(firstChunk.value);
    expect(text).toContain(`id: ${cursor}\n`);
    expect(text).toContain('event: connected\n');

    controller.abort();
    await reader!.cancel();
    expect(capturedSignal?.aborted).toBe(true);
  });
});
