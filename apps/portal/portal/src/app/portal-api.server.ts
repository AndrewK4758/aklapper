import {
  createPublicAppError,
  isPublicAppError,
  type PortalAboutLoaderData,
  type PortalAgensiLoaderData,
  type PortalAskLoaderData,
  type PortalCadenceLoaderData,
  type PortalContactLoaderData,
  type PortalHomeLoaderData,
  type PortalRootLoaderData,
} from '@aklapper/core';
import {
  DEFAULT_GUEST_QUOTA,
  getPrerenderPortalAboutData,
  getPrerenderPortalAgensiData,
  getPrerenderPortalAskData,
  getPrerenderPortalCadenceData,
  getPrerenderPortalContactData,
  getPrerenderPortalHomeData,
  getPrerenderPortalRootData,
} from '@aklapper/core/prerender';
import { resolveAgensiCreatorHandle } from '@aklapper/node-runtime/agensi';
import { resolveAnalyticsClientIp } from '@aklapper/node-runtime/analytics';
import {
  mintContactFormToken,
  resolveContactFormTokenSecret,
} from '@aklapper/node-runtime/contact-form-token';
import {
  classifyGrpcError,
  getPortalAboutContent,
  getPortalAgensiCatalog,
  getPortalAskContent,
  getPortalCadenceContent,
  getPortalContactContent,
  getPortalHomeContent,
  getPortalRootContent,
  listCadenceRuns,
  signInternalClientIpHeader,
  type GrpcCallMetadata,
  type PortalClientRequestContextInput,
} from '@aklapper/node-runtime/grpc';
import {
  isReactRouterPrerender,
  type SsrStructuredLogger,
} from '@aklapper/node-runtime/ssr/stream';

const DEFAULT_PORTAL_RPC_TIMEOUT_MS = 3_500;

export interface PortalGrpcLoaderOptions {
  readonly correlationId: string;
  readonly logger?: SsrStructuredLogger;
  readonly signal?: AbortSignal;
}

export interface ExtractedClientRequestContext {
  readonly clientContext: PortalClientRequestContextInput;
  readonly signedClientIp: string;
}

export function resolvePortalApiUrl(): string | undefined {
  return process.env['PORTAL_API_URL']?.trim() || undefined;
}

export function resolveCadenceDemoUrl(): string | undefined {
  return process.env['CADENCE_DEMO_URL']?.trim() || undefined;
}

export function createUpstreamUnavailableError(serviceName: string, correlationId: string): Error {
  return Object.assign(new Error(`${serviceName} upstream URL is not configured`), {
    status: 503,
    statusText: 'Service Unavailable',
    data: createPublicAppError({
      code: 'ERR_UPSTREAM_UNAVAILABLE',
      status: 503,
      message: 'Upstream service unreachable.',
      action: 'Retry shortly or go home.',
      correlationId,
    }),
  });
}

export function extractClientRequestContext(
  request: Request,
  guestSessionId?: string | null,
): ExtractedClientRequestContext {
  const clientIp = resolveAnalyticsClientIp(request);
  const signedClientIp = signInternalClientIpHeader(clientIp);
  const headers = request.headers;
  const cloudCountry = headers.get('x-cloud-country') ?? headers.get('cf-ipcountry') ?? '';
  const cloudRegion = headers.get('x-cloud-region') ?? '';

  return {
    signedClientIp,
    clientContext: {
      userAgent: headers.get('user-agent') ?? '',
      referer: headers.get('referer') ?? '',
      host: headers.get('host') ?? '',
      requestUrl: request.url,
      cloudCountry,
      cloudRegion,
      guestSessionId: guestSessionId?.trim() ?? '',
    },
  };
}

export interface PortalPrerenderFallbackOptions {
  readonly source?: string;
  readonly logger?: SsrStructuredLogger;
}

function classifyAndRethrowPortalGrpcError(
  error: unknown,
  correlationId: string,
  source: string,
  logger?: SsrStructuredLogger,
): never {
  if (isPublicAppError(error)) {
    throw error;
  }
  const failure = classifyGrpcError(error, {
    correlationId,
    source,
    normalizeUnavailableStatus: 503,
    ...(logger ? { logger } : {}),
  });
  throw failure.publicError;
}

export async function withPortalPrerenderFallback<T>(
  prerenderFactory: () => T,
  remoteCall: (portalApiUrl: string) => Promise<T>,
  correlationId: string,
  options?: PortalPrerenderFallbackOptions,
): Promise<T> {
  const portalApiUrl = resolvePortalApiUrl();
  if (isReactRouterPrerender()) {
    if (!portalApiUrl) {
      return prerenderFactory();
    }
    try {
      return await remoteCall(portalApiUrl);
    } catch {
      return prerenderFactory();
    }
  }
  if (!portalApiUrl) {
    throw createUpstreamUnavailableError('portal-api', correlationId);
  }
  try {
    return await remoteCall(portalApiUrl);
  } catch (error) {
    classifyAndRethrowPortalGrpcError(
      error,
      correlationId,
      options?.source ?? 'portal.grpc.loader',
      options?.logger,
    );
  }
}

function buildContentMeta(
  baseUrl: string,
  subject: string,
  options: PortalGrpcLoaderOptions,
  role: 'service' | 'guest' = 'service',
): GrpcCallMetadata {
  return {
    baseUrl,
    internalAuth: { role, subject },
    correlationId: options.correlationId,
    timeoutMs: DEFAULT_PORTAL_RPC_TIMEOUT_MS,
    ...(options.signal ? { signal: options.signal } : {}),
    ...(options.logger ? { logger: options.logger } : {}),
  };
}

function buildFallbackOptions(
  source: string,
  options: PortalGrpcLoaderOptions,
): PortalPrerenderFallbackOptions {
  return {
    source,
    ...(options.logger ? { logger: options.logger } : {}),
  };
}

/**
 * Mints a fresh signed contact form token for live SSR requests. Build-time prerender skips minting
 * so static output never embeds a token and never requires runtime secrets.
 */
async function withContactFormToken<T extends object>(
  load: () => Promise<T>,
  logger?: SsrStructuredLogger,
): Promise<T & { formToken?: string }> {
  if (isReactRouterPrerender()) {
    return load();
  }
  const formToken = mintContactFormToken({
    secret: resolveContactFormTokenSecret(process.env, logger),
  });
  const data = await load();
  return { ...data, formToken };
}

export function loadPortalRootDataWithPrerender(
  options: PortalGrpcLoaderOptions,
): Promise<PortalRootLoaderData> {
  return withContactFormToken(
    () =>
      withPortalPrerenderFallback(
        getPrerenderPortalRootData,
        baseUrl => getPortalRootContent(buildContentMeta(baseUrl, 'portal-root', options)),
        options.correlationId,
        buildFallbackOptions('portal.root.loader', options),
      ),
    options.logger,
  );
}

export function loadPortalHomeDataWithPrerender(
  options: PortalGrpcLoaderOptions,
): Promise<PortalHomeLoaderData> {
  return withContactFormToken(
    () =>
      withPortalPrerenderFallback(
        getPrerenderPortalHomeData,
        baseUrl => getPortalHomeContent(buildContentMeta(baseUrl, 'portal-home', options)),
        options.correlationId,
        buildFallbackOptions('portal.home.loader', options),
      ),
    options.logger,
  );
}

export function loadPortalAboutDataWithPrerender(
  options: PortalGrpcLoaderOptions,
): Promise<PortalAboutLoaderData> {
  return withPortalPrerenderFallback(
    getPrerenderPortalAboutData,
    baseUrl => getPortalAboutContent(buildContentMeta(baseUrl, 'portal-about', options)),
    options.correlationId,
    buildFallbackOptions('portal.about.loader', options),
  );
}

export function loadPortalAgensiDataWithPrerender(
  options: PortalGrpcLoaderOptions & { readonly forceRefresh?: boolean },
): Promise<PortalAgensiLoaderData> {
  return withPortalPrerenderFallback(
    () => getPrerenderPortalAgensiData(resolveAgensiCreatorHandle()),
    async baseUrl => {
      const result = await getPortalAgensiCatalog(
        buildContentMeta(baseUrl, 'portal-agensi', options),
        { forceRefresh: options.forceRefresh ?? false },
      );
      return {
        content: result.content,
        skills: result.skills,
        catalogMeta: result.catalogMeta,
      };
    },
    options.correlationId,
    buildFallbackOptions('portal.agensi.loader', options),
  );
}

export function loadPortalAskDataWithPrerender(
  sessionId: string | undefined,
  options: PortalGrpcLoaderOptions,
): Promise<PortalAskLoaderData> {
  return withContactFormToken(
    () =>
      withPortalPrerenderFallback(
        getPrerenderPortalAskData,
        baseUrl =>
          getPortalAskContent(
            buildContentMeta(
              baseUrl,
              sessionId?.trim() || 'portal-ask',
              options,
              sessionId?.trim() ? 'guest' : 'service',
            ),
            sessionId,
          ),
        options.correlationId,
        buildFallbackOptions('portal.ask.loader', options),
      ),
    options.logger,
  );
}

export function loadPortalCadenceDataWithPrerender(
  sessionId: string | undefined,
  options: PortalGrpcLoaderOptions,
): Promise<PortalCadenceLoaderData> {
  return withPortalPrerenderFallback(
    getPrerenderPortalCadenceData,
    async portalApiUrl => {
      const cadenceDemoUrl = resolveCadenceDemoUrl();
      if (!cadenceDemoUrl) {
        throw createUpstreamUnavailableError('cadence-demo', options.correlationId);
      }
      const trimmedSession = sessionId?.trim() || 'guest_anonymous';
      const [cadenceContent, runsResult] = await Promise.all([
        getPortalCadenceContent(buildContentMeta(portalApiUrl, 'portal-cadence', options)),
        listCadenceRuns(buildContentMeta(cadenceDemoUrl, trimmedSession, options, 'guest'), {
          sessionId: sessionId ?? '',
          limit: 8,
        }).catch(error =>
          classifyAndRethrowPortalGrpcError(
            error,
            options.correlationId,
            'portal.cadence.runs.loader',
            options.logger,
          ),
        ),
      ]);
      return {
        content: cadenceContent.content,
        presets: [...cadenceContent.presets],
        quota: runsResult.quota ?? DEFAULT_GUEST_QUOTA,
        recentRuns: [...runsResult.runs],
        goldenRuns: [...runsResult.goldenRuns],
      };
    },
    options.correlationId,
    buildFallbackOptions('portal.cadence.loader', options),
  );
}

export function loadPortalContactDataWithPrerender(
  options: PortalGrpcLoaderOptions,
): Promise<PortalContactLoaderData> {
  return withContactFormToken(
    () =>
      withPortalPrerenderFallback(
        getPrerenderPortalContactData,
        baseUrl => getPortalContactContent(buildContentMeta(baseUrl, 'portal-contact', options)),
        options.correlationId,
        buildFallbackOptions('portal.contact.loader', options),
      ),
    options.logger,
  );
}
