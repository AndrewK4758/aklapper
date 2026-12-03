import type { AdminAnalyticsFilter, AdminAnalyticsWindow } from '@aklapper/core';
import { href } from 'react-router';

export const DEFAULT_ADMIN_ANALYTICS_FILTER: AdminAnalyticsFilter = {
  window: '7d',
  bots: 'exclude',
  identified: 'all',
  jsVerified: 'all',
  page: 1,
  pageSize: 25,
  breakdownLimit: 10,
};

export function resolveActiveAnalyticsFilter(
  window: AdminAnalyticsWindow,
  filters?: AdminAnalyticsFilter,
): AdminAnalyticsFilter {
  if (filters) {
    return filters;
  }
  return {
    ...DEFAULT_ADMIN_ANALYTICS_FILTER,
    window,
  };
}

export function buildAdminAnalyticsHref(
  current: AdminAnalyticsFilter,
  patch: Partial<Record<keyof AdminAnalyticsFilter, string | number | undefined>>,
): string {
  const isPageOnlyChange =
    Object.keys(patch).length === 1 && Object.prototype.hasOwnProperty.call(patch, 'page');
  const next: AdminAnalyticsFilter = {
    ...current,
    ...(patch as Partial<AdminAnalyticsFilter>),
    page: isPageOnlyChange ? Number(patch.page ?? current.page ?? 1) : Number(patch.page ?? 1),
  };

  const params = new URLSearchParams();
  params.set('window', next.window);
  if (next.bots !== 'exclude') params.set('bots', next.bots);
  if (next.identified !== 'all') params.set('identified', next.identified);
  if (next.jsVerified && next.jsVerified !== 'all') params.set('jsVerified', next.jsVerified);
  if (next.source) params.set('source', next.source);
  if (next.country) params.set('country', next.country);
  if (next.path) params.set('path', next.path);
  if (next.campaign) params.set('campaign', next.campaign);
  if (next.org) params.set('org', next.org);
  if (next.excludeOrg) params.set('excludeOrg', next.excludeOrg);
  if (next.device) params.set('device', next.device);
  if (next.os) params.set('os', next.os);
  if (next.browser) params.set('browser', next.browser);
  if (next.query) params.set('query', next.query);
  if (next.page && next.page > 1) params.set('page', String(next.page));
  if (next.pageSize && next.pageSize !== 25) params.set('pageSize', String(next.pageSize));
  if (next.breakdownLimit && next.breakdownLimit !== 10) {
    params.set('breakdownLimit', String(next.breakdownLimit));
  }

  return `${href('/analytics')}?${params.toString()}`;
}

export function parseExcludedOrgs(excludeOrg: string | undefined): readonly string[] {
  if (!excludeOrg) return [];
  return excludeOrg
    .split(',')
    .map(part => part.trim())
    .filter(Boolean);
}

export function appendExcludedOrg(
  currentExcludeOrg: string | undefined,
  orgToExclude: string,
): string {
  const existing = parseExcludedOrgs(currentExcludeOrg);
  const lower = orgToExclude.trim().toLowerCase();
  if (existing.some(item => item.toLowerCase() === lower)) {
    return existing.join(',');
  }
  return [...existing, orgToExclude.trim()].join(',');
}

export function removeExcludedOrg(
  currentExcludeOrg: string | undefined,
  orgToRemove: string,
): string | undefined {
  const lower = orgToRemove.trim().toLowerCase();
  const remaining = parseExcludedOrgs(currentExcludeOrg).filter(
    item => item.toLowerCase() !== lower,
  );
  return remaining.length > 0 ? remaining.join(',') : undefined;
}

export function hasActiveDrilldownFilters(filter: AdminAnalyticsFilter): boolean {
  return (
    filter.bots !== 'exclude' ||
    filter.identified !== 'all' ||
    (filter.jsVerified !== undefined && filter.jsVerified !== 'all') ||
    Boolean(filter.source) ||
    Boolean(filter.country) ||
    Boolean(filter.path) ||
    Boolean(filter.campaign) ||
    Boolean(filter.org) ||
    Boolean(filter.excludeOrg) ||
    Boolean(filter.device) ||
    Boolean(filter.os) ||
    Boolean(filter.browser) ||
    Boolean(filter.query)
  );
}

export function formatAnalyticsLocation(
  city: string | null | undefined,
  region: string | null | undefined,
  country: string | null | undefined,
): string {
  const parts = [city, region, country]
    .map(part => part?.trim())
    .filter((part): part is string => Boolean(part));
  return parts.length > 0 ? parts.join(', ') : 'Unknown location';
}

export function formatDeviceLabel(
  deviceType: string | null | undefined,
  osName: string | null | undefined,
  browserName: string | null | undefined,
): string {
  const normalizedDevice = deviceType
    ? `${deviceType.slice(0, 1).toUpperCase()}${deviceType.slice(1)}`
    : null;
  const parts = [normalizedDevice, osName, browserName]
    .map(part => part?.trim())
    .filter((part): part is string => Boolean(part));
  return parts.length > 0 ? parts.join(' / ') : 'Unknown client';
}

export function formatSessionDuration(seconds: number | undefined): string {
  if (!seconds || seconds <= 0) return '<1s';
  if (seconds < 60) return `${seconds}s`;
  const mins = Math.floor(seconds / 60);
  const rem = seconds % 60;
  if (mins < 60) return rem > 0 ? `${mins}m ${rem}s` : `${mins}m`;
  const hours = Math.floor(mins / 60);
  const remMins = mins % 60;
  return remMins > 0 ? `${hours}h ${remMins}m` : `${hours}h`;
}
