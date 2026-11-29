import type { PortalAgensiLoaderData } from '@aklapper/core';
import type { TerminalPaneViewContext } from '@aklapper/ui';

import { AgensiFeatureView } from '../AgensiFeatureView';
import { usePortalPaneStream } from '../FeatureStreamBoundary';

export function AgensiPaneView({ ctx }: { readonly ctx: TerminalPaneViewContext }) {
  const { entry, retry } = usePortalPaneStream<PortalAgensiLoaderData>(ctx.paneId, '/agensi');
  return (
    <AgensiFeatureView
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
