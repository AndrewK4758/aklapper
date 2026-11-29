import type {
  ContactEmailDeliveryStatus,
  ContactEmailDeliverySummary,
  Osc7501State,
} from '@aklapper/core';
import { OscStatusBadge } from '@aklapper/ui';

import styles from './InboxEmailDeliveryStrip.module.css';

export interface InboxEmailDeliveryStripProps {
  readonly delivery: ContactEmailDeliverySummary | null | undefined;
}

interface DeliveryBadgeSpec {
  readonly state: Osc7501State;
  readonly label: string;
}

export const DELIVERY_BADGE_BY_STATUS: Readonly<
  Record<ContactEmailDeliveryStatus, DeliveryBadgeSpec>
> = {
  sent: { state: 'ready', label: 'Sent' },
  fallback_sent: { state: 'ready', label: 'Fallback Sent' },
  pending: { state: 'scaling', label: 'Pending' },
  processing: { state: 'running', label: 'Processing' },
  sending: { state: 'running', label: 'Sending' },
  skipped_cap: { state: 'gate', label: 'Skipped (Cap)' },
  skipped_unconfigured: { state: 'idle', label: 'Skipped (Unconfigured)' },
  failed: { state: 'error', label: 'Failed' },
};

function formatTimestamp(iso: string | null): string {
  if (!iso) return '—';
  const parsed = new Date(iso);
  return Number.isNaN(parsed.getTime()) ? iso : parsed.toLocaleString();
}

export function InboxEmailDeliveryStrip({ delivery }: InboxEmailDeliveryStripProps) {
  if (!delivery) {
    return (
      <section
        className={styles.strip}
        aria-label='Thank-you email delivery'
        data-testid='inbox-email-delivery'
      >
        <span className={styles.label}>Thank-You Email</span>
        <p className={styles.empty}>Not recorded</p>
      </section>
    );
  }

  const badge = DELIVERY_BADGE_BY_STATUS[delivery.status];
  const timestampLabel = delivery.sentAt ? 'Sent' : 'Updated';
  const timestampValue = formatTimestamp(delivery.sentAt ?? delivery.updatedAt);

  return (
    <section
      className={styles.strip}
      aria-label='Thank-you email delivery'
      data-testid='inbox-email-delivery'
    >
      <div className={styles.header}>
        <span className={styles.label}>Thank-You Email</span>
        <OscStatusBadge source='email' state={badge.state} label={badge.label} />
      </div>
      <div className={styles.grid}>
        <div>
          <span className={styles.label}>Mode</span>
          <span>{delivery.deliveryMode}</span>
        </div>
        <div>
          <span className={styles.label}>Attempts</span>
          <span>{delivery.attemptCount}</span>
        </div>
        <div>
          <span className={styles.label}>{timestampLabel}</span>
          <span>{timestampValue}</span>
        </div>
        {delivery.lastErrorCode ? (
          <div>
            <span className={styles.label}>Error Code</span>
            <code className={styles.errorCode} data-testid='inbox-email-delivery-error'>
              {delivery.lastErrorCode}
            </code>
          </div>
        ) : null}
      </div>
    </section>
  );
}
