import { randomUUID } from 'node:crypto';

import type { ContactActionResult } from '@aklapper/core';
import {
  CONTACT_FORM_TOKEN_FIELD_NAME,
  CONTACT_HONEYPOT_FIELD_NAME,
  resolveContactFormTokenSecret,
  resolveContactFormTokenTtlMs,
  resolveContactMinDwellMs,
  verifyContactFormToken,
} from '@aklapper/node-runtime/contact-form-token';
import type { SsrStructuredLogger } from '@aklapper/node-runtime/ssr/stream';

export interface ContactAntiSpamRejection {
  readonly status: number;
  readonly payload: ContactActionResult;
}

export function readContactFormToken(formData: FormData): string {
  return String(formData.get(CONTACT_FORM_TOKEN_FIELD_NAME) ?? '').trim();
}

/**
 * Returns a synthetic success receipt when the hidden auxiliary field is populated. The receipt is
 * shaped exactly like a persisted submission so automated senders cannot detect the filter.
 */
export function sinkholeHoneypotSubmission(
  formData: FormData,
  correlationId: string,
  logger: SsrStructuredLogger,
): ContactActionResult | null {
  const honeypotValue = String(formData.get(CONTACT_HONEYPOT_FIELD_NAME) ?? '').trim();
  if (!honeypotValue) {
    return null;
  }
  logger.warn(
    {
      event: 'portal.contact.honeypot_sinkholed',
      seam_type: 'RULE_DIVERGENCE',
      branch: 'honeypot_sinkholed',
      reason: 'honeypot_populated',
      correlationId,
    },
    'Contact submission sinkholed by honeypot',
  );
  const phone = String(formData.get('phone') ?? '').trim();
  return {
    ok: true,
    submission: {
      id: randomUUID(),
      name: String(formData.get('name') ?? '').trim() || 'Visitor',
      email:
        String(formData.get('email') ?? '')
          .trim()
          .toLowerCase() || 'visitor@example.com',
      phone: phone || null,
      attachmentName: null,
      attachmentSizeBytes: null,
      attachmentSha256: null,
      createdAt: new Date().toISOString(),
    },
  };
}

/** Edge fast-fail so invalid, expired, or sub-human-speed tokens never wake portal-api. */
export function rejectInvalidContactFormToken(
  formData: FormData,
  correlationId: string,
  logger: SsrStructuredLogger,
): ContactAntiSpamRejection | null {
  const result = verifyContactFormToken(readContactFormToken(formData), {
    secret: resolveContactFormTokenSecret(process.env, logger),
    nowMs: Date.now(),
    ttlMs: resolveContactFormTokenTtlMs(),
    minDwellMs: resolveContactMinDwellMs(),
  });
  if (result.ok) {
    return null;
  }
  logger.warn(
    {
      event: 'portal.contact.token_rejected',
      seam_type: 'BOUNDARY_FAULT',
      branch: 'token_rejected',
      reason: result.reason,
      correlationId,
    },
    'Contact submission rejected by form token verification',
  );
  return {
    status: 400,
    payload: {
      ok: false,
      source: 'server',
      formError: 'This contact form session is invalid or expired. Please refresh and try again.',
      fieldErrors: {},
      code: 'ERR_VALIDATION',
      action: 'Review highlighted fields and retry.',
      correlationId,
    },
  };
}
