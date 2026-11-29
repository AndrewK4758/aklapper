import type { ActionErrorMetadata, AdminInboxItem, AdminInboxLoaderData } from '@aklapper/core';
import {
  ActionFeedbackBanner,
  AlertDialog,
  BulkSelectionBar,
  Button,
  Field,
  OscStatusBadge,
  pruneSelectedIds,
  Separator,
  TuiWindow,
} from '@aklapper/ui';
import { useState, useSyncExternalStore } from 'react';
import { Form, Link } from 'react-router';

import { mergeLiveInboxData, type InboxLiveStatus } from './inbox-live-merge';
import { adminInboxLiveStore } from './inbox-live-store';
import { InboxEmailDeliveryStrip } from './InboxEmailDeliveryStrip';
import { InboxSubmissionRow } from './InboxSubmissionRow';
import { InboxVisitorContextStrip } from './InboxVisitorContextStrip';

import styles from './AdminInboxPage.module.css';

export interface AdminInboxActionData extends ActionErrorMetadata {
  ok: boolean;
  message: string;
}

export interface AdminInboxPageProps {
  data: AdminInboxLoaderData;
  actionData?: AdminInboxActionData | null;
}

function formatByteSize(bytes: number | null): string {
  if (bytes === null || bytes < 0) return '0 B';
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

function isValidSha256Hex(value: string | null): boolean {
  return Boolean(value && /^[a-f0-9]{64}$/i.test(value));
}

const LIVE_BADGE_BY_STATUS: Readonly<
  Record<InboxLiveStatus, { readonly state: 'ready' | 'idle' | 'scaling'; readonly label: string }>
> = {
  live: { state: 'ready', label: 'Live' },
  paused: { state: 'idle', label: 'Paused' },
  reconnecting: { state: 'scaling', label: 'Reconnecting' },
};

export function AdminInboxPage({ data, actionData }: AdminInboxPageProps) {
  const liveSnapshot = useSyncExternalStore(
    adminInboxLiveStore.subscribe,
    adminInboxLiveStore.getSnapshot,
    adminInboxLiveStore.getServerSnapshot,
  );
  const mergedData = mergeLiveInboxData(data, liveSnapshot);
  const { items, totalCount, page, pageSize, query } = mergedData;
  const routeSelectedId = mergedData.selectedId ?? null;
  const pinnedItem = mergedData.selectedItem ?? null;
  const liveBadge = LIVE_BADGE_BY_STATUS[liveSnapshot.status];
  const [prevRouteSelectedId, setPrevRouteSelectedId] = useState<string | null>(routeSelectedId);
  const [manualSelectedId, setManualSelectedId] = useState<string | null>(null);
  const [deleteDialogOpen, setDeleteDialogOpen] = useState(false);
  const [rawSelectedIds, setRawSelectedIds] = useState<ReadonlySet<string>>(() => new Set());
  const [bulkDeleteDialogOpen, setBulkDeleteDialogOpen] = useState(false);

  // Pure render-time reset honoring deep-linked ?selected=<id> changes without useEffect.
  if (prevRouteSelectedId !== routeSelectedId) {
    setPrevRouteSelectedId(routeSelectedId);
    setManualSelectedId(null);
  }
  const resolveById = (id: string | null): AdminInboxItem | null => {
    if (!id) return null;
    return items.find(item => item.id === id) ?? (pinnedItem?.id === id ? pinnedItem : null);
  };
  const selectedItem: AdminInboxItem | null =
    resolveById(manualSelectedId) ?? resolveById(routeSelectedId) ?? pinnedItem ?? items[0] ?? null;

  const itemIds = items.map(item => item.id);
  const activeSelectedIds = pruneSelectedIds(rawSelectedIds, itemIds);
  const selectedCount = activeSelectedIds.size;
  const allSelected = items.length > 0 && selectedCount === items.length;
  const indeterminate = selectedCount > 0 && selectedCount < items.length;
  const orderedSelectedIds = itemIds.filter(id => activeSelectedIds.has(id));

  const handleToggleItem = (id: string, checked: boolean) => {
    setRawSelectedIds(prev => {
      const next = new Set(pruneSelectedIds(prev, itemIds));
      if (checked) {
        next.add(id);
      } else {
        next.delete(id);
      }
      return next;
    });
  };

  const handleToggleAll = (checked: boolean) => {
    setRawSelectedIds(checked ? new Set(itemIds) : new Set());
  };

  const handleClearSelection = () => {
    setRawSelectedIds(new Set());
  };

  const totalPages = Math.max(1, Math.ceil(totalCount / Math.max(1, pageSize)));
  const prevPage = page > 1 ? page - 1 : null;
  const nextPage = page < totalPages ? page + 1 : null;

  const buildPageHref = (targetPage: number): string => {
    const params = new URLSearchParams();
    if (query.trim().length > 0) params.set('q', query.trim());
    params.set('page', String(targetPage));
    return `/inbox?${params.toString()}`;
  };

  return (
    <TuiWindow title='Contact Submissions Inbox // Postgres 19'>
      <div className={styles.panel}>
        {actionData ? <ActionFeedbackBanner {...actionData} /> : null}

        <div className={styles.searchBar}>
          <Form method='get' action='/inbox' className={styles.searchForm}>
            <Field.Root>
              <Field.Label>Search Submissions</Field.Label>
              <Field.Control
                name='q'
                type='search'
                placeholder='Name, email, message, or filename...'
                defaultValue={query}
                key={query}
              />
            </Field.Root>
            <Button.Root type='submit' variant='primary' size='sm'>
              <Button.Label>Search</Button.Label>
            </Button.Root>
            {query ? (
              <Button.Link
                render={<Link to='/inbox' prefetch='intent' />}
                variant='ghost'
                size='sm'
              >
                <Button.Label>Clear</Button.Label>
              </Button.Link>
            ) : null}
          </Form>

          <div className={styles.headerMeta}>
            <span data-testid='inbox-live-status'>
              <OscStatusBadge source='sse' state={liveBadge.state} label={liveBadge.label} />
            </span>
            <span className={styles.metaCount}>
              {totalCount} submission{totalCount === 1 ? '' : 's'} · Page {page} of {totalPages}
            </span>
          </div>
        </div>

        <Separator.Root />

        {items.length === 0 && !selectedItem ? (
          <p className={styles.metaCount}>No contact submissions match this filter.</p>
        ) : (
          <div className={styles.splitLayout}>
            <div className={styles.listColumn}>
              <BulkSelectionBar
                totalCount={items.length}
                selectedCount={selectedCount}
                allSelected={allSelected}
                indeterminate={indeterminate}
                onToggleAll={handleToggleAll}
                onClear={handleClearSelection}
                itemLabel='submission'
                actions={
                  <AlertDialog.Root
                    open={bulkDeleteDialogOpen}
                    onOpenChange={setBulkDeleteDialogOpen}
                  >
                    <AlertDialog.Trigger type='button' disabled={selectedCount === 0}>
                      Delete Selected{selectedCount > 0 ? ` (${selectedCount})` : ''}
                    </AlertDialog.Trigger>
                    <AlertDialog.Portal>
                      <AlertDialog.Backdrop />
                      <AlertDialog.Viewport>
                        <AlertDialog.Popup>
                          <AlertDialog.Title>
                            Delete {selectedCount} Contact Submission
                            {selectedCount === 1 ? '' : 's'}?
                          </AlertDialog.Title>
                          <AlertDialog.Description>
                            This permanently deletes {selectedCount} selected contact submission
                            {selectedCount === 1 ? '' : 's'} and any stored attachments from
                            PostgreSQL 19.
                          </AlertDialog.Description>
                          <AlertDialog.Actions>
                            <AlertDialog.Close type='button'>Cancel</AlertDialog.Close>
                            <Form
                              method='post'
                              onSubmit={() => {
                                adminInboxLiveStore.evictSubmissions(orderedSelectedIds);
                                setBulkDeleteDialogOpen(false);
                                setRawSelectedIds(new Set());
                              }}
                            >
                              <input type='hidden' name='intent' value='delete-many' />
                              {orderedSelectedIds.map(id => (
                                <input key={id} type='hidden' name='id' value={id} />
                              ))}
                              <Button.Root type='submit' variant='danger'>
                                <Button.Label>Confirm Bulk Delete</Button.Label>
                              </Button.Root>
                            </Form>
                          </AlertDialog.Actions>
                        </AlertDialog.Popup>
                      </AlertDialog.Viewport>
                    </AlertDialog.Portal>
                  </AlertDialog.Root>
                }
              />

              {items.map(item => (
                <InboxSubmissionRow
                  key={item.id}
                  item={item}
                  isSelected={selectedItem?.id === item.id}
                  isChecked={activeSelectedIds.has(item.id)}
                  onToggle={handleToggleItem}
                  onSelect={setManualSelectedId}
                />
              ))}

              <div className={styles.pager}>
                {prevPage ? (
                  <Button.Link
                    render={<Link to={buildPageHref(prevPage)} prefetch='intent' />}
                    variant='ghost'
                    size='sm'
                  >
                    <Button.Label>Previous</Button.Label>
                  </Button.Link>
                ) : (
                  <span />
                )}
                {nextPage ? (
                  <Button.Link
                    render={<Link to={buildPageHref(nextPage)} prefetch='intent' />}
                    variant='ghost'
                    size='sm'
                  >
                    <Button.Label>Next</Button.Label>
                  </Button.Link>
                ) : (
                  <span />
                )}
              </div>
            </div>

            {selectedItem ? (
              <article className={styles.detailCard} aria-label='Selected submission detail'>
                <div className={styles.detailHeader}>
                  <div>
                    <h2>{selectedItem.name}</h2>
                    <span className={styles.itemSub}>{selectedItem.email}</span>
                  </div>
                  <AlertDialog.Root open={deleteDialogOpen} onOpenChange={setDeleteDialogOpen}>
                    <AlertDialog.Trigger type='button'>Delete Submission</AlertDialog.Trigger>
                    <AlertDialog.Portal>
                      <AlertDialog.Backdrop />
                      <AlertDialog.Viewport>
                        <AlertDialog.Popup>
                          <AlertDialog.Title>Delete Contact Submission?</AlertDialog.Title>
                          <AlertDialog.Description>
                            This permanently deletes the message from {selectedItem.name} (
                            {selectedItem.email}) and any stored attachment from PostgreSQL 19.
                          </AlertDialog.Description>
                          <AlertDialog.Actions>
                            <AlertDialog.Close type='button'>Cancel</AlertDialog.Close>
                            <Form
                              method='post'
                              onSubmit={() => {
                                adminInboxLiveStore.evictSubmissions([selectedItem.id]);
                                setDeleteDialogOpen(false);
                              }}
                            >
                              <input type='hidden' name='intent' value='delete' />
                              <input type='hidden' name='id' value={selectedItem.id} />
                              <Button.Root type='submit' variant='danger'>
                                <Button.Label>Confirm Delete</Button.Label>
                              </Button.Root>
                            </Form>
                          </AlertDialog.Actions>
                        </AlertDialog.Popup>
                      </AlertDialog.Viewport>
                    </AlertDialog.Portal>
                  </AlertDialog.Root>
                </div>

                <div className={styles.metaGrid}>
                  <div>
                    <span className={styles.metaLabel}>Submitted</span>
                    <span>{new Date(selectedItem.createdAt).toLocaleString()}</span>
                  </div>
                  <div>
                    <span className={styles.metaLabel}>Phone</span>
                    <span>{selectedItem.phone ?? '—'}</span>
                  </div>
                  <div>
                    <span className={styles.metaLabel}>Record ID</span>
                    <span>{selectedItem.id}</span>
                  </div>
                </div>

                <InboxVisitorContextStrip context={selectedItem.visitorContext} />
                <InboxEmailDeliveryStrip delivery={selectedItem.emailDelivery ?? null} />

                <pre className={styles.messageBody}>{selectedItem.message}</pre>

                {selectedItem.attachmentName ? (
                  <section className={styles.attachmentCard} aria-label='Attachment verification'>
                    <div className={styles.attachmentRow}>
                      <div>
                        <strong>{selectedItem.attachmentName}</strong>
                        <div className={styles.itemSub}>
                          {selectedItem.attachmentMimeType ?? 'application/octet-stream'} ·{' '}
                          {formatByteSize(selectedItem.attachmentSizeBytes)}
                        </div>
                      </div>
                      <OscStatusBadge
                        source='sha256'
                        state={isValidSha256Hex(selectedItem.attachmentSha256) ? 'ready' : 'error'}
                        label={
                          isValidSha256Hex(selectedItem.attachmentSha256)
                            ? 'SHA-256 Verified'
                            : 'Digest Missing'
                        }
                      />
                    </div>
                    {selectedItem.attachmentSha256 ? (
                      <code className={styles.shaCode}>sha256:{selectedItem.attachmentSha256}</code>
                    ) : null}
                    <div>
                      <Button.Link
                        render={
                          <a
                            href={`/inbox/${selectedItem.id}/attachment`}
                            download={selectedItem.attachmentName}
                            aria-label={`Download ${selectedItem.attachmentName}`}
                          />
                        }
                        variant='primary'
                        size='sm'
                      >
                        <Button.Label>Download Attachment</Button.Label>
                      </Button.Link>
                    </div>
                  </section>
                ) : null}
              </article>
            ) : null}
          </div>
        )}
      </div>
    </TuiWindow>
  );
}
