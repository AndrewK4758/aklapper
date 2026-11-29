import {
  bridgeGrpcStreamToSse,
  DEFAULT_GRPC_SSE_HEARTBEAT_MS,
  mapProtoInboxEventToSseFrame,
  streamAdminInboxEventsViaGrpc,
} from '@aklapper/node-runtime/grpc';
import {
  createFallbackLogger,
  getOrCreateCorrelationId,
  getRequestContext,
} from '@aklapper/node-runtime/ssr/stream';

import { requireAdminSession } from '../admin-ops.server';
import type { Route } from './+types/api.inbox.stream';

const INBOX_SSE_HEADER_TIMEOUT_MS = 10_000;
const MAX_INBOX_CURSOR_LENGTH = 256;

export function extractBoundedInboxCursor(request: Request): string | undefined {
  const headerCursor = request.headers.get('last-event-id');
  const queryCursor = new URL(request.url).searchParams.get('cursor');
  const candidate = headerCursor && headerCursor.trim().length > 0 ? headerCursor : queryCursor;
  if (!candidate) return undefined;
  const sanitized = candidate.replace(/[\r\n\0]/g, '').trim();
  if (sanitized.length === 0 || sanitized.length > MAX_INBOX_CURSOR_LENGTH) {
    return undefined;
  }
  return sanitized;
}

export async function loader({ request, context }: Route.LoaderArgs): Promise<Response> {
  const correlationId = getOrCreateCorrelationId(request, context);
  const reqCtx = getRequestContext(context);
  const logger = reqCtx?.logger ?? createFallbackLogger('admin-inbox-stream');

  let sessionId: string;
  try {
    const auth = await requireAdminSession(request, {
      context,
      source: 'admin.inbox.stream',
      mode: 'resource',
    });
    sessionId = auth.session.sessionId;
  } catch (thrown) {
    const status = thrown instanceof Response ? thrown.status : 500;
    logger.warn(
      {
        seam_type: 'UNSOUND_CONDITION',
        event: 'admin.inbox.stream.auth_rejected',
        status,
        correlationId,
      },
      'Admin inbox stream request rejected before SSE upgrade',
    );
    throw thrown;
  }

  const cursor = extractBoundedInboxCursor(request);
  const signal = reqCtx?.signal ?? request.signal;

  return bridgeGrpcStreamToSse({
    startStream: ({ signal: streamSignal, onHeader }) =>
      streamAdminInboxEventsViaGrpc(
        sessionId,
        {
          ...(cursor ? { cursor } : {}),
          signal: streamSignal,
          onHeader,
        },
        {
          correlationId,
          logger,
        },
      ),
    mapChunkToSse: chunk =>
      mapProtoInboxEventToSseFrame(chunk, {
        correlationId,
        logger,
      }),
    headerTimeoutMs: INBOX_SSE_HEADER_TIMEOUT_MS,
    heartbeatIntervalMs: DEFAULT_GRPC_SSE_HEARTBEAT_MS,
    cacheControl: 'no-cache, no-transform',
    signal,
    correlationId,
    source: 'admin.inbox.stream',
    logger,
    normalizeUnavailableStatus: 503,
  });
}
