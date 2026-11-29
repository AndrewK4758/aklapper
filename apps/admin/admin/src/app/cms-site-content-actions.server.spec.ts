import { SITE_CONTENT_KEYS } from '@aklapper/core';
import { PORTAL_CONTACT_EMAIL_SEED } from '@aklapper/core/prerender';
import type { SsrStructuredLogger } from '@aklapper/node-runtime/ssr/stream';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const { upsertMock } = vi.hoisted(() => ({
  upsertMock: vi.fn<(...args: unknown[]) => Promise<{ key: string; updatedAt: string }>>(),
}));

vi.mock('@aklapper/node-runtime/grpc', () => ({
  upsertAdminSiteContentViaGrpc: upsertMock,
}));

import { handleUpsertSiteContentIntent } from './cms-site-content-actions.server';

function makeLogger() {
  const infoCalls: Array<Record<string, unknown>> = [];
  const warnCalls: Array<Record<string, unknown>> = [];
  const logger: SsrStructuredLogger = {
    info: (obj: unknown) => {
      if (obj && typeof obj === 'object') infoCalls.push(obj as Record<string, unknown>);
    },
    warn: (obj: unknown) => {
      if (obj && typeof obj === 'object') warnCalls.push(obj as Record<string, unknown>);
    },
    error: vi.fn<(...args: unknown[]) => void>(),
  };
  return { logger, infoCalls, warnCalls };
}

function makeFormData(key: string, metadataJson: string): FormData {
  const fd = new FormData();
  fd.set('key', key);
  fd.set('markdownBody', 'Solar Forge thank-you email template.');
  fd.set('metadataJson', metadataJson);
  return fd;
}

describe('handleUpsertSiteContentIntent for portal-contact-email', () => {
  beforeEach(() => {
    upsertMock.mockReset();
  });

  it('commits valid portal-contact-email updates and logs DELTA_AUDIT_GAP with sanitizationVerified=true', async () => {
    const { logger, infoCalls } = makeLogger();
    upsertMock.mockResolvedValueOnce({
      key: SITE_CONTENT_KEYS.portalContactEmail,
      updatedAt: '2026-11-29T04:00:00.000Z',
    });

    const outcome = await handleUpsertSiteContentIntent(
      makeFormData(SITE_CONTENT_KEYS.portalContactEmail, JSON.stringify(PORTAL_CONTACT_EMAIL_SEED)),
      {
        sessionId: 'sess-1',
        correlationId: 'corr-save-1',
        logger,
        adminActor: 'andrew',
      },
    );

    expect(outcome.status).toBe(200);
    expect(outcome.payload.ok).toBe(true);
    expect(infoCalls).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          event: 'admin.cms.site_content_upsert_committed',
          seam_type: 'DELTA_AUDIT_GAP',
          sanitizationVerified: true,
          key: SITE_CONTENT_KEYS.portalContactEmail,
          adminActor: 'andrew',
          correlationId: 'corr-save-1',
        }),
      ]),
    );
  });

  it('rejects schema-invalid portal-contact-email payloads with HTTP 400 and logs site_content_invalid_payload', async () => {
    const { logger, warnCalls } = makeLogger();
    const invalidDraft = {
      ...PORTAL_CONTACT_EMAIL_SEED,
      footerTagline: 'Visit https://evil.example now',
    };

    const outcome = await handleUpsertSiteContentIntent(
      makeFormData(SITE_CONTENT_KEYS.portalContactEmail, JSON.stringify(invalidDraft)),
      {
        sessionId: 'sess-1',
        correlationId: 'corr-invalid-1',
        logger,
        adminActor: 'andrew',
      },
    );

    expect(outcome.status).toBe(400);
    expect(outcome.payload.ok).toBe(false);
    expect(outcome.payload.code).toBe('ERR_VALIDATION');
    expect(upsertMock).not.toHaveBeenCalled();
    expect(warnCalls).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          event: 'admin.cms.site_content_invalid_payload',
          key: SITE_CONTENT_KEYS.portalContactEmail,
          reason: 'schema_validation_failed',
          correlationId: 'corr-invalid-1',
        }),
      ]),
    );
  });

  it('surfaces HTTP 422 ERR_CONSTRAINT with sanitizationFindings and tailored message on privacy rejection', async () => {
    const { logger } = makeLogger();
    const privacyError = Object.assign(new Error('privacy_sanitization_rejected'), {
      name: 'PrivacySanitizationError',
      code: 'ERR_CONSTRAINT',
      status: 422,
      findings: [
        {
          field: 'metadataJson.footerTagline',
          category: 'denylist',
          ruleId: 'denylist_term',
          location: 'offset 10',
        },
      ],
    });
    upsertMock.mockRejectedValueOnce(privacyError);

    const outcome = await handleUpsertSiteContentIntent(
      makeFormData(SITE_CONTENT_KEYS.portalContactEmail, JSON.stringify(PORTAL_CONTACT_EMAIL_SEED)),
      {
        sessionId: 'sess-1',
        correlationId: 'corr-priv-1',
        logger,
        adminActor: 'andrew',
      },
    );

    expect(outcome.status).toBe(422);
    expect(outcome.payload.ok).toBe(false);
    expect(outcome.payload.code).toBe('ERR_CONSTRAINT');
    expect(outcome.payload.message).toBe(
      'Contact Thank-You Email content failed privacy sanitization policy.',
    );
    expect(outcome.payload.sanitizationFindings?.length).toBeGreaterThan(0);
  });
});
