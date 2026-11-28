import type { ContactEmailDeliverySummary } from '@aklapper/core';
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it } from 'vitest';

import { InboxEmailDeliveryStrip } from './InboxEmailDeliveryStrip';

afterEach(cleanup);

function makeSummary(
  overrides: Partial<ContactEmailDeliverySummary> = {},
): ContactEmailDeliverySummary {
  return {
    status: 'sent',
    deliveryMode: 'ai',
    attemptCount: 1,
    providerMessageId: 're_msg_100',
    lastErrorCode: null,
    sentAt: '2026-11-28T12:05:00.000Z',
    updatedAt: '2026-11-28T12:05:00.000Z',
    ...overrides,
  };
}

describe('InboxEmailDeliveryStrip', () => {
  it('renders Not recorded when delivery metadata is null for legacy rows', () => {
    render(<InboxEmailDeliveryStrip delivery={null} />);

    expect(screen.getByTestId('inbox-email-delivery')).toBeTruthy();
    expect(screen.getByText('Not recorded')).toBeTruthy();
  });

  it('renders Fallback Sent badge, mode, attempts, and timestamp for fallback_sent', () => {
    render(
      <InboxEmailDeliveryStrip
        delivery={makeSummary({
          status: 'fallback_sent',
          deliveryMode: 'fallback',
          attemptCount: 2,
          sentAt: '2026-11-28T12:10:00.000Z',
          updatedAt: '2026-11-28T12:10:00.000Z',
        })}
      />,
    );

    expect(screen.getByText('Fallback Sent')).toBeTruthy();
    expect(screen.getByText('fallback')).toBeTruthy();
    expect(screen.getByText('2')).toBeTruthy();
    expect(screen.queryByTestId('inbox-email-delivery-error')).toBeNull();
  });

  it('renders scrubbed error code when present on failed or skipped_cap deliveries', () => {
    render(
      <InboxEmailDeliveryStrip
        delivery={makeSummary({
          status: 'failed',
          deliveryMode: 'none',
          attemptCount: 3,
          providerMessageId: null,
          lastErrorCode: 'enqueue_failed',
          sentAt: null,
          updatedAt: '2026-11-28T12:12:00.000Z',
        })}
      />,
    );

    expect(screen.getByText('Failed')).toBeTruthy();
    expect(screen.getByText('none')).toBeTruthy();
    expect(screen.getByText('3')).toBeTruthy();
    expect(screen.getByTestId('inbox-email-delivery-error').textContent).toBe('enqueue_failed');
  });

  it.each([
    ['sent', 'Sent'],
    ['pending', 'Pending'],
    ['processing', 'Processing'],
    ['sending', 'Sending'],
    ['skipped_cap', 'Skipped (Cap)'],
    ['skipped_unconfigured', 'Skipped (Unconfigured)'],
  ] as const)('renders expected badge label for status %s', (status, expectedLabel) => {
    render(
      <InboxEmailDeliveryStrip
        delivery={makeSummary({
          status,
          deliveryMode: status === 'sent' ? 'ai' : 'pending',
          sentAt: status === 'sent' ? '2026-11-28T12:15:00.000Z' : null,
        })}
      />,
    );

    expect(screen.getByRole('status').textContent).toContain(expectedLabel);
  });
});
