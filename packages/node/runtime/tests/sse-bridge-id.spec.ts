import { create } from '@bufbuild/protobuf';
import { describe, expect, it, vi } from 'vitest';

import { mapProtoInboxEventToSseFrame } from '../src/grpc/admin-inbox-stream-client.ts';
import { GrpcPayloadContractError } from '../src/grpc/errors.ts';
import {
  AdminInboxItemSchema as ProtoAdminInboxItemSchema,
  ContactEmailDeliverySummarySchema as ProtoContactEmailDeliverySummarySchema,
  InboxEmailDeliveryUpdatedSchema as ProtoInboxEmailDeliveryUpdatedSchema,
  InboxStreamConnectedSchema as ProtoInboxStreamConnectedSchema,
  InboxStreamRotateSchema as ProtoInboxStreamRotateSchema,
  StreamInboxEventsResponseSchema as ProtoStreamInboxEventsResponseSchema,
} from '../src/grpc/gen/admin/v1/inbox_pb.ts';
import {
  bridgeGrpcStreamToSse,
  encodeSseFrame,
  type MappedSseFrame,
} from '../src/grpc/sse-bridge.ts';

async function readStreamText(res: Response): Promise<string> {
  if (!res.body) return '';
  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let out = '';
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    out += decoder.decode(value, { stream: true });
  }
  out += decoder.decode();
  return out;
}

describe('SSE bridge id framing and Cache-Control no-transform', () => {
  it('strips CR/LF and NUL from id and event fields when encoding SSE frames', () => {
    const bytes = encodeSseFrame(
      'connected\n\0',
      { ok: true },
      'v1|2026-11-29T05:00:00Z|0001\r\n\0',
    );
    const text = new TextDecoder().decode(bytes);
    expect(text).toBe('id: v1|2026-11-29T05:00:00Z|0001\nevent: connected\ndata: {"ok":true}\n\n');
  });

  it('omits id line when id is undefined for legacy SSE callers', () => {
    const bytes = encodeSseFrame('token', { text: 'hello' });
    const text = new TextDecoder().decode(bytes);
    expect(text).toBe('event: token\ndata: {"text":"hello"}\n\n');
    expect(text.startsWith('id:')).toBe(false);
  });

  it('defaults Cache-Control to no-cache, no-transform and emits id lines when provided', async () => {
    const chunks: MappedSseFrame[] = [
      { id: 'v1|t1|id1|t1|id1', event: 'connected', data: { cursor: 'v1|t1|id1|t1|id1' } },
      { event: 'token', data: { delta: 'legacy' } },
    ];

    const res = await bridgeGrpcStreamToSse<MappedSseFrame>({
      startStream: () =>
        (async function* () {
          for (const c of chunks) {
            yield c;
          }
        })(),
      mapChunkToSse: chunk => chunk,
      headerTimeoutMs: 2_000,
      heartbeatIntervalMs: 0,
      correlationId: 'corr-sse-id-1',
      source: 'test.sse.bridge',
    });

    expect(res.status).toBe(200);
    expect(res.headers.get('content-type')).toBe('text/event-stream; charset=utf-8');
    expect(res.headers.get('cache-control')).toBe('no-cache, no-transform');
    expect(res.headers.get('x-accel-buffering')).toBe('no');
    expect(res.headers.get('x-correlation-id')).toBe('corr-sse-id-1');

    const body = await readStreamText(res);
    expect(body).toContain(
      'id: v1|t1|id1|t1|id1\nevent: connected\ndata: {"cursor":"v1|t1|id1|t1|id1"}\n\n',
    );
    expect(body).toContain('\nevent: token\ndata: {"delta":"legacy"}\n\n');
  });

  it('maps valid proto inbox stream events to Zod-validated SSE frames with cursor id', () => {
    const cursor =
      'v1|2026-11-29T05:00:00Z|11111111-1111-4111-8111-111111111111|2026-11-29T05:00:00Z|11111111-1111-4111-8111-111111111111';

    const connected = mapProtoInboxEventToSseFrame(
      create(ProtoStreamInboxEventsResponseSchema, {
        cursor,
        event: {
          case: 'connected',
          value: create(ProtoInboxStreamConnectedSchema, {
            cursor,
            serverTime: '2026-11-29T05:00:00Z',
          }),
        },
      }),
    );
    expect(connected).toEqual({
      id: cursor,
      event: 'connected',
      data: { cursor, serverTime: '2026-11-29T05:00:00Z' },
    });

    const created = mapProtoInboxEventToSseFrame(
      create(ProtoStreamInboxEventsResponseSchema, {
        cursor,
        event: {
          case: 'submissionCreated',
          value: create(ProtoAdminInboxItemSchema, {
            id: '11111111-1111-4111-8111-111111111111',
            name: 'Ada Lovelace',
            email: 'ada@example.com',
            message: 'Hello from live SSE stream.',
            createdAt: '2026-11-29T05:00:00Z',
          }),
        },
      }),
    );
    expect(created?.id).toBe(cursor);
    expect(created?.event).toBe('submission_created');

    const delivery = mapProtoInboxEventToSseFrame(
      create(ProtoStreamInboxEventsResponseSchema, {
        cursor,
        event: {
          case: 'emailDeliveryUpdated',
          value: create(ProtoInboxEmailDeliveryUpdatedSchema, {
            submissionId: '11111111-1111-4111-8111-111111111111',
            emailDelivery: create(ProtoContactEmailDeliverySummarySchema, {
              status: 'sent',
              deliveryMode: 'ai',
              attemptCount: 1,
              updatedAt: '2026-11-29T05:00:01Z',
            }),
          }),
        },
      }),
    );
    expect(delivery?.id).toBe(cursor);
    expect(delivery?.event).toBe('email_delivery_updated');

    const rotate = mapProtoInboxEventToSseFrame(
      create(ProtoStreamInboxEventsResponseSchema, {
        cursor,
        event: {
          case: 'rotate',
          value: create(ProtoInboxStreamRotateSchema, {
            cursor,
            reason: 'max_lifetime',
          }),
        },
      }),
    );
    expect(rotate).toEqual({
      id: cursor,
      event: 'rotate',
      data: { cursor, reason: 'max_lifetime' },
    });
  });

  it('throws GrpcPayloadContractError and logs BOUNDARY_FAULT on invalid proto payload', () => {
    const warn = vi.fn<() => void>();
    const badChunk = create(ProtoStreamInboxEventsResponseSchema, {
      cursor: 'v1|bad',
      event: {
        case: 'submissionCreated',
        value: create(ProtoAdminInboxItemSchema, {
          id: 'not-a-uuid',
          name: '',
          email: 'invalid-email',
          message: '',
          createdAt: '',
        }),
      },
    });

    expect(() =>
      mapProtoInboxEventToSseFrame(badChunk, {
        correlationId: 'corr-bad-payload',
        logger: { info: vi.fn<() => void>(), warn, error: vi.fn<() => void>() },
      }),
    ).toThrow(GrpcPayloadContractError);
    expect(warn).toHaveBeenCalledWith(
      expect.objectContaining({
        seam_type: 'BOUNDARY_FAULT',
        event: 'admin.inbox.stream.payload_contract_violated',
        correlationId: 'corr-bad-payload',
      }),
      expect.any(String),
    );
  });
});
