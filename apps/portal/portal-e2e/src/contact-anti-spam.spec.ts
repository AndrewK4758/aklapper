import { gotoStreamedPage } from '@aklapper/tooling/playwright';
import { type APIRequestContext, expect, test } from '@playwright/test';

const FORM_TOKEN_PATTERN = /name="formToken"[^>]*value="(v1\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)"/;

async function scrapeContactFormToken(request: APIRequestContext): Promise<string> {
  const page = await request.get('/contact');
  expect(page.status()).toBe(200);
  const match = FORM_TOKEN_PATTERN.exec(await page.text());
  expect(match?.[1]).toBeTruthy();
  return match?.[1] ?? '';
}

function contactFields(projectName: string, formToken?: string): Record<string, string> {
  return {
    name: 'Anti Spam Probe',
    email: `anti-spam-${projectName}@example.com`,
    message: 'Direct multipart submission verifying contact form token enforcement.',
    ...(formToken ? { formToken } : {}),
  };
}

test.describe('contact anti-spam enforcement', () => {
  test('rejects missing, tampered, and replayed form tokens on /api/contact', async ({
    request,
  }, testInfo) => {
    const projectName = testInfo.project.name;

    const missing = await request.post('/api/contact', { multipart: contactFields(projectName) });
    expect(missing.status()).toBe(400);
    expect(missing.headers()['x-correlation-id']).toBeTruthy();

    const token = await scrapeContactFormToken(request);
    const tampered = `${token.slice(0, -1)}${token.endsWith('A') ? 'B' : 'A'}`;
    const tamperedRes = await request.post('/api/contact', {
      multipart: contactFields(projectName, tampered),
    });
    expect(tamperedRes.status()).toBe(400);

    const first = await request.post('/api/contact', {
      multipart: contactFields(projectName, token),
    });
    expect(first.status()).toBe(201);
    const replay = await request.post('/api/contact', {
      multipart: contactFields(projectName, token),
    });
    expect(replay.status()).toBe(400);
    expect(await replay.json()).toMatchObject({ ok: false, code: 'ERR_VALIDATION' });
  });

  test('keeps the auxiliary honeypot out of keyboard focus and visually clipped on narrow viewports', async ({
    page,
  }) => {
    await page.setViewportSize({ width: 375, height: 740 });
    await gotoStreamedPage(page, '/contact');
    const auxiliary = page.locator('input[name="companyUrl"]');
    await expect(auxiliary).toHaveCount(1);
    await expect(auxiliary).toHaveAttribute('tabindex', '-1');
    await expect(auxiliary).toHaveAttribute('aria-hidden', 'true');
    await expect(page.locator('[name="website"]')).toHaveCount(0);

    const box = await auxiliary.boundingBox();
    expect(box === null || (box.width <= 1 && box.height <= 1)).toBe(true);
    expect(await auxiliary.evaluate(el => getComputedStyle(el).clipPath)).toBe('inset(50%)');

    await page.getByLabel(/^Name\b/i).focus();
    for (let i = 0; i < 12; i += 1) {
      await page.keyboard.press('Tab');
      expect(await page.evaluate(() => document.activeElement?.getAttribute('name'))).not.toBe(
        'companyUrl',
      );
    }
  });
});
