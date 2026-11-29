import {
  introspectSiteContentSchema,
  isKnownSiteContentKey,
  PORTAL_CONTACT_EMAIL_LIMITS,
  PortalContactEmailContentSchema,
  SITE_CONTENT_KEYS,
  SITE_CONTENT_METADATA,
  validateSiteContentMetadata,
} from '../src/index.ts';
import { PORTAL_CONTACT_EMAIL_SEED } from '../src/prerender.ts';

describe('@aklapper/core portal-contact-email template contract', () => {
  it('recognizes portal-contact-email, introspects required plain-text properties, and validates the compiled-default seed', () => {
    expect(SITE_CONTENT_KEYS.portalContactEmail).toBe('portal-contact-email');
    expect(isKnownSiteContentKey('portal-contact-email')).toBe(true);
    expect(SITE_CONTENT_METADATA[SITE_CONTENT_KEYS.portalContactEmail].surface).toBe('portal');

    const jsonSchema = introspectSiteContentSchema(SITE_CONTENT_KEYS.portalContactEmail);
    expect(jsonSchema.type).toBe('object');
    expect(jsonSchema.properties).toEqual(
      expect.objectContaining({
        headerEyebrow: expect.any(Object),
        headerSubtitle: expect.any(Object),
        fallbackSubject: expect.any(Object),
        fallbackParagraphs: expect.any(Object),
        signatureClosing: expect.any(Object),
        signatureName: expect.any(Object),
        footerTagline: expect.any(Object),
      }),
    );

    const validated = validateSiteContentMetadata(
      SITE_CONTENT_KEYS.portalContactEmail,
      PORTAL_CONTACT_EMAIL_SEED,
    );
    expect(validated).toEqual({ ok: true, data: PORTAL_CONTACT_EMAIL_SEED });
    expect(PortalContactEmailContentSchema.parse(PORTAL_CONTACT_EMAIL_SEED)).toEqual(
      PORTAL_CONTACT_EMAIL_SEED,
    );
  });

  it('enforces exact upper boundary on 5 fallback paragraphs (1200 visible chars and 250 words) and rejects 1201 chars or 251 words', () => {
    // 5 paragraphs * 50 words each = 250 words; adjust lengths to hit exactly 1200 visible characters
    // Each word "abcd" = 4 chars; 49 spaces + 50*4 = 249 chars per paragraph? Wait:
    // 48 * 4 + 48 spaces = 240 chars? Let's construct exact 240 chars per paragraph * 5 = 1200 chars, 50 words * 5 = 250 words:
    // 50 words: 49 spaces -> 240 - 49 = 191 non-space chars across 50 words: 41 words of length 4 (164) + 9 words of length 3 (27) = 191!
    const exactParagraph = [
      ...Array.from({ length: 41 }, () => 'abcd'),
      ...Array.from({ length: 9 }, () => 'abc'),
    ].join(' ');
    expect(exactParagraph.length).toBe(240);
    expect(exactParagraph.split(/\s+/).length).toBe(50);

    const exactBoundary = {
      ...PORTAL_CONTACT_EMAIL_SEED,
      fallbackParagraphs: [
        exactParagraph,
        exactParagraph,
        exactParagraph,
        exactParagraph,
        exactParagraph,
      ],
    };
    const passResult = validateSiteContentMetadata(
      SITE_CONTENT_KEYS.portalContactEmail,
      exactBoundary,
    );
    expect(passResult.ok).toBe(true);

    // Add 1 char to exceed 1200 visible chars (keeping 250 words)
    const overChars = {
      ...exactBoundary,
      fallbackParagraphs: [
        `${exactParagraph}x`,
        exactParagraph,
        exactParagraph,
        exactParagraph,
        exactParagraph,
      ],
    };
    const failChars = validateSiteContentMetadata(SITE_CONTENT_KEYS.portalContactEmail, overChars);
    expect(failChars).toEqual(
      expect.objectContaining({
        ok: false,
        issues: expect.arrayContaining([
          expect.objectContaining({ pathKey: 'fallbackParagraphs' }),
        ]),
      }),
    );

    // 251 short words (< 1200 chars) must fail word limit
    const words51 = Array.from({ length: 51 }, () => 'hi').join(' ');
    const words50 = Array.from({ length: 50 }, () => 'hi').join(' ');
    const overWords = {
      ...PORTAL_CONTACT_EMAIL_SEED,
      fallbackParagraphs: [words51, words50, words50, words50, words50],
    };
    const failWords = validateSiteContentMetadata(SITE_CONTENT_KEYS.portalContactEmail, overWords);
    expect(failWords).toEqual(
      expect.objectContaining({
        ok: false,
        issues: expect.arrayContaining([
          expect.objectContaining({ pathKey: 'fallbackParagraphs' }),
        ]),
      }),
    );

    expect(PORTAL_CONTACT_EMAIL_LIMITS.fallbackVisibleCharsMax).toBe(1200);
    expect(PORTAL_CONTACT_EMAIL_LIMITS.fallbackVisibleWordsMax).toBe(250);
  });

  it('rejects control characters, HTML tags, explicit URLs, email addresses, and out-of-bounds paragraph counts', () => {
    const badCases: Array<{
      readonly label: string;
      readonly patch: Record<string, unknown>;
      readonly expectedPath: string;
    }> = [
      {
        label: 'HTML script tag in headerEyebrow',
        patch: { headerEyebrow: '<script>alert(1)</script>' },
        expectedPath: 'headerEyebrow',
      },
      {
        label: 'URL in footerTagline',
        patch: { footerTagline: 'Visit https://evil.example for more.' },
        expectedPath: 'footerTagline',
      },
      {
        label: 'mailto URL in footerTagline',
        patch: { footerTagline: 'Contact mailto:leak@example.com now.' },
        expectedPath: 'footerTagline',
      },
      {
        label: 'email address in signatureName',
        patch: { signatureName: 'leak@example.com' },
        expectedPath: 'signatureName',
      },
      {
        label: 'CR/LF header break in fallbackSubject',
        patch: { fallbackSubject: 'Hello\r\nBcc: attacker@example.com' },
        expectedPath: 'fallbackSubject',
      },
      {
        label: 'NUL byte in signatureClosing',
        patch: { signatureClosing: 'Warmly\u0000,' },
        expectedPath: 'signatureClosing',
      },
      {
        label: 'only 1 fallback paragraph',
        patch: { fallbackParagraphs: ['Single paragraph only.'] },
        expectedPath: 'fallbackParagraphs',
      },
      {
        label: '6 fallback paragraphs',
        patch: {
          fallbackParagraphs: ['One.', 'Two.', 'Three.', 'Four.', 'Five.', 'Six.'],
        },
        expectedPath: 'fallbackParagraphs',
      },
    ];

    for (const tc of badCases) {
      const result = validateSiteContentMetadata(SITE_CONTENT_KEYS.portalContactEmail, {
        ...PORTAL_CONTACT_EMAIL_SEED,
        ...tc.patch,
      });
      expect(result, `expected failure for ${tc.label}`).toEqual(
        expect.objectContaining({
          ok: false,
          issues: expect.arrayContaining([expect.objectContaining({ pathKey: tc.expectedPath })]),
        }),
      );
    }
  });
});
