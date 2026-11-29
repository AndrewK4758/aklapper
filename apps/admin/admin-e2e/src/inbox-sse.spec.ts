import { randomUUID } from 'node:crypto';

import { createDbPool } from '@aklapper/db';
import {
  gotoStreamedPage,
  trackPageErrors,
  waitForStreamedReveal,
} from '@aklapper/tooling/playwright';
import { expect, test } from '@playwright/test';

import {
  buildIsolatedTestIp,
  cleanupIsolatedAuthState,
  HAS_DATABASE_URL,
  seedIsolatedAdmin,
} from './admin-helpers.js';

test.describe('admin inbox real-time SSE', () => {
  test('rejects unauthenticated GET /api/inbox/stream with HTTP 401 JSON', async ({ request }) => {
    const res = await request.get('/api/inbox/stream');
    expect(res.status()).toBe(401);
    expect(res.headers()['content-type'] ?? '').toContain('application/json');
  });

  test('streams new submissions, live email status updates, and tab-visibility catch-up without reload', async ({
    browser,
  }, testInfo) => {
    test.skip(!HAS_DATABASE_URL, 'Requires DATABASE_URL for live PostgreSQL 19 SSE verification.');
    test.setTimeout(60_000);

    const suffix = randomUUID().slice(0, 8);
    const handle = `sseadmin_${testInfo.project.name.replace(/[^a-z]/g, '')}_${suffix}`;
    const password = `SsePass!${suffix}99`;
    const testIp = buildIsolatedTestIp(testInfo.project.name, 7);

    const sub1Id = randomUUID();
    const sub2Id = randomUUID();
    const sub1Name = `Live Arrival ${suffix}`;
    const sub2Name = `Catchup Arrival ${suffix}`;

    await seedIsolatedAdmin(handle, password);
    const context = await browser.newContext({
      extraHTTPHeaders: { 'x-forwarded-for': testIp },
    });
    const page = await context.newPage();
    const getErrors = trackPageErrors(page);
    const pool = createDbPool();

    try {
      await gotoStreamedPage(page, '/inbox', { waitUntil: 'networkidle' });
      await expect(page).toHaveURL(/\/login\?next=%2Finbox$/);
      await page.getByLabel('Admin Handle', { exact: true }).fill(handle);
      await page.getByLabel('Password', { exact: true }).fill(password);
      await page.getByRole('button', { name: 'Sign in with Password' }).click();

      const continueBtn = page.getByRole('button', { name: 'Continue to Console' });
      await expect(continueBtn).toBeVisible({ timeout: 15_000 });
      await continueBtn.click();
      await expect(page).toHaveURL(/\/inbox$/);
      await waitForStreamedReveal(page);

      const liveBadge = page.getByTestId('inbox-live-status');
      await expect(liveBadge).toContainText('Live', { timeout: 10_000 });

      // Insert a new submission in PG19 and verify live appearance without reload.
      await pool.query(
        `INSERT INTO contact_submissions (id, name, email, message)
         VALUES ($1::uuid, $2, $3, $4)`,
        [sub1Id, sub1Name, `live-${suffix}@example.com`, 'Real-time SSE submission verification.'],
      );
      const rowButton = page.getByRole('button', { name: new RegExp(sub1Name) });
      await expect(rowButton).toBeVisible({ timeout: 10_000 });

      // Insert an email delivery transition to 'sent' and verify badge updates live.
      await pool.query(
        `INSERT INTO contact_email_deliveries (
           submission_id, status, delivery_mode, attempt_count, idempotency_key, provider_message_id, sent_at, updated_at
         ) VALUES ($1::uuid, 'sent', 'ai', 1, $2, $3, NOW(), NOW())`,
        [sub1Id, `contact-thank-you/${sub1Id}`, `re_e2e_${suffix}`],
      );
      await expect(rowButton).toContainText('Sent', { timeout: 10_000 });

      // Simulate tab hide -> immediate disconnect -> Paused badge.
      await page.evaluate(() => {
        Object.defineProperty(document, 'visibilityState', {
          configurable: true,
          get: () => 'hidden',
        });
        document.dispatchEvent(new Event('visibilitychange'));
      });
      await expect(liveBadge).toContainText('Paused', { timeout: 5_000 });

      // Insert a second submission while tab is hidden.
      await pool.query(
        `INSERT INTO contact_submissions (id, name, email, message)
         VALUES ($1::uuid, $2, $3, $4)`,
        [
          sub2Id,
          sub2Name,
          `catchup-${suffix}@example.com`,
          'Missed while tab was hidden; delivered via cursor catch-up.',
        ],
      );

      // Simulate tab visible -> reconnect with cursor -> Live badge + catch-up delivery.
      await page.evaluate(() => {
        Object.defineProperty(document, 'visibilityState', {
          configurable: true,
          get: () => 'visible',
        });
        document.dispatchEvent(new Event('visibilitychange'));
      });
      await expect(liveBadge).toContainText('Live', { timeout: 10_000 });
      await expect(page.getByRole('button', { name: new RegExp(sub2Name) })).toBeVisible({
        timeout: 10_000,
      });

      expect(getErrors()).toEqual([]);
    } finally {
      await pool
        .query('DELETE FROM contact_submissions WHERE id = ANY($1::uuid[])', [[sub1Id, sub2Id]])
        .catch(() => undefined);
      await pool.end().catch(() => undefined);
      await context.close().catch(() => undefined);
      await cleanupIsolatedAuthState([handle], [`auth:ip:${testIp}`, `auth:handle:${handle}`]);
    }
  });
});
