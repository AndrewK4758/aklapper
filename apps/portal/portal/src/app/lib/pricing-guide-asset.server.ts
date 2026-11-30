import { readFile } from 'node:fs/promises';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const CACHE_CONTROL_HEADER = 'public, max-age=3600';
const ALLOW_HEADER = 'GET, HEAD';

const CURRENT_DIR = dirname(fileURLToPath(import.meta.url));
const PORTAL_ROOT = resolve(CURRENT_DIR, '..', '..', '..');

export type PricingGuideFilename =
  | 'andrew-klapper-pricing-guide.html'
  | 'andrew-klapper-pricing-guide.pdf';

function candidateAssetPaths(filename: PricingGuideFilename): readonly string[] {
  return [
    resolve(process.cwd(), 'dist', 'client', 'pricing-guide', filename),
    resolve(process.cwd(), 'public', 'pricing-guide', filename),
    resolve(PORTAL_ROOT, 'dist', 'client', 'pricing-guide', filename),
    resolve(PORTAL_ROOT, 'public', 'pricing-guide', filename),
  ];
}

function isFileMissingError(error: unknown): boolean {
  return (
    typeof error === 'object' &&
    error !== null &&
    'code' in error &&
    (error as { code?: unknown }).code === 'ENOENT'
  );
}

export async function readPricingGuideAsset(
  filename: PricingGuideFilename,
  searchPaths?: readonly string[],
): Promise<Uint8Array | null> {
  const paths = searchPaths ?? candidateAssetPaths(filename);
  for (const candidate of paths) {
    try {
      const data = await readFile(candidate);
      if (data.byteLength > 0) {
        return new Uint8Array(data.buffer, data.byteOffset, data.byteLength);
      }
    } catch (error) {
      if (!isFileMissingError(error)) {
        throw error;
      }
    }
  }
  return null;
}

export function methodNotAllowedResponse(): Response {
  return new Response('Method Not Allowed', {
    status: 405,
    headers: {
      Allow: ALLOW_HEADER,
      'Content-Type': 'text/plain; charset=utf-8',
    },
  });
}

export function pricingGuideNotFoundResponse(): Response {
  return new Response('Pricing guide asset not found', {
    status: 404,
    headers: {
      'Content-Type': 'text/plain; charset=utf-8',
    },
  });
}

export function buildPricingGuideResponse(
  body: Uint8Array,
  contentType: string,
  contentDisposition?: string,
): Response {
  const headers = new Headers({
    'Content-Type': contentType,
    'Cache-Control': CACHE_CONTROL_HEADER,
    'X-Content-Type-Options': 'nosniff',
  });
  if (contentDisposition) {
    headers.set('Content-Disposition', contentDisposition);
  }
  return new Response(Buffer.from(body), { status: 200, headers });
}
