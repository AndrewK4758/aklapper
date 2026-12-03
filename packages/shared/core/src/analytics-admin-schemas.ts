import { z } from 'zod';

export const AdminAnalyticsWindowSchema = z.enum(['24h', '7d', '30d', 'all']);
export type AdminAnalyticsWindow = z.infer<typeof AdminAnalyticsWindowSchema>;

export const AnalyticsAppSchema = z.enum(['portal', 'admin']);
export type AnalyticsApp = z.infer<typeof AnalyticsAppSchema>;

export const ReferrerCategorySchema = z.enum([
  'direct',
  'search',
  'social',
  'developer',
  'referral',
]);
export type ReferrerCategory = z.infer<typeof ReferrerCategorySchema>;

export const DeviceTypeSchema = z.enum(['desktop', 'mobile', 'tablet', 'bot', 'unknown']);
export type DeviceType = z.infer<typeof DeviceTypeSchema>;

export const AdminAnalyticsBotsModeSchema = z.enum(['exclude', 'include', 'only']);
export type AdminAnalyticsBotsMode = z.infer<typeof AdminAnalyticsBotsModeSchema>;

export const AdminAnalyticsIdentifiedFilterSchema = z.enum(['all', 'true']);
export type AdminAnalyticsIdentifiedFilter = z.infer<typeof AdminAnalyticsIdentifiedFilterSchema>;

export const AdminAnalyticsJsVerifiedFilterSchema = z.enum(['all', 'true', 'false']);
export type AdminAnalyticsJsVerifiedFilter = z.infer<typeof AdminAnalyticsJsVerifiedFilterSchema>;

export const AdminAnalyticsPageSizeSchema = z.union([z.literal(25), z.literal(50), z.literal(100)]);
export type AdminAnalyticsPageSize = z.infer<typeof AdminAnalyticsPageSizeSchema>;

export const AdminAnalyticsBreakdownLimitSchema = z.union([
  z.literal(10),
  z.literal(25),
  z.literal(100),
]);
export type AdminAnalyticsBreakdownLimit = z.infer<typeof AdminAnalyticsBreakdownLimitSchema>;

export const AdminAnalyticsFilterSchema = z.object({
  window: AdminAnalyticsWindowSchema.default('7d'),
  source: z.string().trim().min(1).max(160).optional(),
  country: z.string().trim().min(1).max(64).optional(),
  path: z.string().trim().min(1).max(256).optional(),
  campaign: z.string().trim().min(1).max(160).optional(),
  bots: AdminAnalyticsBotsModeSchema.default('exclude'),
  identified: AdminAnalyticsIdentifiedFilterSchema.default('all'),
  org: z.string().trim().min(1).max(160).optional(),
  excludeOrg: z.string().trim().min(1).max(512).optional(),
  device: z.string().trim().min(1).max(64).optional(),
  os: z.string().trim().min(1).max(64).optional(),
  browser: z.string().trim().min(1).max(64).optional(),
  jsVerified: AdminAnalyticsJsVerifiedFilterSchema.optional(),
  query: z.string().trim().min(1).max(160).optional(),
  page: z.number().int().min(1).max(1000).optional(),
  pageSize: AdminAnalyticsPageSizeSchema.optional(),
  breakdownLimit: AdminAnalyticsBreakdownLimitSchema.optional(),
});
export type AdminAnalyticsFilter = z.infer<typeof AdminAnalyticsFilterSchema>;

export interface ParsedAdminAnalyticsFilter {
  readonly filter: AdminAnalyticsFilter;
  readonly clampedFields: readonly string[];
}

function readRawParam(
  input: URLSearchParams | Record<string, string | null | undefined>,
  key: string,
): string | null {
  if (input instanceof URLSearchParams) {
    return input.get(key);
  }
  const value = input[key];
  return typeof value === 'string' ? value : null;
}

function clampOptionalString(
  raw: string | null,
  maxLength: number,
  fieldName: string,
  clampedFields: string[],
): string | undefined {
  if (raw === null) return undefined;
  const trimmed = raw.trim();
  if (!trimmed) return undefined;
  if (trimmed.length > maxLength) {
    clampedFields.push(fieldName);
    return trimmed.slice(0, maxLength);
  }
  return trimmed;
}

export function parseAdminAnalyticsFilter(
  input: URLSearchParams | Record<string, string | null | undefined>,
): ParsedAdminAnalyticsFilter {
  const clampedFields: string[] = [];

  const rawWindow = readRawParam(input, 'window');
  const parsedWindow = AdminAnalyticsWindowSchema.safeParse(rawWindow);
  if (rawWindow !== null && rawWindow.trim() !== '' && !parsedWindow.success) {
    clampedFields.push('window');
  }
  const windowValue: AdminAnalyticsWindow = parsedWindow.success ? parsedWindow.data : '7d';

  const rawBots = readRawParam(input, 'bots');
  const parsedBots = AdminAnalyticsBotsModeSchema.safeParse(rawBots);
  if (rawBots !== null && rawBots.trim() !== '' && !parsedBots.success) {
    clampedFields.push('bots');
  }
  const botsValue: AdminAnalyticsBotsMode = parsedBots.success ? parsedBots.data : 'exclude';

  const rawIdentified = readRawParam(input, 'identified');
  const parsedIdentified = AdminAnalyticsIdentifiedFilterSchema.safeParse(rawIdentified);
  if (rawIdentified !== null && rawIdentified.trim() !== '' && !parsedIdentified.success) {
    clampedFields.push('identified');
  }
  const identifiedValue: AdminAnalyticsIdentifiedFilter = parsedIdentified.success
    ? parsedIdentified.data
    : 'all';

  const rawJsVerified = readRawParam(input, 'jsVerified');
  const parsedJsVerified = AdminAnalyticsJsVerifiedFilterSchema.safeParse(rawJsVerified);
  if (rawJsVerified !== null && rawJsVerified.trim() !== '' && !parsedJsVerified.success) {
    clampedFields.push('jsVerified');
  }
  const jsVerifiedValue: AdminAnalyticsJsVerifiedFilter = parsedJsVerified.success
    ? parsedJsVerified.data
    : 'all';

  const rawPage = readRawParam(input, 'page');
  let pageValue = 1;
  if (rawPage !== null && rawPage.trim() !== '') {
    const parsedPage = Number.parseInt(rawPage, 10);
    if (Number.isInteger(parsedPage) && parsedPage >= 1 && parsedPage <= 1000) {
      pageValue = parsedPage;
    } else {
      clampedFields.push('page');
    }
  }

  const rawPageSize = readRawParam(input, 'pageSize');
  let pageSizeValue: AdminAnalyticsPageSize = 25;
  if (rawPageSize !== null && rawPageSize.trim() !== '') {
    const parsedSize = Number.parseInt(rawPageSize, 10);
    if (parsedSize === 25 || parsedSize === 50 || parsedSize === 100) {
      pageSizeValue = parsedSize;
    } else {
      clampedFields.push('pageSize');
    }
  }

  const rawBreakdownLimit = readRawParam(input, 'breakdownLimit');
  let breakdownLimitValue: AdminAnalyticsBreakdownLimit = 10;
  if (rawBreakdownLimit !== null && rawBreakdownLimit.trim() !== '') {
    const parsedLimit = Number.parseInt(rawBreakdownLimit, 10);
    if (parsedLimit === 10 || parsedLimit === 25 || parsedLimit === 100) {
      breakdownLimitValue = parsedLimit;
    } else {
      clampedFields.push('breakdownLimit');
    }
  }

  const source = clampOptionalString(readRawParam(input, 'source'), 160, 'source', clampedFields);
  const country = clampOptionalString(readRawParam(input, 'country'), 64, 'country', clampedFields);
  const path = clampOptionalString(readRawParam(input, 'path'), 256, 'path', clampedFields);
  const campaign = clampOptionalString(
    readRawParam(input, 'campaign'),
    160,
    'campaign',
    clampedFields,
  );
  const org = clampOptionalString(readRawParam(input, 'org'), 160, 'org', clampedFields);
  const excludeOrg = clampOptionalString(
    readRawParam(input, 'excludeOrg'),
    512,
    'excludeOrg',
    clampedFields,
  );
  const device = clampOptionalString(readRawParam(input, 'device'), 64, 'device', clampedFields);
  const os = clampOptionalString(readRawParam(input, 'os'), 64, 'os', clampedFields);
  const browser = clampOptionalString(readRawParam(input, 'browser'), 64, 'browser', clampedFields);
  const query = clampOptionalString(readRawParam(input, 'query'), 160, 'query', clampedFields);

  const filter: AdminAnalyticsFilter = {
    window: windowValue,
    bots: botsValue,
    identified: identifiedValue,
    ...(jsVerifiedValue !== 'all' ? { jsVerified: jsVerifiedValue } : {}),
    ...(pageValue !== 1 ? { page: pageValue } : {}),
    ...(pageSizeValue !== 25 ? { pageSize: pageSizeValue } : {}),
    ...(breakdownLimitValue !== 10 ? { breakdownLimit: breakdownLimitValue } : {}),
    ...(source !== undefined ? { source } : {}),
    ...(country !== undefined ? { country } : {}),
    ...(path !== undefined ? { path } : {}),
    ...(campaign !== undefined ? { campaign } : {}),
    ...(org !== undefined ? { org } : {}),
    ...(excludeOrg !== undefined ? { excludeOrg } : {}),
    ...(device !== undefined ? { device } : {}),
    ...(os !== undefined ? { os } : {}),
    ...(browser !== undefined ? { browser } : {}),
    ...(query !== undefined ? { query } : {}),
  };

  return { filter, clampedFields };
}

export const AnalyticsDailyTrendPointSchema = z.object({
  date: z.string().regex(/^\d{4}-\d{2}-\d{2}$/),
  uniqueVisitors: z.number().int().nonnegative(),
  sessions: z.number().int().nonnegative(),
  pageViews: z.number().int().nonnegative(),
});
export type AnalyticsDailyTrendPoint = z.infer<typeof AnalyticsDailyTrendPointSchema>;

export const AnalyticsFunnelStepSchema = z.object({
  step: z.string().min(1),
  label: z.string().min(1),
  sessions: z.number().int().nonnegative(),
  conversionRate: z.number().min(0).max(1),
});
export type AnalyticsFunnelStep = z.infer<typeof AnalyticsFunnelStepSchema>;

export const AnalyticsTrailEventSchema = z.object({
  type: z.enum(['page_view', 'interaction', 'web_vital', 'error']),
  name: z.string().min(1),
  path: z.string().min(1),
  detail: z.string().nullable().optional(),
  createdAt: z.iso.datetime(),
});
export type AnalyticsTrailEvent = z.infer<typeof AnalyticsTrailEventSchema>;

export const AnalyticsRecentVisitorSchema = z.object({
  sessionId: z.string().min(1),
  startedAt: z.iso.datetime(),
  lastSeenAt: z.iso.datetime(),
  isBot: z.boolean(),
  hasClientEvents: z.boolean().optional(),
  asn: z.number().int().nullable().optional(),
  ipHashPrefix: z.string().optional(),
  durationSeconds: z.number().int().nonnegative().optional(),
  country: z.string().nullable(),
  region: z.string().nullable(),
  city: z.string().nullable(),
  asnOrg: z.string().nullable(),
  referrerHost: z.string().nullable(),
  referrerCategory: ReferrerCategorySchema.nullable(),
  landingPath: z.string().nullable(),
  refParam: z.string().nullable(),
  utmSource: z.string().nullable(),
  utmMedium: z.string().nullable(),
  utmCampaign: z.string().nullable(),
  deviceType: DeviceTypeSchema.nullable(),
  osName: z.string().nullable(),
  browserName: z.string().nullable(),
  pageViewCount: z.number().int().nonnegative(),
  eventCount: z.number().int().nonnegative(),
  askTurnCount: z.number().int().nonnegative(),
  contactId: z.string().nullable(),
  contactName: z.string().nullable(),
  contactEmail: z.string().nullable(),
  trail: z.array(AnalyticsTrailEventSchema).max(15),
});
export type AnalyticsRecentVisitor = z.infer<typeof AnalyticsRecentVisitorSchema>;

export const IpBlockRuleSchema = z.object({
  id: z.number().int().nonnegative(),
  cidr: z.string().min(1),
  reason: z.string(),
  source: z.string(),
  createdBy: z.string().nullable(),
  expiresAt: z.iso.datetime().nullable(),
  hitCount: z.number().int().nonnegative(),
  lastHitAt: z.iso.datetime().nullable(),
  createdAt: z.iso.datetime(),
});
export type IpBlockRule = z.infer<typeof IpBlockRuleSchema>;

export const AnalyticsSessionDetailSchema = z.object({
  visitor: AnalyticsRecentVisitorSchema,
  fullTrail: z.array(AnalyticsTrailEventSchema).max(200),
});
export type AnalyticsSessionDetail = z.infer<typeof AnalyticsSessionDetailSchema>;

export const AnalyticsAskTurnItemSchema = z.object({
  attemptId: z.string().min(1),
  guestSessionId: z.string().min(1),
  analyticsSessionId: z.string().nullable(),
  mode: z.enum(['qa', 'jd_match']),
  status: z.enum(['pending', 'running', 'completed', 'abstained', 'failed', 'expired']),
  promptExcerpt: z.string().nullable(),
  tokensUsed: z.number().int().nonnegative(),
  country: z.string().nullable(),
  region: z.string().nullable(),
  city: z.string().nullable(),
  asnOrg: z.string().nullable(),
  contactId: z.string().nullable(),
  contactName: z.string().nullable(),
  createdAt: z.iso.datetime(),
});
export type AnalyticsAskTurnItem = z.infer<typeof AnalyticsAskTurnItemSchema>;

export const InboxVisitorContextSchema = z.object({
  analyticsSessionId: z.string().nullable(),
  guestSessionId: z.string().nullable(),
  country: z.string().nullable(),
  region: z.string().nullable(),
  city: z.string().nullable(),
  asnOrg: z.string().nullable(),
  referrerHost: z.string().nullable(),
  referrerCategory: ReferrerCategorySchema.nullable(),
  landingPath: z.string().nullable(),
  refParam: z.string().nullable(),
  utmSource: z.string().nullable(),
  utmCampaign: z.string().nullable(),
  deviceType: DeviceTypeSchema.nullable(),
  osName: z.string().nullable(),
  browserName: z.string().nullable(),
  viewedPaths: z.array(z.string()).max(6),
  paneOpenCount: z.number().int().nonnegative(),
  askTurnCount: z.number().int().nonnegative(),
  latestAskPromptExcerpt: z.string().nullable(),
  startedAt: z.iso.datetime().nullable(),
  lastSeenAt: z.iso.datetime().nullable(),
});
export const AdminInboxVisitorContextSchema = InboxVisitorContextSchema;
export type InboxVisitorContext = z.infer<typeof InboxVisitorContextSchema>;
export type AdminInboxVisitorContext = InboxVisitorContext;

export const AnalyticsIngestResponseSchema = z.object({
  accepted: z.number().int().nonnegative(),
  sessionId: z.string().min(1),
  ipHash: z.string().min(1),
});
export type AnalyticsIngestResponse = z.infer<typeof AnalyticsIngestResponseSchema>;
