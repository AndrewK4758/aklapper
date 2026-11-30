import type { ContactActionResult, PortalContactContent } from '@aklapper/core';
import { bootstrapDocumentAnalytics, resetAnalyticsBootstrap } from '@aklapper/core/analytics';
import { act, render, screen } from '@testing-library/react';
import { createMemoryRouter, RouterProvider } from 'react-router';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { PortalContactPage } from './index';

const CONTENT: PortalContactContent = {
  windowTitle: 'CONTACT // Direct Transmission',
  description: 'Direct TUI contact form.',
  statusBadge: { source: 'contact-form', state: 'ready', label: 'pg19 ready' },
  form: {
    id: 'contact',
    slug: 'contact',
    title: 'Direct Transmission',
    description: 'Send a validated transmission.',
    cliCommand: 'contact',
    submitLabel: 'Transmit',
    resetLabel: 'Reset',
    nodes: [
      {
        kind: 'field',
        id: 'contact-name',
        name: 'name',
        fieldType: 'text',
        label: 'Name',
        required: true,
        minLength: 2,
      },
    ],
  },
};

describe('portal/pages/contact', () => {
  afterEach(() => {
    resetAnalyticsBootstrap();
    document.head.innerHTML = '';
    vi.restoreAllMocks();
  });

  it('renders a transmission receipt after submission', () => {
    const onClose = vi.fn<() => void>();
    const successResult: ContactActionResult = {
      ok: true,
      submission: {
        id: 'rcpt-001',
        name: 'Ada Lovelace',
        email: 'ada@example.com',
        phone: null,
        attachmentName: null,
        attachmentSizeBytes: null,
        attachmentSha256: null,
        createdAt: '2026-11-24T00:00:00.000Z',
      },
    };

    const router = createMemoryRouter([
      {
        path: '/',
        element: (
          <PortalContactPage
            content={CONTENT}
            actionData={successResult}
            isSubmitting={false}
            onClose={onClose}
          />
        ),
      },
    ]);

    render(<RouterProvider router={router} />);

    expect(screen.getByTestId('contact-receipt')).toBeTruthy();
    expect(screen.getByText('rcpt-001')).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Return to Terminal' }).getAttribute('href')).toBe('/');
  });

  it('forwards structured error code, action, and correlationId into the form alert banner', () => {
    const failedResult: ContactActionResult = {
      ok: false,
      source: 'database',
      formError: 'Database temporarily unavailable.',
      fieldErrors: {},
      code: 'ERR_DB_UNAVAILABLE',
      action: 'Retry shortly or share ID.',
      correlationId: 'corr-contact-503',
    };

    const router = createMemoryRouter([
      {
        path: '/',
        element: (
          <PortalContactPage
            content={CONTENT}
            actionData={failedResult}
            isSubmitting={false}
            onClose={vi.fn<() => void>()}
          />
        ),
      },
    ]);

    render(<RouterProvider router={router} />);

    const alert = screen.getByRole('alert');
    expect(alert.textContent).toContain('Database temporarily unavailable.');
    expect(alert.textContent).toContain('ERR_DB_UNAVAILABLE');
    expect(alert.textContent).toContain('Retry shortly or share ID.');
    expect(alert.textContent).toContain('corr-contact-503');
  });

  it('keeps hidden analyticsSessionId synchronized reactively via useSyncExternalStore when canonical sessionId reconciles', async () => {
    vi.useFakeTimers();
    try {
      const metaEndpoint = document.createElement('meta');
      metaEndpoint.name = 'aklapper-analytics-endpoint';
      metaEndpoint.content = '/api/analytics/ingest';
      const metaApp = document.createElement('meta');
      metaApp.name = 'aklapper-analytics-app';
      metaApp.content = 'portal';
      document.head.append(metaEndpoint, metaApp);

      vi.spyOn(globalThis, 'fetch').mockResolvedValue(
        new Response(
          JSON.stringify({
            accepted: 1,
            sessionId: 'sess_reconciled_contact',
            ipHash: 'h_contact',
          }),
          { status: 202, headers: { 'content-type': 'application/json' } },
        ),
      );

      const client = bootstrapDocumentAnalytics(document);
      const router = createMemoryRouter([
        {
          path: '/',
          element: (
            <PortalContactPage
              content={CONTENT}
              isSubmitting={false}
              onClose={vi.fn<() => void>()}
            />
          ),
        },
      ]);

      const { container } = render(<RouterProvider router={router} />);
      const hiddenInput = container.querySelector<HTMLInputElement>(
        'input[name="analyticsSessionId"]',
      );
      expect(hiddenInput).not.toBeNull();
      expect(hiddenInput?.value).toBe(client?.sessionId);

      await act(async () => {
        await vi.advanceTimersByTimeAsync(350);
      });
      expect(hiddenInput?.value).toBe('sess_reconciled_contact');
    } finally {
      vi.useRealTimers();
    }
  });

  it('renders the stealth auxiliary honeypot and the server-issued formToken without legacy identifiers', () => {
    const router = createMemoryRouter([
      {
        path: '/',
        element: (
          <PortalContactPage
            content={CONTENT}
            formToken='v1.signed-token-payload.signature'
            isSubmitting={false}
            onClose={vi.fn<() => void>()}
          />
        ),
      },
    ]);
    const { container } = render(<RouterProvider router={router} />);

    const auxiliary = container.querySelector<HTMLInputElement>('input[name="companyUrl"]');
    expect(auxiliary).not.toBeNull();
    expect(auxiliary?.className).toMatch(/auxiliaryField/);
    expect(auxiliary?.tabIndex).toBe(-1);
    expect(auxiliary?.getAttribute('aria-hidden')).toBe('true');
    expect(auxiliary?.getAttribute('autocomplete')).toBe('off');
    expect(auxiliary?.value).toBe('');

    const tokenInput = container.querySelector<HTMLInputElement>('input[name="formToken"]');
    expect(tokenInput?.type).toBe('hidden');
    expect(tokenInput?.value).toBe('v1.signed-token-payload.signature');

    expect(container.querySelector('[name="website"]')).toBeNull();
    expect(container.querySelector('[class*="honeypot"]')).toBeNull();
  });
});
