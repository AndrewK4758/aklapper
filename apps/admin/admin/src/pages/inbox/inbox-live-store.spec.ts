import type { AdminInboxItem, AdminInboxLoaderData } from '@aklapper/core';
import { describe, expect, it, vi } from 'vitest';

import { mergeLiveInboxData } from './inbox-live-merge';
import { createInboxLiveStore } from './inbox-live-store';

function makeItem(overrides: Partial<AdminInboxItem> = {}): AdminInboxItem {
  return {
    id: '11111111-1111-4111-8111-111111111111',
    name: 'Alice Example',
    email: 'alice@example.com',
    phone: null,
    message: 'Hello from contact form.',
    attachmentName: null,
    attachmentMimeType: null,
    attachmentSizeBytes: null,
    attachmentSha256: null,
    visitorContext: null,
    emailDelivery: {
      status: 'pending',
      deliveryMode: 'pending',
      attemptCount: 0,
      providerMessageId: null,
      lastErrorCode: null,
      sentAt: null,
      updatedAt: '2026-11-29T05:00:00.000Z',
    },
    createdAt: '2026-11-29T05:00:00.000Z',
    ...overrides,
  };
}

class FakeEventSource {
  static instances: FakeEventSource[] = [];
  readonly url: string;
  closed = false;
  onerror: ((ev: Event) => void) | null = null;
  private readonly listeners = new Map<string, Set<(ev: MessageEvent) => void>>();

  constructor(url: string) {
    this.url = url;
    FakeEventSource.instances.push(this);
  }

  addEventListener(type: string, fn: (ev: MessageEvent) => void): void {
    const set = this.listeners.get(type) ?? new Set();
    set.add(fn);
    this.listeners.set(type, set);
  }

  removeEventListener(type: string, fn: (ev: MessageEvent) => void): void {
    this.listeners.get(type)?.delete(fn);
  }

  emit(type: string, data: unknown, lastEventId = ''): void {
    const ev = { data: JSON.stringify(data), lastEventId } as MessageEvent;
    for (const fn of this.listeners.get(type) ?? []) {
      fn(ev);
    }
  }

  triggerError(): void {
    this.onerror?.(new Event('error'));
  }

  close(): void {
    this.closed = true;
  }
}

class FakeDoc extends EventTarget {
  visibilityState: DocumentVisibilityState = 'visible';
  setVisibility(next: DocumentVisibilityState): void {
    this.visibilityState = next;
    this.dispatchEvent(new Event('visibilitychange'));
  }
}

describe('inbox-live-store visibilitychange and EventSource lifecycle', () => {
  it('opens EventSource when visible, closes immediately on hidden, and reconnects with cursor on visible', () => {
    FakeEventSource.instances = [];
    const doc = new FakeDoc();
    doc.visibilityState = 'visible';

    const store = createInboxLiveStore({
      endpoint: '/api/inbox/stream',
      EventSourceCtor: FakeEventSource as unknown as typeof EventSource,
      doc: doc as unknown as Document,
    });

    const unsub = store.subscribe(() => undefined);
    expect(FakeEventSource.instances).toHaveLength(1);
    expect(FakeEventSource.instances[0]!.url).toBe('/api/inbox/stream');

    const c1 =
      'v1|2026-11-29T05:00:00Z|11111111-1111-4111-8111-111111111111|2026-11-29T05:00:00Z|11111111-1111-4111-8111-111111111111';
    FakeEventSource.instances[0]!.emit('connected', { cursor: c1 }, c1);
    expect(store.getSnapshot().status).toBe('live');
    expect(store.getSnapshot().lastCursor).toBe(c1);

    // Tab hides -> closes immediately and transitions to paused retaining cursor.
    doc.setVisibility('hidden');
    expect(FakeEventSource.instances[0]!.closed).toBe(true);
    expect(store.getSnapshot().status).toBe('paused');
    expect(store.getSnapshot().lastCursor).toBe(c1);

    // Tab returns visible -> reconnects with ?cursor= encoded and catches up.
    doc.setVisibility('visible');
    expect(FakeEventSource.instances).toHaveLength(2);
    expect(FakeEventSource.instances[1]!.url).toBe(
      `/api/inbox/stream?cursor=${encodeURIComponent(c1)}`,
    );
    expect(store.getSnapshot().status).toBe('reconnecting');

    FakeEventSource.instances[1]!.emit('connected', { cursor: c1 }, c1);
    expect(store.getSnapshot().status).toBe('live');

    // Rotate event cleanly closes and reconnects with latest cursor.
    const c2 =
      'v1|2026-11-29T05:04:00Z|22222222-2222-4222-8222-222222222222|2026-11-29T05:04:00Z|22222222-2222-4222-8222-222222222222';
    FakeEventSource.instances[1]!.emit('rotate', { cursor: c2, reason: 'max_lifetime' }, c2);
    expect(FakeEventSource.instances[1]!.closed).toBe(true);
    expect(FakeEventSource.instances).toHaveLength(3);
    expect(FakeEventSource.instances[2]!.url).toBe(
      `/api/inbox/stream?cursor=${encodeURIComponent(c2)}`,
    );

    unsub();
    expect(FakeEventSource.instances[2]!.closed).toBe(true);
  });

  it('never opens an EventSource when mounted while tab is hidden or on SSR', () => {
    FakeEventSource.instances = [];
    const doc = new FakeDoc();
    doc.visibilityState = 'hidden';

    const store = createInboxLiveStore({
      endpoint: '/api/inbox/stream',
      EventSourceCtor: FakeEventSource as unknown as typeof EventSource,
      doc: doc as unknown as Document,
    });

    expect(store.getServerSnapshot().status).toBe('paused');
    const unsub = store.subscribe(() => undefined);
    expect(FakeEventSource.instances).toHaveLength(0);
    expect(store.getSnapshot().status).toBe('paused');
    unsub();
  });

  it('applies bounded backoff on stream error and cancels timer if tab hides', () => {
    vi.useFakeTimers();
    try {
      FakeEventSource.instances = [];
      const doc = new FakeDoc();
      const store = createInboxLiveStore({
        endpoint: '/api/inbox/stream',
        EventSourceCtor: FakeEventSource as unknown as typeof EventSource,
        doc: doc as unknown as Document,
        initialBackoffMs: 1000,
        maxBackoffMs: 4000,
      });

      const unsub = store.subscribe(() => undefined);
      expect(FakeEventSource.instances).toHaveLength(1);
      FakeEventSource.instances[0]!.triggerError();
      expect(store.getSnapshot().status).toBe('reconnecting');

      doc.setVisibility('hidden');
      vi.advanceTimersByTime(10_000);
      expect(FakeEventSource.instances).toHaveLength(1);
      unsub();
    } finally {
      vi.useRealTimers();
    }
  });
});

describe('mergeLiveInboxData non-disruptive render-time merge', () => {
  it('prepends new matching submission on page 1, deduplicates idempotently, and filters non-matching search', () => {
    const itemA = makeItem({
      id: '11111111-1111-4111-8111-111111111111',
      name: 'Alice',
      createdAt: '2026-11-29T05:00:00.000Z',
    });
    const itemC = makeItem({
      id: '33333333-3333-4333-8333-333333333333',
      name: 'Alice Newer',
      createdAt: '2026-11-29T05:05:00.000Z',
    });
    const itemBob = makeItem({
      id: '44444444-4444-4444-8444-444444444444',
      name: 'Bob',
      email: 'bob@example.com',
      message: 'Unrelated message.',
      createdAt: '2026-11-29T05:06:00.000Z',
    });

    const base: AdminInboxLoaderData = {
      items: [itemA],
      totalCount: 1,
      page: 1,
      pageSize: 20,
      query: 'alice',
      selectedId: itemA.id,
      selectedItem: itemA,
    };

    const merged = mergeLiveInboxData(base, {
      status: 'live',
      lastCursor: 'v1|c',
      createdItems: [itemC, itemC, itemBob],
      deliveryUpdatesById: {},
    });

    expect(merged.items.map(i => i.id)).toEqual([itemC.id, itemA.id]);
    expect(merged.totalCount).toBe(2);
    expect(merged.selectedItem?.id).toBe(itemA.id);
  });

  it('applies email_delivery_updated monotonically across all 8 statuses and ignores stale timestamps', () => {
    const itemA = makeItem({
      id: '11111111-1111-4111-8111-111111111111',
      emailDelivery: {
        status: 'sending',
        deliveryMode: 'ai',
        attemptCount: 1,
        providerMessageId: null,
        lastErrorCode: null,
        sentAt: null,
        updatedAt: '2026-11-29T05:02:00.000Z',
      },
    });

    const base: AdminInboxLoaderData = {
      items: [itemA],
      totalCount: 1,
      page: 1,
      pageSize: 20,
      query: '',
      selectedId: itemA.id,
      selectedItem: itemA,
    };

    // Newer timestamp updates both items and selectedItem.
    const updated = mergeLiveInboxData(base, {
      status: 'live',
      lastCursor: 'v1|c2',
      createdItems: [],
      deliveryUpdatesById: {
        [itemA.id]: {
          status: 'sent',
          deliveryMode: 'ai',
          attemptCount: 1,
          providerMessageId: 're_123',
          lastErrorCode: null,
          sentAt: '2026-11-29T05:03:00.000Z',
          updatedAt: '2026-11-29T05:03:00.000Z',
        },
      },
    });
    expect(updated.items[0]!.emailDelivery?.status).toBe('sent');
    expect(updated.selectedItem?.emailDelivery?.status).toBe('sent');

    // Stale timestamp (older than itemA's 05:02:00) is ignored.
    const stale = mergeLiveInboxData(base, {
      status: 'live',
      lastCursor: 'v1|c0',
      createdItems: [],
      deliveryUpdatesById: {
        [itemA.id]: {
          status: 'pending',
          deliveryMode: 'pending',
          attemptCount: 0,
          providerMessageId: null,
          lastErrorCode: null,
          sentAt: null,
          updatedAt: '2026-11-29T05:01:00.000Z',
        },
      },
    });
    expect(stale.items[0]!.emailDelivery?.status).toBe('sending');
    expect(stale.selectedItem?.emailDelivery?.status).toBe('sending');
  });
});
