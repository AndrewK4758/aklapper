import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { PricingFollowUpCard } from './PricingFollowUpCard';

describe('PricingFollowUpCard', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('renders stealth companyUrl and hidden formToken without legacy website or honeypot labels', () => {
    const { container } = render(
      <PricingFollowUpCard conversationId='conv-123' formToken='v1.payload.sig' />,
    );

    const auxInput = container.querySelector<HTMLInputElement>('input[name="companyUrl"]');
    expect(auxInput).toBeTruthy();
    expect(auxInput?.getAttribute('aria-hidden')).toBe('true');
    expect(auxInput?.tabIndex).toBe(-1);
    expect(auxInput?.getAttribute('autocomplete')).toBe('off');

    const hiddenToken = container.querySelector<HTMLInputElement>('input[name="formToken"]');
    expect(hiddenToken?.type).toBe('hidden');
    expect(hiddenToken?.value).toBe('v1.payload.sig');

    expect(container.querySelector('input[name="website"]')).toBeNull();
    expect(container.textContent).not.toContain('Website');
    expect(container.innerHTML).not.toContain('honeypot');
  });

  it('submits valid email to /api/pricing-followup, attaches formToken, and refreshes token', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(JSON.stringify({ ok: true, status: 'sent' }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );
    const onRefreshFormToken = vi.fn<() => Promise<void>>().mockResolvedValue();

    render(
      <PricingFollowUpCard
        conversationId='conv-123'
        formToken='v1.initial.token'
        onRefreshFormToken={onRefreshFormToken}
      />,
    );

    expect(screen.getByRole('link', { name: 'View Web Guide' }).getAttribute('href')).toBe(
      '/pricing-guide',
    );
    expect(screen.getByRole('link', { name: 'Download PDF' }).getAttribute('href')).toBe(
      '/pricing-guide.pdf',
    );

    fireEvent.change(screen.getByLabelText('Email address for pricing guide'), {
      target: { value: 'buyer@example.com' },
    });
    fireEvent.change(screen.getByLabelText('Your name (optional)'), {
      target: { value: 'Jordan' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Email PDF Guide' }));

    await waitFor(() => {
      expect(screen.getByTestId('pricing-followup-success').textContent).toContain(
        'Pricing guide PDF sent.',
      );
    });

    expect(fetchSpy).toHaveBeenCalledTimes(1);
    const [url, init] = fetchSpy.mock.calls[0] ?? [];
    expect(url).toBe('/api/pricing-followup');
    expect(init?.method).toBe('POST');
    expect(JSON.parse(String(init?.body))).toEqual({
      email: 'buyer@example.com',
      name: 'Jordan',
      conversationId: 'conv-123',
      formToken: 'v1.initial.token',
    });
    expect(onRefreshFormToken).toHaveBeenCalledTimes(1);
  });

  it('guards against concurrent double submission while in flight', async () => {
    let resolveFetch!: (response: Response) => void;
    const pendingFetch = new Promise<Response>(resolve => {
      resolveFetch = resolve;
    });
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockReturnValue(pendingFetch);

    const { container } = render(
      <PricingFollowUpCard conversationId='conv-double' formToken='v1.double.token' />,
    );
    fireEvent.change(screen.getByLabelText('Email address for pricing guide'), {
      target: { value: 'buyer@example.com' },
    });
    const form = container.querySelector('form')!;
    fireEvent.submit(form);
    fireEvent.submit(form);

    expect(fetchSpy).toHaveBeenCalledTimes(1);

    resolveFetch(
      new Response(JSON.stringify({ ok: true, status: 'sent' }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );
    await waitFor(() => {
      expect(screen.getByTestId('pricing-followup-success')).toBeTruthy();
    });
  });

  it('surfaces ActionErrorMetadata in role=alert, preserves aged token only on email typo 400, and awaits refresh on 429 and 503', async () => {
    const fetchSpy = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            code: 'ERR_VALIDATION',
            message: 'Please enter a valid email address.',
            action: 'Check the email format and try again.',
            correlationId: 'corr-typo-1',
            fieldErrors: { email: ['Please enter a valid email address.'] },
          }),
          { status: 400, headers: { 'Content-Type': 'application/json' } },
        ),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            code: 'ERR_RATE_LIMITED',
            message: 'A pricing guide was recently sent to this address or network.',
            action: 'Open /pricing-guide directly.',
            correlationId: 'corr-429-1',
          }),
          { status: 429, headers: { 'Content-Type': 'application/json' } },
        ),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({
            code: 'ERR_UPSTREAM_UNAVAILABLE',
            message: 'Email delivery is temporarily unavailable.',
            action: 'Retry shortly.',
            correlationId: 'corr-503-1',
          }),
          { status: 503, headers: { 'Content-Type': 'application/json' } },
        ),
      );
    let resolve429Refresh!: () => void;
    const refreshGate = new Promise<void>(resolve => {
      resolve429Refresh = resolve;
    });
    const onRefreshFormToken = vi
      .fn<() => Promise<void>>()
      .mockReturnValueOnce(refreshGate)
      .mockResolvedValue();

    render(
      <PricingFollowUpCard formToken='v1.keep.token' onRefreshFormToken={onRefreshFormToken} />,
    );
    fireEvent.change(screen.getByLabelText('Email address for pricing guide'), {
      target: { value: 'bad-email' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Email PDF Guide' }));

    await waitFor(() => {
      const alert = screen.getByTestId('pricing-followup-error');
      expect(alert.getAttribute('role')).toBe('alert');
      expect(alert.textContent).toContain('Please enter a valid email address.');
      expect(alert.textContent).toContain('ERR_VALIDATION');
      expect(alert.textContent).toContain('corr-typo-1');
    });
    expect(onRefreshFormToken).not.toHaveBeenCalled();

    fireEvent.change(screen.getByLabelText('Email address for pricing guide'), {
      target: { value: 'repeat@example.com' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Email PDF Guide' }));
    await waitFor(() => {
      expect(onRefreshFormToken).toHaveBeenCalledTimes(1);
    });
    // Button stays disabled until awaited token refresh settles on 429
    expect((screen.getByRole('button', { name: 'Sending...' }) as HTMLButtonElement).disabled).toBe(
      true,
    );
    resolve429Refresh();
    await waitFor(() => {
      expect(screen.getByTestId('pricing-followup-error').textContent).toContain(
        'A pricing guide was recently sent to this address or network.',
      );
    });

    fireEvent.click(screen.getByRole('button', { name: 'Email PDF Guide' }));
    await waitFor(() => {
      expect(screen.getByTestId('pricing-followup-error').textContent).toContain(
        'Email delivery is temporarily unavailable.',
      );
    });
    expect(fetchSpy).toHaveBeenCalledTimes(3);
    expect(onRefreshFormToken).toHaveBeenCalledTimes(2);
  });
});
