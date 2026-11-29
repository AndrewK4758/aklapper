import type { PortalAboutLoaderData } from '@aklapper/core';
import type { TerminalPaneViewContext } from '@aklapper/ui';

import { AboutFeatureView } from '../AboutFeatureView';
import { usePortalPaneStream } from '../FeatureStreamBoundary';

export function AboutPaneView({ ctx }: { readonly ctx: TerminalPaneViewContext }) {
  const { entry, retry } = usePortalPaneStream<PortalAboutLoaderData>(ctx.paneId, '/about');
  return (
    <AboutFeatureView
      mode='pane'
      paneId={ctx.paneId}
      loaderData={{ correlationId: entry.correlationId, payload: entry.payload }}
      retryNonce={entry.retryNonce}
      isRetrying={entry.status === 'loading' && entry.retryNonce > 0}
      onRetry={retry}
      onClose={ctx.exitTui}
    />
  );
}
