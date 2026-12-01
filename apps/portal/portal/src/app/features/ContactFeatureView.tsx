import type { ContactActionResult, PortalContactLoaderData } from '@aklapper/core';
import type { RecursiveTuiFormRenderProps } from '@aklapper/ui';
import type { JSX } from 'react';
import { href, useNavigation } from 'react-router';

import { PortalContactPage } from '#pages/contact';

import type { StreamLoaderEnvelope } from '../pane-loader';
import { FeatureStreamBoundary, usePrimaryRouteClose } from './FeatureStreamBoundary';

export interface ContactFeatureViewProps {
  readonly mode: 'route' | 'pane';
  readonly paneId?: string;
  readonly loaderData: StreamLoaderEnvelope<PortalContactLoaderData>;
  readonly actionData?: ContactActionResult;
  readonly isSubmitting: boolean;
  readonly retryNonce?: number;
  readonly isRetrying?: boolean;
  readonly onRetry?: () => void;
  readonly onClose: () => void;
  readonly renderFormElement?: (props: RecursiveTuiFormRenderProps) => JSX.Element;
}

export function ContactFeatureView({
  mode,
  paneId,
  loaderData,
  actionData,
  isSubmitting,
  retryNonce,
  isRetrying,
  onRetry,
  onClose,
  renderFormElement,
}: ContactFeatureViewProps) {
  return (
    <FeatureStreamBoundary<PortalContactLoaderData>
      mode={mode}
      routePath='/contact'
      paneId={paneId}
      title='Contact'
      loadingLabel='Loading contact channel...'
      correlationId={loaderData.correlationId}
      resolve={loaderData.payload}
      retryNonce={retryNonce}
      isRetrying={isRetrying}
      onRetry={onRetry}
      onExit={onClose}
    >
      {({ content, formToken }) => (
        <PortalContactPage
          content={content}
          formToken={formToken}
          actionData={actionData}
          isSubmitting={isSubmitting}
          formAction={href('/contact')}
          onClose={onClose}
          renderFormElement={renderFormElement}
        />
      )}
    </FeatureStreamBoundary>
  );
}

export function ContactRouteView({
  loaderData,
  actionData,
}: {
  readonly loaderData: StreamLoaderEnvelope<PortalContactLoaderData>;
  readonly actionData?: ContactActionResult;
}) {
  const navigation = useNavigation();
  const onClose = usePrimaryRouteClose();
  const isSubmitting =
    navigation.state === 'submitting' && navigation.formAction === href('/contact');

  return (
    <ContactFeatureView
      mode='route'
      loaderData={loaderData}
      actionData={actionData}
      isSubmitting={isSubmitting}
      onClose={onClose}
    />
  );
}
