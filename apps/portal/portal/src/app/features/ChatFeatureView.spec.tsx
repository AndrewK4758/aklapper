import { PortalAskContentSchema, type PortalAskLoaderData } from '@aklapper/core';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { createRoutesStub } from 'react-router';
import { afterEach, describe, expect, it, vi } from 'vitest';

import type { PortalAskPageProps } from '#pages/ask';

import {
  type PaneStreamTransport,
  setActivePaneTransportForTest,
} from '../workspace/portalPaneTransport';
import type { PortalPaneRoute } from '../workspace/portalWorkspaceSnapshot';
import { ChatFeatureView } from './ChatFeatureView';

const SAMPLE_ASK_DATA: PortalAskLoaderData = {
  content: PortalAskContentSchema.parse({
    windowTitle: 'tui :: ask portfolio',
    statusBadge: {
      source: 'svc-ai-ask',
      state: 'idle',
      label: '0/1 replicas',
    },
    description: 'Grounded Q&A and JD match.',
    starterQuestions: ['How does Cloud Run scale?'],
    jdPlaceholder: 'Paste JD...',
    abstentionNotice: 'Strict abstention.',
  }),
  quota: {
    role: 'guest',
    turnsUsed: 0,
    maxTurns: 5,
    tokensUsed: 0,
    maxTokens: 20_000,
  },
  formToken: 'v1.loader.token',
};

describe('ChatFeatureView formToken provisioning & non-remounting refresh', () => {
  afterEach(() => {
    setActivePaneTransportForTest(null);
    vi.restoreAllMocks();
  });

  it('threads loader formToken and refreshes via pane transport without invoking onRetry', async () => {
    const loadSpy = vi.fn<(routePath: PortalPaneRoute, signal: AbortSignal) => void>();
    setActivePaneTransportForTest({
      load: (async (routePath: PortalPaneRoute, signal: AbortSignal) => {
        loadSpy(routePath, signal);
        return {
          correlationId: 'corr-refresh-1',
          payload: Promise.resolve({
            ok: true as const,
            data: { ...SAMPLE_ASK_DATA, formToken: 'v1.refreshed.via.transport' },
          }),
        };
      }) as PaneStreamTransport['load'],
      submitAction: (async () => {
        throw new Error('Unexpected submitAction call');
      }) as PaneStreamTransport['submitAction'],
    });
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(JSON.stringify({ ok: true, status: 'sent' }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );
    const onRetry = vi.fn<() => void>();

    const Stub = createRoutesStub([
      {
        path: '/chat',
        Component: () => (
          <ChatFeatureView
            mode='pane'
            instanceId='pane:chat-1'
            paneId='chat-1'
            loaderData={{
              correlationId: 'corr-initial-1',
              payload: Promise.resolve({ ok: true as const, data: SAMPLE_ASK_DATA }),
            }}
            onRetry={onRetry}
            actionResult={{
              ok: true,
              mode: 'qa',
              submittedText: 'Pricing breakdown please?',
              attemptId: 'att-pane-1',
              response: {
                attemptId: 'att-pane-1',
                conversationId: 'conv-pane-1',
                grounded: true,
                abstained: false,
                mode: 'qa',
                answer: 'Solar Forge pricing details below.',
                sources: [],
                provider: 'gemini',
                tokensUsed: 42,
                pricingFollowUpOffered: true,
              },
            }}
            isSubmitting={false}
            onSubmitAsk={vi.fn<PortalAskPageProps['onSubmitAsk']>()}
            onClose={vi.fn<() => void>()}
          />
        ),
      },
    ]);

    const { container } = render(<Stub initialEntries={['/chat']} />);

    await waitFor(() => {
      expect(screen.getByTestId('pricing-followup-card')).toBeTruthy();
    });

    const hiddenToken = container.querySelector<HTMLInputElement>('input[name="formToken"]');
    expect(hiddenToken?.value).toBe('v1.loader.token');

    fireEvent.change(screen.getByLabelText('Email address for pricing guide'), {
      target: { value: 'pane-buyer@example.com' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Email PDF Guide' }));

    await waitFor(() => {
      expect(loadSpy).toHaveBeenCalledWith('/chat', expect.any(AbortSignal));
    });
    expect(fetchSpy).toHaveBeenCalledTimes(1);
    expect(onRetry).not.toHaveBeenCalled();
    expect(screen.getByTestId('ask-qa-transcript').textContent).toContain(
      'Solar Forge pricing details below.',
    );
  });
});
