import type { PortalAskLoaderData } from '@aklapper/core';
import type { TerminalPaneViewContext } from '@aklapper/ui';

import type { PortalAskActionResult } from '#pages/ask';

import { ChatFeatureView } from '../ChatFeatureView';
import { usePaneActionSubmit, usePortalPaneStream } from '../FeatureStreamBoundary';

export function ChatPaneView({ ctx }: { readonly ctx: TerminalPaneViewContext }) {
  const { entry, retry } = usePortalPaneStream<PortalAskLoaderData>(ctx.paneId, '/chat');
  const paneSubmit = usePaneActionSubmit<PortalAskActionResult>('/chat');

  return (
    <ChatFeatureView
      mode='pane'
      instanceId={`pane:${ctx.paneId}`}
      paneId={ctx.paneId}
      loaderData={{ correlationId: entry.correlationId, payload: entry.payload }}
      rawEnvelope={entry.envelope}
      retryNonce={entry.retryNonce}
      isRetrying={entry.status === 'loading' && entry.retryNonce > 0}
      onRetry={retry}
      actionResult={paneSubmit.actionData}
      isSubmitting={paneSubmit.isSubmitting}
      onSubmitAsk={({ mode, text, attemptId }) => {
        const formData = new FormData();
        formData.set('mode', mode);
        formData.set('text', text);
        formData.set('attemptId', attemptId);
        paneSubmit.submit(formData);
      }}
      onClose={ctx.exitTui}
    />
  );
}
