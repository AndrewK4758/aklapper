import type { PortalCadenceLoaderData } from '@aklapper/core';
import type { TerminalPaneViewContext } from '@aklapper/ui';
import { useMemo } from 'react';

import type { PortalCadenceActionResult } from '#pages/cadence';

import type { CadencePaneActionAdapter } from '../../cadence-stream';
import { CadenceFeatureView } from '../CadenceFeatureView';
import { usePaneActionSubmit, usePortalPaneStream } from '../FeatureStreamBoundary';

export function CadencePaneView({ ctx }: { readonly ctx: TerminalPaneViewContext }) {
  const { entry, retry } = usePortalPaneStream<PortalCadenceLoaderData>(ctx.paneId, '/cadence');
  const paneSubmit = usePaneActionSubmit<PortalCadenceActionResult>('/cadence');

  const {
    actionData: paneActionData,
    isSubmitting: paneIsSubmitting,
    submit: submitPaneAction,
  } = paneSubmit;

  const paneAction = useMemo<CadencePaneActionAdapter>(
    () => ({
      data: paneActionData,
      isSubmitting: paneIsSubmitting,
      submit: fields => {
        const formData = new FormData();
        for (const [key, value] of Object.entries(fields)) {
          formData.set(key, value);
        }
        submitPaneAction(formData);
      },
    }),
    [paneActionData, paneIsSubmitting, submitPaneAction],
  );

  return (
    <CadenceFeatureView
      mode='pane'
      instanceId={`pane:${ctx.paneId}`}
      paneId={ctx.paneId}
      loaderData={{ correlationId: entry.correlationId, payload: entry.payload }}
      retryNonce={entry.retryNonce}
      isRetrying={entry.status === 'loading' && entry.retryNonce > 0}
      onRetry={retry}
      paneAction={paneAction}
      onClose={ctx.exitTui}
    />
  );
}
