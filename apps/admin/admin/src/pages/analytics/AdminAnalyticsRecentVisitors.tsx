import type {
  AdminAnalyticsFilter,
  AnalyticsRecentVisitor,
  AnalyticsSessionDetail,
} from '@aklapper/core';
import { href, Link, useFetcher } from 'react-router';

import {
  buildAdminAnalyticsHref,
  DEFAULT_ADMIN_ANALYTICS_FILTER,
  formatAnalyticsLocation,
  formatDeviceLabel,
  formatSessionDuration,
} from './analytics-filter-url';

import styles from './AdminAnalyticsPage.module.css';

export interface AdminAnalyticsRecentVisitorsProps {
  readonly visitors: readonly AnalyticsRecentVisitor[];
  readonly totalCount?: number;
  readonly page?: number;
  readonly pageSize?: number;
  readonly filter?: AdminAnalyticsFilter;
}

interface SessionDetailFetcherData {
  readonly intent?: 'session_detail';
  readonly detail?: AnalyticsSessionDetail;
  readonly error?: string;
}

function formatShortTimestamp(iso: string): string {
  return `${iso.slice(0, 10)} ${iso.slice(11, 16)} UTC`;
}

function buildAttributionSummary(visitor: AnalyticsRecentVisitor): string {
  const parts: string[] = [];
  if (visitor.referrerHost) {
    parts.push(visitor.referrerHost);
  } else {
    parts.push('direct');
  }
  if (visitor.refParam) parts.push(`ref=${visitor.refParam}`);
  if (visitor.utmSource) parts.push(`utm=${visitor.utmSource}`);
  if (visitor.utmCampaign) parts.push(`campaign=${visitor.utmCampaign}`);
  return parts.join(' · ');
}

function VisitorSessionCard({ visitor }: { readonly visitor: AnalyticsRecentVisitor }) {
  const modFetcher = useFetcher<{ readonly ok?: boolean; readonly error?: string }>();
  const detailFetcher = useFetcher<SessionDetailFetcherData>();

  const location = formatAnalyticsLocation(visitor.city, visitor.region, visitor.country);
  const device = formatDeviceLabel(visitor.deviceType, visitor.osName, visitor.browserName);
  const attribution = buildAttributionSummary(visitor);
  const loadedTrail = detailFetcher.data?.detail?.fullTrail ?? null;
  const activeTrail = loadedTrail ?? visitor.trail;
  const hasMoreEvents = !loadedTrail && visitor.eventCount > visitor.trail.length;

  return (
    <article className={styles.visitorCard}>
      <div className={styles.visitorHeader}>
        <div className={styles.visitorIdentity}>
          <strong>{location}</strong>
          {visitor.asnOrg ? (
            <span className={styles.visitorOrg}>
              {visitor.asnOrg}
              {visitor.asn ? ` (AS${visitor.asn})` : ''}
            </span>
          ) : null}
          {visitor.isBot ? <span className={styles.botBadge}>Bot</span> : null}
          {visitor.hasClientEvents === true ? (
            <span className={styles.jsBadge}>JS-Verified</span>
          ) : visitor.hasClientEvents === false ? (
            <span className={styles.ssrBadge}>SSR-Only</span>
          ) : null}
          {visitor.contactId && visitor.contactName ? (
            <Link
              to={`${href('/inbox')}?selected=${encodeURIComponent(visitor.contactId)}`}
              prefetch='intent'
              className={styles.contactBadge}
              data-testid={`visitor-contact-link-${visitor.contactId}`}
            >
              Contact: {visitor.contactName}
            </Link>
          ) : null}
        </div>
        <time className={styles.metricLabel} dateTime={visitor.startedAt}>
          {formatShortTimestamp(visitor.startedAt)}
        </time>
      </div>

      <div className={styles.visitorMetaRow}>
        <span>Source: {attribution}</span>
        <span>Landing: {visitor.landingPath ?? '/'}</span>
        <span>Client: {device}</span>
        <span>
          {visitor.pageViewCount} views · {visitor.eventCount} events
          {visitor.durationSeconds !== undefined
            ? ` · ${formatSessionDuration(visitor.durationSeconds)}`
            : ''}
          {visitor.askTurnCount > 0 ? ` · ${visitor.askTurnCount} AI turns` : ''}
        </span>
        {visitor.ipHashPrefix ? (
          <span className={styles.monoCell}>ip#{visitor.ipHashPrefix}</span>
        ) : null}
      </div>

      <div className={styles.visitorActionRow}>
        <modFetcher.Form method='post' action={href('/analytics')}>
          <input type='hidden' name='intent' value='set_bot_flag' />
          <input type='hidden' name='sessionId' value={visitor.sessionId} />
          <input type='hidden' name='isBot' value={visitor.isBot ? 'false' : 'true'} />
          <button
            type='submit'
            className={styles.inlineActionButton}
            disabled={modFetcher.state !== 'idle'}
          >
            {visitor.isBot ? 'Mark Human' : 'Mark Bot'}
          </button>
        </modFetcher.Form>

        {visitor.asnOrg && !visitor.isBot ? (
          <modFetcher.Form method='post' action={href('/analytics')}>
            <input type='hidden' name='intent' value='set_bot_flag' />
            <input type='hidden' name='sessionId' value={visitor.sessionId} />
            <input type='hidden' name='isBot' value='true' />
            <input type='hidden' name='applyToAsnOrg' value='true' />
            <button
              type='submit'
              className={styles.inlineDangerButton}
              disabled={modFetcher.state !== 'idle'}
            >
              Flag Org as Bot
            </button>
          </modFetcher.Form>
        ) : null}

        {hasMoreEvents ? (
          <detailFetcher.Form method='post' action={href('/analytics')}>
            <input type='hidden' name='intent' value='session_detail' />
            <input type='hidden' name='sessionId' value={visitor.sessionId} />
            <button
              type='submit'
              className={styles.inlineActionButton}
              disabled={detailFetcher.state !== 'idle'}
            >
              {detailFetcher.state !== 'idle'
                ? 'Loading full trail...'
                : `Load full trail (${visitor.eventCount})`}
            </button>
          </detailFetcher.Form>
        ) : null}
      </div>

      <details className={styles.trailDetails} open={loadedTrail !== null}>
        <summary className={styles.trailSummary}>
          Event trail ({activeTrail.length} event
          {activeTrail.length === 1 ? '' : 's'}
          {loadedTrail ? ' — full chronological' : ''})
        </summary>
        {activeTrail.length === 0 ? (
          <p className={styles.emptyNote}>No events recorded for this session.</p>
        ) : (
          <ol className={styles.trailList}>
            {activeTrail.map((event, idx) => (
              <li
                key={`${visitor.sessionId}:${event.createdAt}:${idx}`}
                className={styles.trailItem}
              >
                <span className={styles.trailTime}>{event.createdAt.slice(11, 19)} UTC</span>
                <span className={styles.trailName}>{event.name}</span>
                <span className={styles.trailPath}>{event.path}</span>
                {event.detail ? <span className={styles.trailDetail}>{event.detail}</span> : null}
              </li>
            ))}
          </ol>
        )}
      </details>
    </article>
  );
}

export function AdminAnalyticsRecentVisitors({
  visitors,
  totalCount,
  page = 1,
  pageSize = 25,
  filter,
}: AdminAnalyticsRecentVisitorsProps) {
  const activeFilter = filter ?? DEFAULT_ADMIN_ANALYTICS_FILTER;
  const effectiveTotal = totalCount ?? visitors.length;
  const totalPages = Math.max(1, Math.ceil(effectiveTotal / pageSize));
  const startIdx = effectiveTotal === 0 ? 0 : (page - 1) * pageSize + 1;
  const endIdx = Math.min(effectiveTotal, (page - 1) * pageSize + visitors.length);

  return (
    <section className={styles.tableCard} data-testid='analytics-recent-visitors'>
      <div className={styles.headerRow}>
        <h2 className={styles.sectionTitle}>Recent Visitors</h2>
        <span className={styles.metricLabel}>
          {effectiveTotal > 0
            ? `Showing ${startIdx}–${endIdx} of ${effectiveTotal} sessions`
            : '0 sessions'}
        </span>
      </div>

      {visitors.length === 0 ? (
        <p className={styles.emptyNote}>
          No visitor sessions match the active filters in this window.
        </p>
      ) : (
        <>
          <div className={styles.visitorList}>
            {visitors.map(visitor => (
              <VisitorSessionCard key={visitor.sessionId} visitor={visitor} />
            ))}
          </div>

          {totalPages > 1 ? (
            <nav className={styles.paginationBar} aria-label='Recent visitors pagination'>
              {page > 1 ? (
                <Link
                  to={buildAdminAnalyticsHref(activeFilter, { page: page - 1 })}
                  prefetch='intent'
                  className={styles.windowLink}
                >
                  ← Previous
                </Link>
              ) : (
                <span className={styles.metricLabel}>← Previous</span>
              )}
              <span className={styles.metricLabel}>
                Page {page} of {totalPages}
              </span>
              {page < totalPages ? (
                <Link
                  to={buildAdminAnalyticsHref(activeFilter, { page: page + 1 })}
                  prefetch='intent'
                  className={styles.windowLink}
                >
                  Next →
                </Link>
              ) : (
                <span className={styles.metricLabel}>Next →</span>
              )}
            </nav>
          ) : null}
        </>
      )}
    </section>
  );
}
