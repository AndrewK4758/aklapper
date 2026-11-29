import {
  AdminInboxItemSchema,
  ContactEmailDeliverySummarySchema,
  type AdminInboxItem,
  type ContactEmailDeliverySummary,
} from '@aklapper/core';

import {
  shouldApplyDeliveryUpdate,
  type InboxLiveSnapshot,
  type InboxLiveStatus,
} from './inbox-live-merge';

export interface InboxLiveStoreOptions {
  readonly endpoint?: string;
  readonly EventSourceCtor?: typeof EventSource;
  readonly doc?: Document;
  readonly initialBackoffMs?: number;
  readonly maxBackoffMs?: number;
}

export interface InboxLiveStore {
  readonly subscribe: (listener: () => void) => () => void;
  readonly getSnapshot: () => InboxLiveSnapshot;
  readonly getServerSnapshot: () => InboxLiveSnapshot;
  readonly evictSubmissions: (ids: readonly string[]) => void;
}

const SERVER_SNAPSHOT: InboxLiveSnapshot = {
  status: 'paused',
  lastCursor: null,
  createdItems: [],
  deliveryUpdatesById: {},
};

const MAX_BUFFERED_CREATED_ITEMS = 100;

function parseJsonRecord(raw: string): Record<string, unknown> | null {
  try {
    const parsed: unknown = JSON.parse(raw);
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed as Record<string, unknown>;
    }
    return null;
  } catch {
    return null;
  }
}

export function createInboxLiveStore(options: InboxLiveStoreOptions = {}): InboxLiveStore {
  const endpoint = options.endpoint ?? '/api/inbox/stream';
  const initialBackoffMs = options.initialBackoffMs ?? 1_000;
  const maxBackoffMs = options.maxBackoffMs ?? 30_000;

  let snapshot: InboxLiveSnapshot = SERVER_SNAPSHOT;
  const listeners = new Set<() => void>();
  let eventSource: EventSource | null = null;
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  let backoffAttempt = 0;

  const resolveDoc = (): Document | undefined =>
    options.doc ?? (typeof document !== 'undefined' ? document : undefined);

  const resolveEventSourceCtor = (): typeof EventSource | undefined =>
    options.EventSourceCtor ?? (typeof EventSource !== 'undefined' ? EventSource : undefined);

  const emit = (): void => {
    for (const listener of listeners) {
      listener();
    }
  };

  const setSnapshot = (next: InboxLiveSnapshot): void => {
    snapshot = next;
    emit();
  };

  const updateStatus = (status: InboxLiveStatus): void => {
    if (snapshot.status === status) return;
    setSnapshot({ ...snapshot, status });
  };

  const clearReconnectTimer = (): void => {
    if (reconnectTimer !== null) {
      clearTimeout(reconnectTimer);
      reconnectTimer = null;
    }
  };

  const closeStream = (): void => {
    clearReconnectTimer();
    if (eventSource) {
      eventSource.close();
      eventSource = null;
    }
  };

  const openStream = (): void => {
    const doc = resolveDoc();
    const EventSourceCtor = resolveEventSourceCtor();
    if (!doc || !EventSourceCtor || doc.visibilityState !== 'visible') {
      closeStream();
      updateStatus('paused');
      return;
    }

    closeStream();
    updateStatus('reconnecting');

    const url = snapshot.lastCursor
      ? `${endpoint}?cursor=${encodeURIComponent(snapshot.lastCursor)}`
      : endpoint;
    const es = new EventSourceCtor(url);
    eventSource = es;

    es.addEventListener('connected', ev => {
      if (eventSource !== es) return;
      const msg = ev as MessageEvent<string>;
      const payload = parseJsonRecord(msg.data);
      const cursor =
        (typeof payload?.cursor === 'string' && payload.cursor) ||
        msg.lastEventId ||
        snapshot.lastCursor;
      backoffAttempt = 0;
      setSnapshot({
        ...snapshot,
        status: 'live',
        lastCursor: cursor ?? null,
      });
    });

    es.addEventListener('submission_created', ev => {
      if (eventSource !== es) return;
      const msg = ev as MessageEvent<string>;
      const payload = parseJsonRecord(msg.data);
      const parsed = AdminInboxItemSchema.safeParse(payload);
      if (!parsed.success) return;

      const item: AdminInboxItem = parsed.data;
      const deduped = [item, ...snapshot.createdItems.filter(existing => existing.id !== item.id)];
      const bounded = deduped.slice(0, MAX_BUFFERED_CREATED_ITEMS);
      setSnapshot({
        ...snapshot,
        lastCursor: msg.lastEventId || snapshot.lastCursor,
        createdItems: bounded,
      });
    });

    es.addEventListener('email_delivery_updated', ev => {
      if (eventSource !== es) return;
      const msg = ev as MessageEvent<string>;
      const payload = parseJsonRecord(msg.data);
      const submissionId = typeof payload?.submissionId === 'string' ? payload.submissionId : '';
      const parsed = ContactEmailDeliverySummarySchema.safeParse(payload?.emailDelivery);
      if (!submissionId || !parsed.success) return;

      const incoming: ContactEmailDeliverySummary = parsed.data;
      const existing = snapshot.deliveryUpdatesById[submissionId];
      if (!shouldApplyDeliveryUpdate(existing, incoming)) {
        if (msg.lastEventId && msg.lastEventId !== snapshot.lastCursor) {
          setSnapshot({ ...snapshot, lastCursor: msg.lastEventId });
        }
        return;
      }

      setSnapshot({
        ...snapshot,
        lastCursor: msg.lastEventId || snapshot.lastCursor,
        deliveryUpdatesById: {
          ...snapshot.deliveryUpdatesById,
          [submissionId]: incoming,
        },
      });
    });

    es.addEventListener('rotate', ev => {
      if (eventSource !== es) return;
      const msg = ev as MessageEvent<string>;
      const payload = parseJsonRecord(msg.data);
      const cursor =
        (typeof payload?.cursor === 'string' && payload.cursor) ||
        msg.lastEventId ||
        snapshot.lastCursor;
      backoffAttempt = 0;
      setSnapshot({
        ...snapshot,
        status: 'reconnecting',
        lastCursor: cursor ?? null,
      });
      if (listeners.size > 0 && resolveDoc()?.visibilityState === 'visible') {
        openStream();
      } else {
        closeStream();
        updateStatus('paused');
      }
    });

    es.onerror = () => {
      if (eventSource !== es) return;
      closeStream();
      if (listeners.size === 0 || resolveDoc()?.visibilityState !== 'visible') {
        updateStatus('paused');
        return;
      }
      updateStatus('reconnecting');
      const delayMs = Math.min(initialBackoffMs * 2 ** backoffAttempt, maxBackoffMs);
      backoffAttempt += 1;
      reconnectTimer = setTimeout(() => {
        reconnectTimer = null;
        if (listeners.size > 0 && resolveDoc()?.visibilityState === 'visible') {
          openStream();
        }
      }, delayMs);
    };
  };

  const handleVisibilityChange = (): void => {
    const doc = resolveDoc();
    if (!doc) return;
    if (doc.visibilityState === 'hidden') {
      closeStream();
      updateStatus('paused');
    } else if (doc.visibilityState === 'visible' && listeners.size > 0) {
      backoffAttempt = 0;
      openStream();
    }
  };

  const evictSubmissions = (ids: readonly string[]): void => {
    if (ids.length === 0) return;
    const evicted = new Set(ids);
    const nextCreated = snapshot.createdItems.filter(item => !evicted.has(item.id));
    let deliveryChanged = false;
    const nextDeliveries: Record<string, ContactEmailDeliverySummary> = {};
    for (const [key, value] of Object.entries(snapshot.deliveryUpdatesById)) {
      if (evicted.has(key)) {
        deliveryChanged = true;
      } else {
        nextDeliveries[key] = value;
      }
    }
    if (nextCreated.length === snapshot.createdItems.length && !deliveryChanged) {
      return;
    }
    setSnapshot({
      ...snapshot,
      createdItems: nextCreated,
      deliveryUpdatesById: deliveryChanged ? nextDeliveries : snapshot.deliveryUpdatesById,
    });
  };

  return {
    subscribe(listener: () => void): () => void {
      listeners.add(listener);
      const doc = resolveDoc();
      if (listeners.size === 1 && doc) {
        doc.addEventListener('visibilitychange', handleVisibilityChange);
        if (doc.visibilityState === 'visible') {
          openStream();
        } else {
          updateStatus('paused');
        }
      }
      return () => {
        listeners.delete(listener);
        if (listeners.size === 0) {
          doc?.removeEventListener('visibilitychange', handleVisibilityChange);
          closeStream();
          snapshot = SERVER_SNAPSHOT;
        }
      };
    },
    getSnapshot: () => snapshot,
    getServerSnapshot: () => SERVER_SNAPSHOT,
    evictSubmissions,
  };
}

export const adminInboxLiveStore = createInboxLiveStore();
