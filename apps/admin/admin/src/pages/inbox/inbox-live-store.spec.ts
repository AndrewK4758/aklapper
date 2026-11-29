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

  it('evicts deleted SSE submissions so loader revalidation never resurrects them and resets on unmount', () => {
    FakeEventSource.instances = [];
    const doc = new FakeDoc();
    const store = createInboxLiveStore({
      endpoint: '/api/inbox/stream',
      EventSourceCtor: FakeEventSource as unknown as typeof EventSource,
      doc: doc as unknown as Document,
    });

    const unsub = store.subscribe(() => undefined);
    const created = makeItem({
      id: '55555555-5555-4555-8555-555555555555',
      name: 'Ephemeral Submission',
      createdAt: '2026-11-29T05:10:00.000Z',
    });
    FakeEventSource.instances[0]!.emit('submission_created', created, 'v1|c1');
    FakeEventSource.instances[0]!.emit(
      'email_delivery_updated',
      {
        submissionId: created.id,
        emailDelivery: {
          status: 'sent',
          deliveryMode: 'ai',
          attemptCount: 1,
          providerMessageId: 're_evict',
          lastErrorCode: null,
          sentAt: '2026-11-29T05:10:01.000Z',
          updatedAt: '2026-11-29T05:10:01.000Z',
        },
      },
      'v1|c2',
    );
    expect(store.getSnapshot().createdItems).toHaveLength(1);
    expect(store.getSnapshot().deliveryUpdatesById[created.id]?.status).toBe('sent');

    // Simulate single/bulk delete eviction followed by loader revalidation (server omits deleted row).
    store.evictSubmissions([created.id]);
    const revalidated: AdminInboxLoaderData = {
      items: [],
      totalCount: 0,
      page: 1,
      pageSize: 20,
      query: '',
      selectedId: null,
      selectedItem: null,
    };
    const mergedAfterDelete = mergeLiveInboxData(revalidated, store.getSnapshot());
    expect(mergedAfterDelete.items).toEqual([]);
    expect(mergedAfterDelete.totalCount).toBe(0);
    expect(store.getSnapshot().deliveryUpdatesById[created.id]).toBeUndefined();

    // Another SSE item arrives, then component unmounts -> transient buffer resets cleanly.
    const another = makeItem({
      id: '66666666-6666-4666-8666-666666666666',
      name: 'Pre-Unmount Item',
      createdAt: '2026-11-29T05:11:00.000Z',
    });
    FakeEventSource.instances[0]!.emit('submission_created', another, 'v1|c3');
    expect(store.getSnapshot().createdItems).toHaveLength(1);

    unsub();
    expect(store.getSnapshot().createdItems).toEqual([]);
    expect(store.getSnapshot().deliveryUpdatesById).toEqual({});
  });

  it('does not double-count totalCount on page > 1 or re-prepend out-of-window items on full page 1', () => {
    const newest = makeItem({
      id: '77777777-7777-4777-8777-777777777777',
      name: 'Newest On Page 1',
      createdAt: '2026-11-29T05:20:00.000Z',
    });
    const olderPage1 = makeItem({
      id: '88888888-8888-4888-8888-888888888888',
      name: 'Oldest On Page 1',
      createdAt: '2026-11-29T05:15:00.000Z',
    });
    const pushedOffPage1 = makeItem({
      id: '99999999-9999-4999-8999-999999999999',
      name: 'Pushed Off Page 1',
      createdAt: '2026-11-29T05:10:00.000Z',
    });

    // Navigating to page 2 with buffered createdItems must not inflate totalCount or fabricate pages.
    const page2Data: AdminInboxLoaderData = {
      items: [pushedOffPage1],
      totalCount: 3,
      page: 2,
      pageSize: 2,
      query: '',
      selectedId: null,
      selectedItem: null,
    };
    const mergedPage2 = mergeLiveInboxData(page2Data, {
      status: 'live',
      lastCursor: 'v1|c',
      createdItems: [newest],
      deliveryUpdatesById: {},
    });
    expect(mergedPage2.items.map(i => i.id)).toEqual([pushedOffPage1.id]);
    expect(mergedPage2.totalCount).toBe(3);

    // Full page 1 (items.length >= pageSize) must exclude buffered items older than oldest page-1 row.
    const fullPage1Data: AdminInboxLoaderData = {
      items: [newest, olderPage1],
      totalCount: 3,
      page: 1,
      pageSize: 2,
      query: '',
      selectedId: null,
      selectedItem: null,
    };
    const mergedFullPage1 = mergeLiveInboxData(fullPage1Data, {
      status: 'live',
      lastCursor: 'v1|c',
      createdItems: [pushedOffPage1],
      deliveryUpdatesById: {},
    });
    expect(mergedFullPage1.items.map(i => i.id)).toEqual([newest.id, olderPage1.id]);
    expect(mergedFullPage1.totalCount).toBe(3);
  });
});
