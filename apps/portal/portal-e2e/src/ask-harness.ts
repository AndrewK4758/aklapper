import { spawn, type ChildProcess } from 'node:child_process';
import { createHmac } from 'node:crypto';
import { createServer, type IncomingMessage, type ServerResponse } from 'node:http';

import { fetchJson, reserveLoopbackPort, type RunningNodeApi } from '@aklapper/tooling/e2e';

import { handleMockChatCompletions } from './ask-harness-sse.ts';
import {
  buildSanitizedPortalEnv,
  DEFAULT_E2E_INTERNAL_AUTH_SECRET,
  ensurePortalProductionBuild,
  PORTAL_APP_DIR,
  startAiAskService,
  startCadenceDemoService,
  startIsolatedPortalServer,
  startPortalApiService,
  stopChildGracefully,
} from './go-services-harness.ts';

const VECTOR_DIMS = 768;

interface StoredVectorPoint {
  readonly id: string;
  readonly vector: readonly number[];
  readonly payload: Readonly<Record<string, unknown>>;
}

export interface RunningMockAiAndQdrant {
  readonly baseUrl: string;
  readonly close: () => Promise<void>;
}

function buildEmbeddingVector(input: string): number[] {
  const lower = input.toLowerCase();
  const isUnrelated =
    lower.includes('xylophone') ||
    lower.includes('underwater') ||
    lower.includes('flamingo') ||
    lower.includes('quantum soup') ||
    lower.includes('unrelated medical');
  const vec = Array.from({ length: VECTOR_DIMS }, () => 0.01);
  if (isUnrelated) {
    vec[0] = 0.02;
    vec[1] = 0.99;
  } else {
    vec[0] = 0.99;
    vec[1] = 0.02;
  }
  return vec;
}

async function readJsonBody(req: IncomingMessage): Promise<Record<string, unknown>> {
  const chunks: Buffer[] = [];
  for await (const chunk of req) {
    chunks.push(typeof chunk === 'string' ? Buffer.from(chunk) : chunk);
  }
  const raw = Buffer.concat(chunks).toString('utf8').trim();
  if (!raw) return {};
  return JSON.parse(raw) as Record<string, unknown>;
}

function writeJsonResponse(res: ServerResponse, status: number, body: unknown): void {
  res.writeHead(status, { 'content-type': 'application/json' });
  res.end(JSON.stringify(body));
}

export async function startMockAiAndQdrantServer(): Promise<RunningMockAiAndQdrant> {
  const port = await reserveLoopbackPort();
  const points = new Map<string, StoredVectorPoint>();

  const server = createServer(async (req, res) => {
    const urlPath = (req.url ?? '/').split('?')[0] ?? '/';
    const method = req.method ?? 'GET';

    if (method === 'GET' && (urlPath === '/health' || urlPath === '/healthz')) {
      writeJsonResponse(res, 200, { status: 'ok' });
      return;
    }

    if (method === 'PUT' && urlPath === '/collections/portfolio_docs') {
      writeJsonResponse(res, 200, { status: 'ok', result: true });
      return;
    }

    if (method === 'GET' && urlPath === '/collections/portfolio_docs') {
      writeJsonResponse(res, 200, {
        status: 'ok',
        result: {
          status: 'green',
          points_count: points.size,
          config: { params: { vectors: { size: VECTOR_DIMS, distance: 'Cosine' } } },
        },
      });
      return;
    }

    if (method === 'PUT' && urlPath === '/collections/portfolio_docs/points') {
      const body = await readJsonBody(req);
      const rawPoints = Array.isArray(body['points']) ? body['points'] : [];
      for (const item of rawPoints) {
        if (!item || typeof item !== 'object') continue;
        const candidate = item as Record<string, unknown>;
        const id = String(candidate['id'] ?? '').trim();
        if (!id) continue;
        points.set(id, {
          id,
          vector: Array.isArray(candidate['vector']) ? (candidate['vector'] as number[]) : [],
          payload:
            candidate['payload'] && typeof candidate['payload'] === 'object'
              ? (candidate['payload'] as Record<string, unknown>)
              : {},
        });
      }
      writeJsonResponse(res, 200, { status: 'ok', result: { status: 'completed' } });
      return;
    }

    if (method === 'POST' && urlPath === '/collections/portfolio_docs/points/scroll') {
      const listed = Array.from(points.values()).map(pt => ({ id: pt.id }));
      writeJsonResponse(res, 200, {
        status: 'ok',
        result: { points: listed, next_page_offset: null },
      });
      return;
    }

    if (method === 'POST' && urlPath === '/collections/portfolio_docs/points/delete') {
      const body = await readJsonBody(req);
      const ids = Array.isArray(body['points']) ? body['points'] : [];
      for (const id of ids) {
        points.delete(String(id));
      }
      writeJsonResponse(res, 200, { status: 'ok', result: { status: 'completed' } });
      return;
    }

    if (method === 'POST' && urlPath === '/collections/portfolio_docs/points/search') {
      const body = await readJsonBody(req);
      const vec = Array.isArray(body['vector']) ? (body['vector'] as number[]) : [];
      const limit = typeof body['limit'] === 'number' && body['limit'] > 0 ? body['limit'] : 4;
      const isLowSimilarity = (vec[1] ?? 0) > 0.5;
      const allPoints = Array.from(points.values()).slice(0, limit);
      const hits = isLowSimilarity
        ? [
            {
              id: allPoints[0]?.id ?? 'low-evidence-1',
              score: 0.21,
              payload: {
                title: 'Unmatched Background Reference',
                snippet: 'No semantic overlap with query topic.',
                category: 'general',
                source: 'curated',
              },
            },
          ]
        : allPoints.map(pt => ({
            id: pt.id,
            score: 0.89,
            payload: pt.payload,
          }));
      writeJsonResponse(res, 200, { status: 'ok', result: hits });
      return;
    }

    if (method === 'POST' && urlPath === '/v1/embeddings') {
      const body = await readJsonBody(req);
      const inputText = typeof body['input'] === 'string' ? body['input'] : '';
      writeJsonResponse(res, 200, {
        data: [{ embedding: buildEmbeddingVector(inputText), index: 0 }],
      });
      return;
    }

    if (method === 'POST' && urlPath === '/v1/chat/completions') {
      const body = await readJsonBody(req);
      await handleMockChatCompletions(req, res, body, writeJsonResponse);
      return;
    }

    writeJsonResponse(res, 404, { error: `Unhandled mock route: ${method} ${urlPath}` });
  });

  await new Promise<void>((resolveListen, rejectListen) => {
    server.once('error', rejectListen);
    server.listen(port, '127.0.0.1', () => resolveListen());
  });

  return {
    baseUrl: `http://127.0.0.1:${port}`,
    close: async () => {
      await new Promise<void>(resolveClose => server.close(() => resolveClose()));
    },
  };
}

export function signInternalAuthTokenForTest(options: {
  readonly role: 'admin' | 'guest' | 'service';
  readonly subject: string;
  readonly secret: string;
  readonly ttlSeconds?: number;
}): string {
  const iat = Math.floor(Date.now() / 1000);
  const exp = iat + Math.max(1, options.ttlSeconds ?? 60);
  const payloadB64 = Buffer.from(
    JSON.stringify({ role: options.role, sub: options.subject, iat, exp }),
    'utf8',
  ).toString('base64url');
  const signingInput = `v1.${payloadB64}`;
  const sigB64 = createHmac('sha256', options.secret).update(signingInput).digest('base64url');
  return `${signingInput}.${sigB64}`;
}

export async function startIsolatedPortalWithoutAsk(): Promise<RunningNodeApi> {
  const closedPort = await reserveLoopbackPort();
  const secret = process.env['INTERNAL_AUTH_SECRET']?.trim() || DEFAULT_E2E_INTERNAL_AUTH_SECRET;
  const portalApi = await startPortalApiService({ secret });
  try {
    const portal = await startIsolatedPortalServer({
      portalApiUrl: portalApi.baseUrl,
      aiAskUrl: `http://127.0.0.1:${closedPort}`,
      cadenceDemoUrl: '',
      secret,
    });
    return {
      baseUrl: portal.baseUrl,
      port: portal.port,
      close: async () => {
        await portal.close().catch(() => {});
        await portalApi.close().catch(() => {});
      },
    };
  } catch (err) {
    await portalApi.close().catch(() => {});
    throw err;
  }
}

async function runServePortalSupervisor(): Promise<void> {
  const databaseUrl = process.env['DATABASE_URL']?.trim();
  if (!databaseUrl) {
    throw new Error('DATABASE_URL must be set before starting portal-e2e supervisor');
  }
  const secret = process.env['INTERNAL_AUTH_SECRET']?.trim() || DEFAULT_E2E_INTERNAL_AUTH_SECRET;
  const portalPort = Number(process.env['PORTAL_PORT'] ?? process.env['PORT'] ?? 4300);

  ensurePortalProductionBuild();

  const mockServer = await startMockAiAndQdrantServer();
  let portalApi: Awaited<ReturnType<typeof startPortalApiService>> | null = null;
  let aiAsk: Awaited<ReturnType<typeof startAiAskService>> | null = null;
  let cadenceDemo: Awaited<ReturnType<typeof startCadenceDemoService>> | null = null;
  let portalChild: ChildProcess | null = null;

  let cleaningUp = false;
  const cleanup = async () => {
    if (cleaningUp) return;
    cleaningUp = true;
    await Promise.allSettled([
      portalChild ? stopChildGracefully(portalChild) : Promise.resolve(),
      portalApi ? portalApi.close() : Promise.resolve(),
      aiAsk ? aiAsk.close() : Promise.resolve(),
      cadenceDemo ? cadenceDemo.close() : Promise.resolve(),
      mockServer.close(),
    ]);
  };

  process.once('SIGTERM', () => {
    void cleanup().finally(() => process.exit(0));
  });
  process.once('SIGINT', () => {
    void cleanup().finally(() => process.exit(0));
  });

  try {
    [portalApi, aiAsk, cadenceDemo] = await Promise.all([
      startPortalApiService({ secret, inheritStdio: true }),
      startAiAskService({
        databaseUrl,
        mockBaseUrl: mockServer.baseUrl,
        secret,
        inheritStdio: true,
      }),
      startCadenceDemoService({
        databaseUrl,
        mockBaseUrl: mockServer.baseUrl,
        secret,
        inheritStdio: true,
      }),
    ]);

    const adminToken = signInternalAuthTokenForTest({
      role: 'admin',
      subject: 'portal-e2e-supervisor',
      secret,
    });
    const reindexRes = await fetchJson<{ indexed: number }>(`${aiAsk.baseUrl}/v1/ask/reindex`, {
      method: 'POST',
      headers: { 'x-internal-auth': adminToken },
    });
    if (reindexRes.status !== 200 || reindexRes.data.indexed < 1) {
      throw new Error(
        `Expected initial ai-ask reindex to seed corpus, got ${JSON.stringify(reindexRes)}`,
      );
    }

    portalChild = spawn(process.execPath, ['--conditions=@aklapper/source', './src/server.ts'], {
      cwd: PORTAL_APP_DIR,
      env: buildSanitizedPortalEnv({
        NODE_ENV: 'production',
        HOST: '127.0.0.1',
        PORT: String(portalPort),
        PORTAL_PORT: String(portalPort),
        INTERNAL_AUTH_SECRET: secret,
        CONTACT_MIN_DWELL_MS: process.env['CONTACT_MIN_DWELL_MS'] ?? '0',
        PORTAL_API_URL: portalApi.baseUrl,
        AI_ASK_URL: aiAsk.baseUrl,
        CADENCE_DEMO_URL: cadenceDemo.baseUrl,
      }),
      stdio: 'inherit',
    });

    await new Promise<void>(resolveExit => {
      portalChild?.once('exit', code => {
        void cleanup().finally(() => {
          process.exitCode = code ?? 0;
          resolveExit();
        });
      });
    });
  } catch (err) {
    await cleanup();
    throw err;
  }
}

if (import.meta.main && process.argv.includes('--serve-portal')) {
  await runServePortalSupervisor();
}
