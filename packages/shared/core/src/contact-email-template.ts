import { z } from 'zod';

export const PORTAL_CONTACT_EMAIL_LIMITS = {
  headerEyebrowMax: 80,
  headerSubtitleMax: 80,
  fallbackSubjectMin: 3,
  fallbackSubjectMax: 120,
  fallbackParagraphsMin: 2,
  fallbackParagraphsMax: 5,
  fallbackParagraphMax: 600,
  fallbackVisibleCharsMax: 1200,
  fallbackVisibleWordsMax: 250,
  signatureClosingMax: 80,
  signatureNameMax: 80,
  footerTaglineMax: 160,
} as const;

const HTML_TAG_RE = /<[a-zA-Z/!]/;
const EXPLICIT_URL_RE = /(?:https?:\/\/|mailto:|www\.)/i;

function hasForbiddenControlChar(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code <= 0x1f || code === 0x7f) {
      return true;
    }
  }
  return false;
}

function plainTextField(min: number, max: number, label: string) {
  return z
    .string()
    .refine(val => !hasForbiddenControlChar(val), `${label} must not contain control characters`)
    .trim()
    .min(min)
    .max(max)
    .refine(val => !HTML_TAG_RE.test(val), `${label} must be plain text without HTML markup`)
    .refine(val => !EXPLICIT_URL_RE.test(val), `${label} must not contain URLs`)
    .refine(val => !val.includes('@'), `${label} must not contain email addresses`);
}

function countVisibleChars(paragraphs: readonly string[]): number {
  let total = 0;
  for (const paragraph of paragraphs) {
    total += Array.from(paragraph).length;
  }
  return total;
}

function countVisibleWords(paragraphs: readonly string[]): number {
  let total = 0;
  for (const paragraph of paragraphs) {
    const trimmed = paragraph.trim();
    if (trimmed.length > 0) {
      total += trimmed.split(/\s+/).length;
    }
  }
  return total;
}

export const PortalContactEmailContentSchema = z.object({
  headerEyebrow: plainTextField(1, PORTAL_CONTACT_EMAIL_LIMITS.headerEyebrowMax, 'Header eyebrow'),
  headerSubtitle: plainTextField(
    1,
    PORTAL_CONTACT_EMAIL_LIMITS.headerSubtitleMax,
    'Header subtitle',
  ),
  fallbackSubject: plainTextField(
    PORTAL_CONTACT_EMAIL_LIMITS.fallbackSubjectMin,
    PORTAL_CONTACT_EMAIL_LIMITS.fallbackSubjectMax,
    'Fallback subject',
  ),
  fallbackParagraphs: z
    .array(
      plainTextField(1, PORTAL_CONTACT_EMAIL_LIMITS.fallbackParagraphMax, 'Fallback paragraph'),
    )
    .min(PORTAL_CONTACT_EMAIL_LIMITS.fallbackParagraphsMin)
    .max(PORTAL_CONTACT_EMAIL_LIMITS.fallbackParagraphsMax)
    .refine(
      paragraphs =>
        countVisibleChars(paragraphs) <= PORTAL_CONTACT_EMAIL_LIMITS.fallbackVisibleCharsMax,
      `Fallback paragraphs combined must be at most ${PORTAL_CONTACT_EMAIL_LIMITS.fallbackVisibleCharsMax} characters`,
    )
    .refine(
      paragraphs =>
        countVisibleWords(paragraphs) <= PORTAL_CONTACT_EMAIL_LIMITS.fallbackVisibleWordsMax,
      `Fallback paragraphs combined must be at most ${PORTAL_CONTACT_EMAIL_LIMITS.fallbackVisibleWordsMax} words`,
    ),
  signatureClosing: plainTextField(
    1,
    PORTAL_CONTACT_EMAIL_LIMITS.signatureClosingMax,
    'Signature closing',
  ),
  signatureName: plainTextField(1, PORTAL_CONTACT_EMAIL_LIMITS.signatureNameMax, 'Signature name'),
  footerTagline: plainTextField(1, PORTAL_CONTACT_EMAIL_LIMITS.footerTaglineMax, 'Footer tagline'),
});

export type PortalContactEmailContent = z.infer<typeof PortalContactEmailContentSchema>;
