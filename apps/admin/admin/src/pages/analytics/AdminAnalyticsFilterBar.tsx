import type {
  AdminAnalyticsBotsMode,
  AdminAnalyticsBreakdownLimit,
  AdminAnalyticsFilter,
  AdminAnalyticsIdentifiedFilter,
  AdminAnalyticsJsVerifiedFilter,
  AdminAnalyticsPageSize,
  AdminAnalyticsWindow,
} from '@aklapper/core';
import { Form, href, Link } from 'react-router';

import {
  buildAdminAnalyticsHref,
  hasActiveDrilldownFilters,
  parseExcludedOrgs,
  removeExcludedOrg,
} from './analytics-filter-url';

import styles from './AdminAnalyticsPage.module.css';

export interface AdminAnalyticsFilterBarProps {
  readonly filter: AdminAnalyticsFilter;
}

const WINDOWS: readonly { readonly id: AdminAnalyticsWindow; readonly label: string }[] = [
  { id: '24h', label: '24h' },
  { id: '7d', label: '7d' },
  { id: '30d', label: '30d' },
  { id: 'all', label: 'All' },
];

const BOT_MODES: readonly { readonly id: AdminAnalyticsBotsMode; readonly label: string }[] = [
  { id: 'exclude', label: 'Humans Only' },
  { id: 'include', label: 'Include Bots' },
  { id: 'only', label: 'Bots Only' },
];

const IDENTIFIED_MODES: readonly {
  readonly id: AdminAnalyticsIdentifiedFilter;
  readonly label: string;
}[] = [
  { id: 'all', label: 'All Visitors' },
  { id: 'true', label: 'Identified Leads' },
];

const JS_VERIFIED_MODES: readonly {
  readonly id: AdminAnalyticsJsVerifiedFilter;
  readonly label: string;
}[] = [
  { id: 'all', label: 'All Traffic' },
  { id: 'true', label: 'JS-Verified' },
  { id: 'false', label: 'SSR-Only' },
];

const PAGE_SIZES: readonly AdminAnalyticsPageSize[] = [25, 50, 100];
const BREAKDOWN_LIMITS: readonly AdminAnalyticsBreakdownLimit[] = [10, 25, 100];

interface ActiveChip {
  readonly key:
    | 'source'
    | 'country'
    | 'path'
    | 'campaign'
    | 'org'
    | 'device'
    | 'os'
    | 'browser'
    | 'query';
  readonly label: string;
  readonly value: string;
}

export function AdminAnalyticsFilterBar({ filter }: AdminAnalyticsFilterBarProps) {
  const chips: ActiveChip[] = [];
  if (filter.source) chips.push({ key: 'source', label: 'Source', value: filter.source });
  if (filter.country) chips.push({ key: 'country', label: 'Country', value: filter.country });
  if (filter.path) chips.push({ key: 'path', label: 'Path', value: filter.path });
  if (filter.campaign) chips.push({ key: 'campaign', label: 'Campaign', value: filter.campaign });
  if (filter.org) chips.push({ key: 'org', label: 'Org', value: filter.org });
  if (filter.device) chips.push({ key: 'device', label: 'Device', value: filter.device });
  if (filter.os) chips.push({ key: 'os', label: 'OS', value: filter.os });
  if (filter.browser) chips.push({ key: 'browser', label: 'Browser', value: filter.browser });
  if (filter.query) chips.push({ key: 'query', label: 'Search', value: filter.query });

  const excludedOrgs = parseExcludedOrgs(filter.excludeOrg);
  const showClear = hasActiveDrilldownFilters(filter);
  const activeJsMode = filter.jsVerified ?? 'all';
  const activePageSize = filter.pageSize ?? 25;
  const activeBreakdownLimit = filter.breakdownLimit ?? 10;

  return (
    <div className={styles.filterSection} data-testid='analytics-filter-bar'>
      <div className={styles.filterControlsRow}>
        <nav className={styles.windowBar} aria-label='Analytics time window'>
          {WINDOWS.map(win => (
            <Link
              key={win.id}
              to={buildAdminAnalyticsHref(filter, { window: win.id })}
              prefetch='intent'
              className={styles.windowLink}
              data-active={filter.window === win.id ? 'true' : 'false'}
              aria-current={filter.window === win.id ? 'true' : undefined}
            >
              {win.label}
            </Link>
          ))}
        </nav>

        <nav className={styles.windowBar} aria-label='Analytics bot filter'>
          {BOT_MODES.map(mode => (
            <Link
              key={mode.id}
              to={buildAdminAnalyticsHref(filter, { bots: mode.id })}
              prefetch='intent'
              className={styles.windowLink}
              data-active={filter.bots === mode.id ? 'true' : 'false'}
              aria-current={filter.bots === mode.id ? 'true' : undefined}
            >
              {mode.label}
            </Link>
          ))}
        </nav>

        <nav className={styles.windowBar} aria-label='Analytics client hydration filter'>
          {JS_VERIFIED_MODES.map(mode => (
            <Link
              key={mode.id}
              to={buildAdminAnalyticsHref(filter, { jsVerified: mode.id })}
              prefetch='intent'
              className={styles.windowLink}
              data-active={activeJsMode === mode.id ? 'true' : 'false'}
              aria-current={activeJsMode === mode.id ? 'true' : undefined}
            >
              {mode.label}
            </Link>
          ))}
        </nav>

        <nav className={styles.windowBar} aria-label='Analytics identity filter'>
          {IDENTIFIED_MODES.map(mode => (
            <Link
              key={mode.id}
              to={buildAdminAnalyticsHref(filter, { identified: mode.id })}
              prefetch='intent'
              className={styles.windowLink}
              data-active={filter.identified === mode.id ? 'true' : 'false'}
              aria-current={filter.identified === mode.id ? 'true' : undefined}
            >
              {mode.label}
            </Link>
          ))}
        </nav>
      </div>

      <div className={styles.filterControlsRow}>
        <Form method='get' action={href('/analytics')} className={styles.searchForm}>
          <input type='hidden' name='window' value={filter.window} />
          {filter.bots !== 'exclude' ? (
            <input type='hidden' name='bots' value={filter.bots} />
          ) : null}
          {filter.identified !== 'all' ? (
            <input type='hidden' name='identified' value={filter.identified} />
          ) : null}
          {activeJsMode !== 'all' ? (
            <input type='hidden' name='jsVerified' value={activeJsMode} />
          ) : null}
          {filter.source ? <input type='hidden' name='source' value={filter.source} /> : null}
          {filter.country ? <input type='hidden' name='country' value={filter.country} /> : null}
          {filter.path ? <input type='hidden' name='path' value={filter.path} /> : null}
          {filter.campaign ? <input type='hidden' name='campaign' value={filter.campaign} /> : null}
          {filter.org ? <input type='hidden' name='org' value={filter.org} /> : null}
          {filter.excludeOrg ? (
            <input type='hidden' name='excludeOrg' value={filter.excludeOrg} />
          ) : null}
          {filter.device ? <input type='hidden' name='device' value={filter.device} /> : null}
          {filter.os ? <input type='hidden' name='os' value={filter.os} /> : null}
          {filter.browser ? <input type='hidden' name='browser' value={filter.browser} /> : null}
          {activePageSize !== 25 ? (
            <input type='hidden' name='pageSize' value={String(activePageSize)} />
          ) : null}
          {activeBreakdownLimit !== 10 ? (
            <input type='hidden' name='breakdownLimit' value={String(activeBreakdownLimit)} />
          ) : null}
          <input
            type='search'
            name='query'
            defaultValue={filter.query ?? ''}
            placeholder='Search session, org, path, city, referrer...'
            aria-label='Search analytics sessions'
            className={styles.searchInput}
          />
          <button type='submit' className={styles.inlineActionButton}>
            Search
          </button>
        </Form>

        <nav className={styles.windowBar} aria-label='Visitor page size'>
          <span className={styles.barLabel}>Rows:</span>
          {PAGE_SIZES.map(size => (
            <Link
              key={size}
              to={buildAdminAnalyticsHref(filter, { pageSize: size })}
              prefetch='intent'
              className={styles.windowLink}
              data-active={activePageSize === size ? 'true' : 'false'}
            >
              {size}
            </Link>
          ))}
        </nav>

        <nav className={styles.windowBar} aria-label='Breakdown row limit'>
          <span className={styles.barLabel}>Breakdowns:</span>
          {BREAKDOWN_LIMITS.map(limit => (
            <Link
              key={limit}
              to={buildAdminAnalyticsHref(filter, { breakdownLimit: limit })}
              prefetch='intent'
              className={styles.windowLink}
              data-active={activeBreakdownLimit === limit ? 'true' : 'false'}
            >
              Top {limit}
            </Link>
          ))}
        </nav>
      </div>

      {chips.length > 0 || excludedOrgs.length > 0 || showClear ? (
        <div className={styles.chipRow} aria-label='Active analytics filters'>
          {chips.map(chip => (
            <Link
              key={chip.key}
              to={buildAdminAnalyticsHref(filter, { [chip.key]: undefined })}
              prefetch='intent'
              className={styles.filterChip}
              title={`Clear ${chip.label} filter`}
            >
              <span>
                {chip.label}: <strong>{chip.value}</strong>
              </span>
              <span aria-hidden='true'>×</span>
            </Link>
          ))}
          {excludedOrgs.map(org => (
            <Link
              key={`exclude-org:${org}`}
              to={buildAdminAnalyticsHref(filter, {
                excludeOrg: removeExcludedOrg(filter.excludeOrg, org),
              })}
              prefetch='intent'
              className={styles.filterChip}
              title={`Stop hiding ${org}`}
            >
              <span>
                Hide Org: <strong>{org}</strong>
              </span>
              <span aria-hidden='true'>×</span>
            </Link>
          ))}
          {showClear ? (
            <Link
              to={`${href('/analytics')}?window=${filter.window}`}
              prefetch='intent'
              className={styles.clearFiltersLink}
            >
              Clear filters
            </Link>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
