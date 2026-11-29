import type { PortalContactEmailContent } from '../contact-email-template.ts';

export const PORTAL_CONTACT_EMAIL_SEED: PortalContactEmailContent = {
  headerEyebrow: 'ANDREW KLAPPER',
  headerSubtitle: 'andrew-k.us',
  fallbackSubject: 'Thank you for reaching out',
  fallbackParagraphs: [
    'Thank you for taking the time to send a message through my portfolio site. I have received your inquiry and will review the details shortly.',
    'I appreciate your interest and will follow up directly as soon as I have had a chance to look everything over.',
  ],
  signatureClosing: 'Best regards,',
  signatureName: 'Andrew Klapper',
  footerTagline: 'If you have additional details to share, just reply directly.',
};
