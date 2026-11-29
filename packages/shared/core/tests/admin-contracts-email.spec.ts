import { describe, expect, it } from 'vitest';

import {
  AdminInboxItemSchema,
  ContactEmailDeliveryModeSchema,
  ContactEmailDeliveryStatusSchema,
  ContactEmailDeliverySummarySchema,
} from '../src/index.ts';

const baseInboxItem = {
  id: '00000000-0000-4000-8000-000000000001',
  name: 'Ada Lovelace',
  email: 'ada@example.com',
  phone: null,
  message: 'Interested in distributed systems consulting.',
  attachmentName: null,
  attachmentMimeType: null,
  attachmentSizeBytes: null,
  attachmentSha256: null,
  visitorContext: null,
  createdAt: '2026-11-28T12:00:00.000Z',
};

describe('ContactEmailDeliverySummarySchema and AdminInboxItemSchema', () => {
  it('accepts every valid delivery status and mode', () => {
    const statuses = [
      'pending',
      'processing',
      'sending',
      'sent',
      'fallback_sent',
      'skipped_cap',
      'skipped_unconfigured',
      'failed',
    ] as const;
    for (const status of statuses) {
      expect(ContactEmailDeliveryStatusSchema.parse(status)).toBe(status);
    }

    const modes = ['pending', 'ai', 'fallback', 'none'] as const;
    for (const mode of modes) {
      expect(ContactEmailDeliveryModeSchema.parse(mode)).toBe(mode);
    }

    expect(() => ContactEmailDeliveryStatusSchema.parse('unknown')).toThrow(/Invalid/i);
    expect(() => ContactEmailDeliveryModeSchema.parse('manual')).toThrow(/Invalid/i);
  });

  it('parses populated emailDelivery metadata on AdminInboxItemSchema', () => {
    const parsed = AdminInboxItemSchema.parse({
      ...baseInboxItem,
      emailDelivery: {
        status: 'fallback_sent',
        deliveryMode: 'fallback',
        attemptCount: 2,
        providerMessageId: 're_msg_123',
        lastErrorCode: null,
        sentAt: '2026-11-28T12:00:05.000Z',
        updatedAt: '2026-11-28T12:00:05.000Z',
      },
    });

    expect(parsed.emailDelivery).toEqual({
      status: 'fallback_sent',
      deliveryMode: 'fallback',
      attemptCount: 2,
      providerMessageId: 're_msg_123',
      lastErrorCode: null,
      sentAt: '2026-11-28T12:00:05.000Z',
      updatedAt: '2026-11-28T12:00:05.000Z',
    });
  });

  it('accepts null and omitted emailDelivery for pre-migration legacy rows', () => {
    const withNull = AdminInboxItemSchema.parse({
      ...baseInboxItem,
      emailDelivery: null,
    });
    expect(withNull.emailDelivery).toBeNull();

    const omitted = AdminInboxItemSchema.parse(baseInboxItem);
    expect(omitted.emailDelivery).toBeUndefined();
  });

  it('rejects negative attemptCount in ContactEmailDeliverySummarySchema', () => {
    expect(() =>
      ContactEmailDeliverySummarySchema.parse({
        status: 'failed',
        deliveryMode: 'none',
        attemptCount: -1,
        providerMessageId: null,
        lastErrorCode: 'enqueue_failed',
        sentAt: null,
        updatedAt: '2026-11-28T12:00:05.000Z',
      }),
    ).toThrow(/Too small|>=0/i);
  });
});
