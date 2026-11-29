import { create } from '@bufbuild/protobuf';

import { createFallbackLogger, type SsrStructuredLogger } from '../request-context.ts';
import type { AdminGrpcCallContext } from './admin-common.ts';
import {
  createInboxClient,
  mapProtoEmailDelivery,
  mapProtoInboxItem,
} from './admin-inbox-client.ts';
import { GrpcPayloadContractError } from './errors.ts';
import {
  StreamInboxEventsRequestSchema,
  type StreamInboxEventsResponse,
} from './gen/admin/v1/inbox_pb.ts';
import type { MappedSseFrame } from './sse-bridge.ts';
import { openServerStreamWithAuth } from './transport.ts';

export interface MapProtoInboxEventContext {
  readonly correlationId?: string;
  readonly logger?: SsrStructuredLogger;
}

export function mapProtoInboxEventToSseFrame(
  chunk: StreamInboxEventsResponse,
  ctx: MapProtoInboxEventContext = {},
): MappedSseFrame | null {
  const cursor = chunk.cursor;
  const event = chunk.event;
  if (!event.case) {
    return null;
  }

  try {
    switch (event.case) {
      case 'connected':
        return {
          id: cursor || event.value.cursor,
          event: 'connected',
          data: {
            cursor: event.value.cursor || cursor,
            serverTime: event.value.serverTime,
          },
        };
      case 'submissionCreated':
        return {
          id: cursor,
          event: 'submission_created',
          data: mapProtoInboxItem(event.value),
        };
      case 'emailDeliveryUpdated': {
        const delivery = mapProtoEmailDelivery(event.value.emailDelivery);
        if (!delivery || !event.value.submissionId) {
          throw new GrpcPayloadContractError(
            'InboxEmailDeliveryUpdated',
            'Missing submissionId or emailDelivery summary',
          );
        }
        return {
          id: cursor,
          event: 'email_delivery_updated',
          data: {
            submissionId: event.value.submissionId,
            emailDelivery: delivery,
          },
        };
      }
      case 'rotate':
        return {
          id: cursor || event.value.cursor,
          event: 'rotate',
          data: {
            cursor: event.value.cursor || cursor,
            reason: event.value.reason,
          },
        };
      default:
        return null;
    }
  } catch (error) {
    const logger = ctx.logger ?? createFallbackLogger('admin-inbox-stream');
    logger.warn(
      {
        seam_type: 'BOUNDARY_FAULT',
        event: 'admin.inbox.stream.payload_contract_violated',
        correlationId: ctx.correlationId ?? 'unknown',
        eventCase: event.case,
      },
      'Admin inbox stream payload failed schema contract validation',
    );
    if (error instanceof GrpcPayloadContractError) {
      throw error;
    }
    throw new GrpcPayloadContractError(
      'StreamInboxEventsResponse',
      error instanceof Error ? error.message : 'Invalid inbox stream payload',
    );
  }
}

export function streamAdminInboxEventsViaGrpc(
  sessionId: string,
  options: {
    readonly cursor?: string;
    readonly signal?: AbortSignal;
    readonly onHeader?: (headers: Headers) => void;
  } = {},
  ctx: AdminGrpcCallContext = {},
): AsyncIterable<StreamInboxEventsResponse> {
  const { client, meta } = createInboxClient(sessionId, ctx);
  return openServerStreamWithAuth('/admin.v1.AdminInboxService/StreamInboxEvents', meta, callOpts =>
    client.streamInboxEvents(
      create(StreamInboxEventsRequestSchema, options.cursor ? { cursor: options.cursor } : {}),
      {
        ...callOpts,
        ...(options.signal ? { signal: options.signal } : {}),
        ...(options.onHeader ? { onHeader: options.onHeader } : {}),
      },
    ),
  );
}
