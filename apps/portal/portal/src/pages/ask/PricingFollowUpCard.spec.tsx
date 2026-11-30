import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { PricingFollowUpCard } from './PricingFollowUpCard';

describe('PricingFollowUpCard', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('submits valid email to /api/pricing-followup and displays confirmation', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(JSON.stringify({ ok: true, status: 'sent' }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );

    render(<PricingFollowUpCard conversationId='conv-123' />);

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
    });
  });

  it('shows rate-limit error message when backend returns 429', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(
        JSON.stringify({
          code: 'ERR_RATE_LIMITED',
          message: 'A pricing guide was recently sent to this address or network.',
        }),
        { status: 429, headers: { 'Content-Type': 'application/json' } },
      ),
    );

    render(<PricingFollowUpCard />);
    fireEvent.change(screen.getByLabelText('Email address for pricing guide'), {
      target: { value: 'repeat@example.com' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Email PDF Guide' }));

    await waitFor(() => {
      expect(screen.getByTestId('pricing-followup-error').textContent).toContain(
        'A pricing guide was recently sent to this address or network.',
      );
    });
  });
});
