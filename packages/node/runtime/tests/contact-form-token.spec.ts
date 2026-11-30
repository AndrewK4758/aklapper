import { describe, expect, it, vi } from 'vitest';

import {
  CONTACT_HONEYPOT_FIELD_NAME,
  ContactFormTokenSecretMissingError,
  DEFAULT_CONTACT_FORM_TOKEN_TTL_MS,
  DEFAULT_CONTACT_MIN_DWELL_MS,
  mintContactFormToken,
  resolveContactFormTokenSecret,
  resolveContactFormTokenTtlMs,
  resolveContactMinDwellMs,
  verifyContactFormToken,
} from '../src/contact-form-token.ts';
import { DEV_FALLBACK_INTERNAL_AUTH_SECRET } from '../src/http.ts';

// Shared cross-language vector (mirrored in apis/go/portal-api/portal-api/contact_token_test.go).
const VECTOR_SECRET = 'contact-token-vector-secret';
const VECTOR_ISSUED_AT_MS = 1_795_000_000_000;
const VECTOR_NONCE_HEX = '00112233445566778899aabbccddeeff';
const VECTOR_TOKEN =
  'v1.MTc5NTAwMDAwMDAwMC4wMDExMjIzMzQ0NTU2Njc3ODg5OWFhYmJjY2RkZWVmZg.I2ei0hzp7Dc5SRceFhYWEXHU4NLDHO46vwK_7Knnkzg';

const verifyOpts = (
  nowMs: number,
  overrides: Partial<{ minDwellMs: number; ttlMs: number }> = {},
) => ({
  secret: VECTOR_SECRET,
  nowMs,
  ttlMs: overrides.ttlMs ?? DEFAULT_CONTACT_FORM_TOKEN_TTL_MS,
  minDwellMs: overrides.minDwellMs ?? DEFAULT_CONTACT_MIN_DWELL_MS,
});

describe('contact form token', () => {
  it('mints the shared cross-language vector bit-for-bit and verifies it', () => {
    const token = mintContactFormToken({
      secret: VECTOR_SECRET,
      nowMs: VECTOR_ISSUED_AT_MS,
      nonceHex: VECTOR_NONCE_HEX,
    });
    expect(token).toBe(VECTOR_TOKEN);
    expect(verifyContactFormToken(token, verifyOpts(VECTOR_ISSUED_AT_MS + 3_000))).toEqual({
      ok: true,
      issuedAtMs: VECTOR_ISSUED_AT_MS,
      nonceHex: VECTOR_NONCE_HEX,
    });
  });

  it('mints fresh 128-bit nonces in the v1 three-segment format', () => {
    const a = mintContactFormToken({ secret: VECTOR_SECRET, nowMs: VECTOR_ISSUED_AT_MS });
    const b = mintContactFormToken({ secret: VECTOR_SECRET, nowMs: VECTOR_ISSUED_AT_MS });
    expect(a).not.toBe(b);
    expect(a.split('.')).toHaveLength(3);
    const result = verifyContactFormToken(a, verifyOpts(VECTOR_ISSUED_AT_MS + 3_000));
    expect(result.ok && /^[0-9a-f]{32}$/.test(result.nonceHex)).toBe(true);
  });

  it('rejects missing, malformed, unknown-version, and tampered tokens', () => {
    const now = VECTOR_ISSUED_AT_MS + 3_000;
    const [, payload, mac] = VECTOR_TOKEN.split('.');
    const flipped = `${mac!.slice(0, -1)}${mac!.endsWith('A') ? 'B' : 'A'}`;
    const cases: Array<[string | null | undefined, string]> = [
      [undefined, 'missing_token'],
      [null, 'missing_token'],
      ['   ', 'missing_token'],
      ['v1.only-two', 'malformed_token'],
      [`v2.${payload}.${mac}`, 'malformed_token'],
      [`v1.${payload}.${mac}.extra`, 'malformed_token'],
      [`v1.${payload}.${flipped}`, 'invalid_signature'],
      [`v1.${payload}x.${mac}`, 'invalid_signature'],
    ];
    for (const [token, reason] of cases) {
      expect(verifyContactFormToken(token, verifyOpts(now))).toEqual({ ok: false, reason });
    }
    expect(
      verifyContactFormToken(VECTOR_TOKEN, { ...verifyOpts(now), secret: 'other-secret' }),
    ).toEqual({ ok: false, reason: 'invalid_signature' });
  });

  it('enforces dwell floor, TTL expiry, and future clock skew', () => {
    expect(verifyContactFormToken(VECTOR_TOKEN, verifyOpts(VECTOR_ISSUED_AT_MS + 900))).toEqual({
      ok: false,
      reason: 'dwell_too_short',
    });
    expect(
      verifyContactFormToken(VECTOR_TOKEN, verifyOpts(VECTOR_ISSUED_AT_MS + 31 * 60_000)),
    ).toEqual({ ok: false, reason: 'expired_token' });
    expect(verifyContactFormToken(VECTOR_TOKEN, verifyOpts(VECTOR_ISSUED_AT_MS - 6_000))).toEqual({
      ok: false,
      reason: 'expired_token',
    });
    expect(
      verifyContactFormToken(VECTOR_TOKEN, verifyOpts(VECTOR_ISSUED_AT_MS + 100, { minDwellMs: 0 }))
        .ok,
    ).toBe(true);
  });

  it('resolves dedicated secret, internal auth secret, and dev fallback, failing closed in production', () => {
    expect(resolveContactFormTokenSecret({ CONTACT_FORM_TOKEN_SECRET: ' dedicated ' })).toBe(
      'dedicated',
    );
    expect(resolveContactFormTokenSecret({ INTERNAL_AUTH_SECRET: 'internal' })).toBe('internal');
    expect(resolveContactFormTokenSecret({ NODE_ENV: 'development' })).toBe(
      DEV_FALLBACK_INTERNAL_AUTH_SECRET,
    );

    const error = vi.fn<(obj: Record<string, unknown>, msg?: string) => void>();
    const logger = {
      info: vi.fn<(obj: Record<string, unknown>, msg?: string) => void>(),
      warn: vi.fn<(obj: Record<string, unknown>, msg?: string) => void>(),
      error,
    };
    expect(() => resolveContactFormTokenSecret({ NODE_ENV: 'production' }, logger)).toThrow(
      ContactFormTokenSecretMissingError,
    );
    expect(error).toHaveBeenCalledWith(
      expect.objectContaining({
        event: 'portal.contact.token_secret_missing',
        seam_type: 'UNSOUND_CONDITION',
      }),
      expect.any(String),
    );
  });

  it('resolves dwell and TTL overrides with safe defaults', () => {
    expect(resolveContactMinDwellMs({})).toBe(2_500);
    expect(resolveContactMinDwellMs({ CONTACT_MIN_DWELL_MS: '0' })).toBe(0);
    expect(resolveContactMinDwellMs({ CONTACT_MIN_DWELL_MS: '-5' })).toBe(2_500);
    expect(resolveContactMinDwellMs({ CONTACT_MIN_DWELL_MS: 'abc' })).toBe(2_500);
    expect(resolveContactFormTokenTtlMs({})).toBe(1_800_000);
    expect(resolveContactFormTokenTtlMs({ CONTACT_FORM_TOKEN_TTL_SECONDS: '60' })).toBe(60_000);
    expect(resolveContactFormTokenTtlMs({ CONTACT_FORM_TOKEN_TTL_SECONDS: '0' })).toBe(1_800_000);
    expect(CONTACT_HONEYPOT_FIELD_NAME).toBe('companyUrl');
  });
});
