import type { ContactActionResult, PortalContactLoaderData } from '@aklapper/core';
import type { TerminalPaneViewContext } from '@aklapper/ui';
import { href } from 'react-router';

import { ContactFeatureView } from '../ContactFeatureView';
import { usePaneActionSubmit, usePortalPaneStream } from '../FeatureStreamBoundary';

export function ContactPaneView({ ctx }: { readonly ctx: TerminalPaneViewContext }) {
  const { entry, retry } = usePortalPaneStream<PortalContactLoaderData>(ctx.paneId, '/contact');
  const paneSubmit = usePaneActionSubmit<ContactActionResult>('/contact');

  return (
    <ContactFeatureView
      mode='pane'
      paneId={ctx.paneId}
      loaderData={{ correlationId: entry.correlationId, payload: entry.payload }}
      actionData={paneSubmit.actionData}
      isSubmitting={paneSubmit.isSubmitting}
      retryNonce={entry.retryNonce}
      isRetrying={entry.status === 'loading' && entry.retryNonce > 0}
      onRetry={retry}
      onClose={ctx.exitTui}
      renderFormElement={({ className, onSubmit, children }) => (
        <form
          action={href('/contact')}
          method='post'
          encType='multipart/form-data'
          noValidate
          className={className}
          onSubmit={event => {
            onSubmit(event);
            if (event.defaultPrevented) return;
            event.preventDefault();
            paneSubmit.submit(new FormData(event.currentTarget));
          }}
        >
          {children}
        </form>
      )}
    />
  );
}
