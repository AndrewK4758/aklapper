import type { PortalAgensiLoaderData } from '@aklapper/core';

import { PortalAgensiPage } from '#pages/agensi';

import type { StreamLoaderEnvelope } from '../pane-loader';
import { FeatureStreamBoundary, usePrimaryRouteClose } from './FeatureStreamBoundary';

export interface AgensiFeatureViewProps {
  readonly mode: 'route' | 'pane';
  readonly loaderData: StreamLoaderEnvelope<PortalAgensiLoaderData>;
  readonly paneId?: string;
  readonly retryNonce?: number;
  readonly isRetrying?: boolean;
  readonly onRetry?: () => void;
  readonly onClose: () => void;
}

export function AgensiFeatureView({
  mode,
  loaderData,
  paneId,
  retryNonce,
  isRetrying,
  onRetry,
  onClose,
}: AgensiFeatureViewProps) {
  return (
    <FeatureStreamBoundary<PortalAgensiLoaderData>
      mode={mode}
      routePath='/agensi'
      paneId={paneId}
      title='Agensi Storefront'
      loadingLabel='Loading Agensi storefront...'
      correlationId={loaderData.correlationId}
      resolve={loaderData.payload}
      retryNonce={retryNonce}
      isRetrying={isRetrying}
      onRetry={onRetry}
      onExit={onClose}
    >
      {({ content, skills, catalogMeta }) => (
        <PortalAgensiPage
          content={content}
          skills={skills}
          catalogMeta={catalogMeta}
          onClose={onClose}
        />
      )}
    </FeatureStreamBoundary>
  );
}

export function AgensiRouteView({
  loaderData,
}: {
  readonly loaderData: StreamLoaderEnvelope<PortalAgensiLoaderData>;
}) {
  const onClose = usePrimaryRouteClose();
  return <AgensiFeatureView mode='route' loaderData={loaderData} onClose={onClose} />;
}
