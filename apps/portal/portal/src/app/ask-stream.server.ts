import { DEFAULT_SSE_HEADER_TIMEOUT_MS } from '@aklapper/node-runtime/http';

const DEV_SSE_HEADER_TIMEOUT_MS = 60_000;

export function resolveAskStreamHeaderTimeoutMs(
  env: Readonly<Record<string, string | undefined>> = process.env,
): number {
  const raw = env['ASK_SSE_HEADER_TIMEOUT_MS']?.trim();
  if (raw) {
    const parsed = Number(raw);
    if (Number.isFinite(parsed) && parsed > 0) {
      return parsed;
    }
  }
  return env['NODE_ENV'] === 'production'
    ? DEFAULT_SSE_HEADER_TIMEOUT_MS
    : DEV_SSE_HEADER_TIMEOUT_MS;
}
