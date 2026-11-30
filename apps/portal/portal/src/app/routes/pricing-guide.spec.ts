import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

import { describe, expect, it } from 'vitest';

import { readPricingGuideAsset } from '../lib/pricing-guide-asset.server';
import { action as htmlAction, loader as htmlLoader } from './pricing-guide';
import { action as pdfAction, loader as pdfLoader } from './pricing-guide-pdf';

const CURRENT_DIR = dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = resolve(CURRENT_DIR, '..', '..', '..', '..', '..', '..');

function sha256(bytes: Uint8Array): string {
  return createHash('sha256').update(bytes).digest('hex');
}

describe('portal /pricing-guide and /pricing-guide.pdf routes', () => {
  it('serves the Solar Forge HTML pricing guide on GET /pricing-guide', async () => {
    const res = await htmlLoader({
      request: new Request('https://andrew-k.us/pricing-guide', { method: 'GET' }),
    });

    expect(res.status).toBe(200);
    expect(res.headers.get('Content-Type')).toBe('text/html; charset=utf-8');
    expect(res.headers.get('Cache-Control')).toBe('public, max-age=3600');
    const body = await res.text();
    expect(body.toLowerCase()).toContain('<!doctype html>');
    expect(body).toContain('Andrew Klapper');
    expect(body).toContain('Engineering Rate Card');
  });

  it('serves the Solar Forge PDF pricing guide with valid %PDF header on GET /pricing-guide.pdf', async () => {
    const res = await pdfLoader({
      request: new Request('https://andrew-k.us/pricing-guide.pdf', { method: 'GET' }),
    });

    expect(res.status).toBe(200);
    expect(res.headers.get('Content-Type')).toBe('application/pdf');
    expect(res.headers.get('Content-Disposition')).toBe(
      'inline; filename="andrew-klapper-pricing-guide.pdf"',
    );
    expect(res.headers.get('Cache-Control')).toBe('public, max-age=3600');
    const bytes = new Uint8Array(await res.arrayBuffer());
    expect(bytes.byteLength).toBeGreaterThan(10_000);
    expect(Buffer.from(bytes.subarray(0, 5)).toString('ascii')).toBe('%PDF-');
  });

  it('keeps portal public PDF and ai-ask embedded PDF byte-identical by SHA-256', async () => {
    const portalPdfPath = resolve(
      REPO_ROOT,
      'apps/portal/portal/public/pricing-guide/andrew-klapper-pricing-guide.pdf',
    );
    const aiAskPdfPath = resolve(
      REPO_ROOT,
      'apis/go/ai-ask/ai-ask/assets/andrew-klapper-pricing-guide.pdf',
    );
    const [portalBytes, aiAskBytes] = await Promise.all([
      readFile(portalPdfPath),
      readFile(aiAskPdfPath),
    ]);

    expect(portalBytes.byteLength).toBeGreaterThan(10_000);
    expect(sha256(portalBytes)).toBe(sha256(aiAskBytes));
  });

  it('rejects non-GET methods with 405 Method Not Allowed', () => {
    const htmlRes = htmlAction();
    const pdfRes = pdfAction();

    expect(htmlRes.status).toBe(405);
    expect(htmlRes.headers.get('Allow')).toBe('GET, HEAD');
    expect(pdfRes.status).toBe(405);
    expect(pdfRes.headers.get('Allow')).toBe('GET, HEAD');
  });

  it('returns null cleanly when asset paths are missing', async () => {
    const missing = await readPricingGuideAsset('andrew-klapper-pricing-guide.pdf', [
      '/nonexistent/pricing-guide.pdf',
    ]);
    expect(missing).toBeNull();
  });
});
