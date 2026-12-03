import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import { describe, expect, it } from 'vitest';

import { GITHUB_OPTIONAL_ENV_VARS } from '../src/sync-github-env-config.ts';

describe('contact owner notification environment and CD workflow defaults', () => {
  it('exposes owner notification optional keys and retains visitor daily cap key', () => {
    expect(GITHUB_OPTIONAL_ENV_VARS).toContain('CONTACT_EMAIL_OWNER_TO');
    expect(GITHUB_OPTIONAL_ENV_VARS).toContain('CONTACT_EMAIL_OWNER_DAILY_MAX');
    expect(GITHUB_OPTIONAL_ENV_VARS).toContain('CONTACT_EMAIL_DAILY_MAX');
  });

  it('configures ai-ask owner notification defaults and portal-api 45/day visitor fallback in cd-gcp.yml', () => {
    const workflow = readFileSync(
      resolve(import.meta.dirname, '../../../.github/workflows/cd-gcp.yml'),
      'utf8',
    );
    expect(workflow).toContain(
      "CONTACT_EMAIL_OWNER_TO: ${{ vars.CONTACT_EMAIL_OWNER_TO || 'andrew@andrew-k.us' }}",
    );
    expect(workflow).toContain(
      "CONTACT_EMAIL_OWNER_DAILY_MAX: ${{ vars.CONTACT_EMAIL_OWNER_DAILY_MAX || '50' }}",
    );
    expect(workflow).toContain(
      "CONTACT_EMAIL_DAILY_MAX: ${{ vars.CONTACT_EMAIL_DAILY_MAX || '45' }}",
    );
    expect(workflow).toContain('CONTACT_EMAIL_OWNER_TO: process.env.CONTACT_EMAIL_OWNER_TO');
    expect(workflow).toContain(
      'CONTACT_EMAIL_OWNER_DAILY_MAX: process.env.CONTACT_EMAIL_OWNER_DAILY_MAX',
    );
    expect(workflow).toContain('CONTACT_EMAIL_DAILY_MAX: process.env.CONTACT_EMAIL_DAILY_MAX');
  });
});
