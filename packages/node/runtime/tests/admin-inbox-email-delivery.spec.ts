import { createServer } from 'node:http2';
import type { AddressInfo } from 'node:net';

import { create } from '@bufbuild/protobuf';
import { connectNodeAdapter } from '@connectrpc/connect-node';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import {
  clearGoGrpcTransportCacheForTest,
  listAdminContactSubmissionsViaGrpc,
} from '../src/grpc.ts';
import {
  AdminInboxItemSchema as ProtoAdminInboxItemSchema,
  AdminInboxService,
  ContactEmailDeliverySummarySchema as ProtoContactEmailDeliverySummarySchema,
  ListContactSubmissionsResponseSchema,
} from '../src/grpc/gen/admin/v1/inbox_pb.ts';

describe('listAdminContactSubmissionsViaGrpc emailDelivery mapping', () => {
  let serverUrl = '';
  let closeServer: (() => Promise<void>) | null = null;

  beforeAll(async () => {
    const adapter = connectNodeAdapter({
      routes: router => {
        router.service(AdminInboxService, {
          async listContactSubmissions() {
            const populated = create(ProtoAdminInboxItemSchema, {
              id: '00000000-0000-4000-8000-000000000010',
              name: 'Ada Lovelace',
              email: 'ada@example.com',
              message: 'Hello from a new submission.',
              createdAt: '2026-11-28T12:00:00.000Z',
              emailDelivery: create(ProtoContactEmailDeliverySummarySchema, {
                status: 'fallback_sent',
                deliveryMode: 'fallback',
                attemptCount: 1,
                providerMessageId: 're_msg_abc',
                sentAt: '2026-11-28T12:00:03.000Z',
                updatedAt: '2026-11-28T12:00:03.000Z',
              }),
            });

            const legacy = create(ProtoAdminInboxItemSchema, {
              id: '00000000-0000-4000-8000-000000000011',
              name: 'Grace Hopper',
              email: 'grace@example.com',
              message: 'Legacy submission prior to delivery tracking.',
              createdAt: '2026-10-01T08:00:00.000Z',
            });

            return create(ListContactSubmissionsResponseSchema, {
              items: [populated, legacy],
              totalCount: 2,
              page: 1,
              pageSize: 20,
              query: '',
              selectedId: populated.id,
              selectedItem: populated,
            });
          },
        });
      },
    });

    const server = createServer(adapter);
    await new Promise<void>(resolve => {
      server.listen(0, '127.0.0.1', () => resolve());
    });
    const addr = server.address() as AddressInfo;
    serverUrl = `http://127.0.0.1:${addr.port}`;
    closeServer = () => new Promise<void>(resolve => server.close(() => resolve()));
  });

  afterAll(async () => {
    clearGoGrpcTransportCacheForTest();
    if (closeServer) {
      await closeServer();
    }
  });

  it('maps populated ContactEmailDeliverySummary and normalizes absent proto emailDelivery to null', async () => {
    const result = await listAdminContactSubmissionsViaGrpc(
      'session-1',
      { page: 1, pageSize: 20 },
      { baseUrl: serverUrl },
    );

    expect(result.items).toHaveLength(2);
    expect(result.items[0]?.emailDelivery).toEqual({
      status: 'fallback_sent',
      deliveryMode: 'fallback',
      attemptCount: 1,
      providerMessageId: 're_msg_abc',
      lastErrorCode: null,
      sentAt: '2026-11-28T12:00:03.000Z',
      updatedAt: '2026-11-28T12:00:03.000Z',
    });
    expect(result.items[1]?.emailDelivery).toBeNull();
    expect(result.selectedItem?.emailDelivery?.status).toBe('fallback_sent');
  });
});
