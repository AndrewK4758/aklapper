import { createHmac, randomBytes, timingSafeEqual } from 'node:crypto';

import { isProductionEnv } from './http-hygiene.ts';
import { DEV_FALLBACK_INTERNAL_AUTH_SECRET } from './http.ts';
import type { SsrStructuredLogger } from './request-context.ts';

/** Innocuous visually-hidden honeypot input name rendered on every contact form. */
export const CONTACT_HONEYPOT_FIELD_NAME = 'companyUrl';
/** Hidden form field carrying the server-issued signed contact form token. */
export const CONTACT_FORM_TOKEN_FIELD_NAME = 'formToken';
export const CONTACT_FORM_TOKEN_VERSION = 'v1';
/** Domain-separation label so the derived key never validates internal-auth tokens. */
export const CONTACT_FORM_TOKEN_KEY_LABEL = 'aklapper:contact-form-token:v1';
export const DEFAULT_CONTACT_FORM_TOKEN_TTL_MS = 1_800_000;
export const DEFAULT_CONTACT_MIN_DWELL_MS = 2_500;
export const CONTACT_FORM_TOKEN_MAX_FUTURE_SKEW_MS = 5_000;

const NONCE_BYTES = 16;
const NONCE_HEX_PATTERN = /^[0-9a-f]{32}$/;
const PAYLOAD_PATTERN = /^(\d{1,16})\.([0-9a-f]{32})$/;
const BASE64URL_PATTERN = /^[A-Za-z0-9_-]+$/;

type EnvRecord = Readonly<Record<string, string | undefined>>;

export type ContactFormTokenRejectionReason =
  | 'missing_token'
  | 'malformed_token'
  | 'invalid_signature'
  | 'expired_token'
  | 'dwell_too_short';

export type ContactFormTokenVerifyResult =
  | { readonly ok: true; readonly issuedAtMs: number; readonly nonceHex: string }
  | { readonly ok: false; readonly reason: ContactFormTokenRejectionReason };

export interface MintContactFormTokenOptions {
  readonly secret: string;
  readonly nowMs?: number;
  /** Deterministic nonce for cross-language test vectors; omitted in production. */
  readonly nonceHex?: string;
}

export interface VerifyContactFormTokenOptions {
  readonly secret: string;
  readonly nowMs: number;
  readonly ttlMs: number;
  readonly minDwellMs: number;
}

export class ContactFormTokenSecretMissingError extends Error {
  constructor() {
    super('Contact form token signing secret is required in production');
    this.name = 'ContactFormTokenSecretMissingError';
  }
}

/**
 * Resolves the root signing secret: CONTACT_FORM_TOKEN_SECRET, then INTERNAL_AUTH_SECRET, then the
 * development fallback outside production. Production fails closed with a critical seam log.
 */
export function resolveContactFormTokenSecret(
  env: EnvRecord = process.env,
  logger?: SsrStructuredLogger,
): string {
  const dedicated = env['CONTACT_FORM_TOKEN_SECRET']?.trim();
  if (dedicated) return dedicated;
  const internal = env['INTERNAL_AUTH_SECRET']?.trim();
  if (internal) return internal;
  if (!isProductionEnv(env)) return DEV_FALLBACK_INTERNAL_AUTH_SECRET;
  logger?.error(
    { event: 'portal.contact.token_secret_missing', seam_type: 'UNSOUND_CONDITION' },
    'Contact form token signing secret is unset in production',
  );
  throw new ContactFormTokenSecretMissingError();
}

function parseNonNegativeInt(raw: string | undefined): number | null {
  const trimmed = raw?.trim();
  if (!trimmed || !/^\d+$/.test(trimmed)) return null;
  const parsed = Number.parseInt(trimmed, 10);
  return Number.isSafeInteger(parsed) ? parsed : null;
}

export function resolveContactMinDwellMs(env: EnvRecord = process.env): number {
  return parseNonNegativeInt(env['CONTACT_MIN_DWELL_MS']) ?? DEFAULT_CONTACT_MIN_DWELL_MS;
}

export function resolveContactFormTokenTtlMs(env: EnvRecord = process.env): number {
  const seconds = parseNonNegativeInt(env['CONTACT_FORM_TOKEN_TTL_SECONDS']);
  return seconds && seconds > 0 ? seconds * 1_000 : DEFAULT_CONTACT_FORM_TOKEN_TTL_MS;
}

function deriveKey(rootSecret: string): Buffer {
  return createHmac('sha256', rootSecret).update(CONTACT_FORM_TOKEN_KEY_LABEL, 'utf8').digest();
}

function sign(rootSecret: string, payloadB64: string): Buffer {
  return createHmac('sha256', deriveKey(rootSecret))
    .update(`${CONTACT_FORM_TOKEN_VERSION}.${payloadB64}`, 'utf8')
    .digest();
}

export function mintContactFormToken(options: MintContactFormTokenOptions): string {
  const nowMs = Math.trunc(options.nowMs ?? Date.now());
  const nonceHex = options.nonceHex ?? randomBytes(NONCE_BYTES).toString('hex');
  if (!NONCE_HEX_PATTERN.test(nonceHex)) {
    throw new Error('Contact form token nonce must be 32 lowercase hex characters');
  }
  const payloadB64 = Buffer.from(`${nowMs}.${nonceHex}`, 'utf8').toString('base64url');
  const macB64 = sign(options.secret, payloadB64).toString('base64url');
  return `${CONTACT_FORM_TOKEN_VERSION}.${payloadB64}.${macB64}`;
}

function decodeCanonicalBase64Url(segment: string): Buffer | null {
  if (!BASE64URL_PATTERN.test(segment)) return null;
  const decoded = Buffer.from(segment, 'base64url');
  return decoded.toString('base64url') === segment ? decoded : null;
}

export function verifyContactFormToken(
  token: string | null | undefined,
  options: VerifyContactFormTokenOptions,
): ContactFormTokenVerifyResult {
  const trimmed = token?.trim() ?? '';
  if (!trimmed) return { ok: false, reason: 'missing_token' };

  const segments = trimmed.split('.');
  if (segments.length !== 3 || segments[0] !== CONTACT_FORM_TOKEN_VERSION) {
    return { ok: false, reason: 'malformed_token' };
  }
  const payloadB64 = segments[1] ?? '';
  const providedMac = decodeCanonicalBase64Url(segments[2] ?? '');
  if (!payloadB64 || !providedMac) return { ok: false, reason: 'malformed_token' };

  const expectedMac = sign(options.secret, payloadB64);
  if (providedMac.length !== expectedMac.length || !timingSafeEqual(providedMac, expectedMac)) {
    return { ok: false, reason: 'invalid_signature' };
  }

  const payload = decodeCanonicalBase64Url(payloadB64)?.toString('utf8') ?? '';
  const match = PAYLOAD_PATTERN.exec(payload);
  if (!match) return { ok: false, reason: 'malformed_token' };
  const issuedAtMs = Number.parseInt(match[1] ?? '', 10);
  const nonceHex = match[2] ?? '';

  const elapsedMs = options.nowMs - issuedAtMs;
  if (elapsedMs < -CONTACT_FORM_TOKEN_MAX_FUTURE_SKEW_MS || elapsedMs > options.ttlMs) {
    return { ok: false, reason: 'expired_token' };
  }
  if (elapsedMs < options.minDwellMs) {
    return { ok: false, reason: 'dwell_too_short' };
  }
  return { ok: true, issuedAtMs, nonceHex };
}
