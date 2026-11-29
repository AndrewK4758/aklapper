import type { PortalContactEmailContent } from '@aklapper/core';
import { useState } from 'react';

import styles from './PortalContactEmailPreview.module.css';

export type ContactEmailPreviewBodyMode = 'fallback' | 'ai-sample';
export type ContactEmailPreviewFormatMode = 'html' | 'text';

export interface PortalContactEmailPreviewProps {
  readonly content: PortalContactEmailContent;
}

const SAMPLE_VISITOR_GREETING = 'Hi Alex,';
const SAMPLE_AI_SUBJECT = 'Thanks for reaching out about platform engineering';
const SAMPLE_AI_PARAGRAPHS: readonly string[] = [
  'Thank you for sending a note through my portfolio site regarding distributed Go services and streaming React architecture. I have received your message and will review the details shortly.',
  'I appreciate your interest and will follow up directly once I have had a chance to look everything over.',
];

const LOCKED_BRAND_URL = 'https://andrew-k.us';
const LOCKED_BRAND_HOST = 'andrew-k.us';
const LOCKED_REPLY_TO = 'andrew@andrew-k.us';

function buildPlainTextPreview(
  paragraphs: readonly string[],
  content: PortalContactEmailContent,
): string {
  const blocks: string[] = [
    SAMPLE_VISITOR_GREETING,
    ...paragraphs,
    `${content.signatureClosing}\n${content.signatureName}`,
  ];
  const footerLines = [
    '--',
    `Andrew Klapper // ${LOCKED_BRAND_HOST}`,
    LOCKED_BRAND_URL,
    `Reply directly to ${LOCKED_REPLY_TO}. ${content.footerTagline}`,
  ];
  return `${blocks.join('\n\n')}\n\n${footerLines.join('\n')}`;
}

export function PortalContactEmailPreview({ content }: PortalContactEmailPreviewProps) {
  const [bodyMode, setBodyMode] = useState<ContactEmailPreviewBodyMode>('fallback');
  const [formatMode, setFormatMode] = useState<ContactEmailPreviewFormatMode>('html');

  const activeSubject = bodyMode === 'fallback' ? content.fallbackSubject : SAMPLE_AI_SUBJECT;
  const activeParagraphs =
    bodyMode === 'fallback' ? content.fallbackParagraphs : SAMPLE_AI_PARAGRAPHS;
  const signatureBlock = `${content.signatureClosing}\n${content.signatureName}`;
  const plainTextBody = buildPlainTextPreview(activeParagraphs, content);

  return (
    <div
      className={styles.root}
      data-email-preview-body={bodyMode}
      data-email-preview-format={formatMode}
    >
      <div className={styles.toolbar} role='toolbar' aria-label='Email preview options'>
        <div className={styles.tabGroup}>
          <span className={styles.tabLabel}>Body:</span>
          <button
            type='button'
            className={styles.tabButton}
            aria-pressed={bodyMode === 'fallback'}
            onClick={() => setBodyMode('fallback')}
          >
            Fallback
          </button>
          <button
            type='button'
            className={styles.tabButton}
            aria-pressed={bodyMode === 'ai-sample'}
            onClick={() => setBodyMode('ai-sample')}
          >
            Sample AI
          </button>
        </div>
        <div className={styles.tabGroup}>
          <span className={styles.tabLabel}>Format:</span>
          <button
            type='button'
            className={styles.tabButton}
            aria-pressed={formatMode === 'html'}
            onClick={() => setFormatMode('html')}
          >
            HTML
          </button>
          <button
            type='button'
            className={styles.tabButton}
            aria-pressed={formatMode === 'text'}
            onClick={() => setFormatMode('text')}
          >
            Plain Text
          </button>
        </div>
      </div>

      <div className={styles.subjectRow}>
        <span className={styles.subjectLabel}>Subject:</span>
        <span className={styles.subjectValue}>{activeSubject}</span>
      </div>

      {formatMode === 'html' ? (
        <div className={styles.emailBackdrop}>
          <article className={styles.emailCard} aria-label='Solar Forge HTML email preview'>
            <header className={styles.emailHeader}>
              <div className={styles.emailEyebrow}>{content.headerEyebrow}</div>
              <div className={styles.emailSubtitle}>{content.headerSubtitle}</div>
            </header>
            <div className={styles.emailBody}>
              <p className={styles.emailParagraph}>{SAMPLE_VISITOR_GREETING}</p>
              {activeParagraphs.map((paragraph, index) => (
                <p key={`${bodyMode}-p-${index}`} className={styles.emailParagraph}>
                  {paragraph}
                </p>
              ))}
              <p className={styles.emailParagraph}>{signatureBlock}</p>
            </div>
            <footer className={styles.emailFooter}>
              <div>
                Andrew Klapper //{' '}
                <a
                  href={LOCKED_BRAND_URL}
                  target='_blank'
                  rel='noreferrer noopener'
                  className={styles.emailFooterLink}
                >
                  {LOCKED_BRAND_HOST}
                </a>
              </div>
              <div>
                Reply directly to {LOCKED_REPLY_TO}. {content.footerTagline}
              </div>
            </footer>
          </article>
        </div>
      ) : (
        <pre className={styles.plainTextPre} aria-label='Solar Forge plain-text email preview'>
          {plainTextBody}
        </pre>
      )}
    </div>
  );
}
