import type {
  AdminInboxItem,
  AdminInboxLoaderData,
  ContactEmailDeliverySummary,
} from '@aklapper/core';

export type InboxLiveStatus = 'live' | 'paused' | 'reconnecting';

export interface InboxLiveSnapshot {
  readonly status: InboxLiveStatus;
  readonly lastCursor: string | null;
  readonly createdItems: readonly AdminInboxItem[];
  readonly deliveryUpdatesById: Readonly<Record<string, ContactEmailDeliverySummary>>;
}

export function matchesInboxQuery(item: AdminInboxItem, query: string): boolean {
  const needle = query.trim().toLowerCase();
  if (needle.length === 0) return true;
  return (
    item.name.toLowerCase().includes(needle) ||
    item.email.toLowerCase().includes(needle) ||
    item.message.toLowerCase().includes(needle) ||
    (item.attachmentName?.toLowerCase().includes(needle) ?? false)
  );
}

export function shouldApplyDeliveryUpdate(
  current: ContactEmailDeliverySummary | null | undefined,
  incoming: ContactEmailDeliverySummary,
): boolean {
  if (!current) return true;
  const incomingMs = Date.parse(incoming.updatedAt);
  const currentMs = Date.parse(current.updatedAt);
  if (Number.isFinite(incomingMs) && Number.isFinite(currentMs)) {
    return incomingMs >= currentMs;
  }
  return incoming.updatedAt >= current.updatedAt;
}

function applyDeliveryUpdate(
  item: AdminInboxItem,
  updates: Readonly<Record<string, ContactEmailDeliverySummary>>,
): AdminInboxItem {
  const incoming = updates[item.id];
  if (!incoming || !shouldApplyDeliveryUpdate(item.emailDelivery, incoming)) {
    return item;
  }
  return {
    ...item,
    emailDelivery: incoming,
  };
}

function isNewerThanOldestPageItem(item: AdminInboxItem, oldest: AdminInboxItem): boolean {
  const itemMs = Date.parse(item.createdAt);
  const oldestMs = Date.parse(oldest.createdAt);
  if (Number.isFinite(itemMs) && Number.isFinite(oldestMs)) {
    return itemMs > oldestMs;
  }
  return item.createdAt > oldest.createdAt;
}

export function mergeLiveInboxData(
  data: AdminInboxLoaderData,
  live: InboxLiveSnapshot,
): AdminInboxLoaderData {
  const hasLiveCreates = live.createdItems.length > 0;
  const hasDeliveryUpdates = Object.keys(live.deliveryUpdatesById).length > 0;
  if (!hasLiveCreates && !hasDeliveryUpdates) {
    return data;
  }

  const updatedBaseItems = data.items.map(item =>
    applyDeliveryUpdate(item, live.deliveryUpdatesById),
  );
  const mergedSelectedItem = data.selectedItem
    ? applyDeliveryUpdate(data.selectedItem, live.deliveryUpdatesById)
    : null;

  if (data.page !== 1) {
    return {
      ...data,
      items: updatedBaseItems,
      selectedItem: mergedSelectedItem,
    };
  }

  const baseIds = new Set(data.items.map(item => item.id));
  const fullPageOldest =
    data.items.length >= data.pageSize ? data.items[data.items.length - 1] : undefined;

  const dedupedNewById = new Map<string, AdminInboxItem>();
  for (const created of live.createdItems) {
    if (baseIds.has(created.id)) continue;
    if (fullPageOldest && !isNewerThanOldestPageItem(created, fullPageOldest)) continue;
    dedupedNewById.set(created.id, created);
  }

  const netNewMatching = Array.from(dedupedNewById.values())
    .filter(item => matchesInboxQuery(item, data.query))
    .map(item => applyDeliveryUpdate(item, live.deliveryUpdatesById))
    .sort((a, b) => {
      const diff = Date.parse(b.createdAt) - Date.parse(a.createdAt);
      if (Number.isFinite(diff) && diff !== 0) return diff;
      return b.id.localeCompare(a.id);
    });

  return {
    ...data,
    items: [...netNewMatching, ...updatedBaseItems],
    totalCount: data.totalCount + netNewMatching.length,
    selectedItem: mergedSelectedItem,
  };
}
