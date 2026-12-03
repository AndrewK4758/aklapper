import { describe, expect, it, vi } from 'vitest';

import { resolveMigrateJobConfig, runMigrateJobCli } from '../src/migrate-job.ts';

describe('node-db combined migrate-job runner', () => {
  it('defaults to migrate-only bootstrap config and rejects unsupported SEED_MODE values', () => {
    expect(resolveMigrateJobConfig({})).toEqual({
      runSeedContent: false,
      runSeedAdmin: false,
      seedMode: 'bootstrap',
    });

    expect(
      resolveMigrateJobConfig({
        RUN_SEED_CONTENT: 'true',
        RUN_SEED_ADMIN: 'true',
        SEED_MODE: 'upsert',
      }),
    ).toEqual({
      runSeedContent: true,
      runSeedAdmin: true,
      seedMode: 'upsert',
    });

    expect(() => resolveMigrateJobConfig({ SEED_MODE: 'truncate' })).toThrow(
      /Unsupported SEED_MODE/,
    );
  });

  it('runs only migrations when neither seed flag is enabled', async () => {
    const runMigrations = vi.fn<() => Promise<void>>(async () => undefined);
    const seedDatabase = vi.fn<() => Promise<void>>(async () => undefined);
    const seedAdmin = vi.fn<() => Promise<void>>(async () => undefined);

    await runMigrateJobCli({
      env: {},
      handlers: {
        runMigrations,
        seedDatabase,
        seedAdmin,
      },
    });

    expect(runMigrations).toHaveBeenCalledTimes(1);
    expect(seedDatabase).not.toHaveBeenCalled();
    expect(seedAdmin).not.toHaveBeenCalled();
  });

  it('runs migrations and content seed while stripping ADMIN_PASSWORD when RUN_SEED_ADMIN is false', async () => {
    const callOrder: string[] = [];
    const seenEnvs: Array<Record<string, string | undefined>> = [];

    await runMigrateJobCli({
      env: {
        RUN_SEED_CONTENT: 'true',
        RUN_SEED_ADMIN: 'false',
        SEED_MODE: 'bootstrap',
        ADMIN_PASSWORD: 'should-not-leak-when-seed-admin-false',
        DOSSIER_PRIVACY_DENYLIST: 'secret-denylist',
      },
      handlers: {
        runMigrations: async () => {
          callOrder.push('migrate');
        },
        seedDatabase: async opts => {
          callOrder.push(`seed:${opts.mode}`);
          seenEnvs.push(opts.env);
        },
        seedAdmin: async () => {
          callOrder.push('seed-admin');
        },
      },
    });

    expect(callOrder).toEqual(['migrate', 'seed:bootstrap']);
    expect(seenEnvs[0]?.['ADMIN_PASSWORD']).toBeUndefined();
    expect(seenEnvs[0]?.['DOSSIER_PRIVACY_DENYLIST']).toBe('secret-denylist');
  });

  it('runs migrations and content+admin seed in a single pass without invoking seedAdmin twice', async () => {
    const callOrder: string[] = [];
    const seenEnvs: Array<Record<string, string | undefined>> = [];

    await runMigrateJobCli({
      env: {
        RUN_SEED_CONTENT: 'true',
        RUN_SEED_ADMIN: 'true',
        SEED_MODE: 'upsert',
        ADMIN_PASSWORD: 'rotated-password',
      },
      handlers: {
        runMigrations: async () => {
          callOrder.push('migrate');
        },
        seedDatabase: async opts => {
          callOrder.push(`seed:${opts.mode}`);
          seenEnvs.push(opts.env);
        },
        seedAdmin: async () => {
          callOrder.push('seed-admin');
        },
      },
    });

    expect(callOrder).toEqual(['migrate', 'seed:upsert']);
    expect(seenEnvs[0]?.['ADMIN_PASSWORD']).toBe('rotated-password');
  });

  it('runs migrations followed by admin seed when only RUN_SEED_ADMIN is enabled', async () => {
    const callOrder: string[] = [];

    await runMigrateJobCli({
      env: {
        RUN_SEED_ADMIN: 'true',
        ADMIN_HANDLE: 'admin',
        ADMIN_PASSWORD: 'rotated-password',
      },
      handlers: {
        runMigrations: async () => {
          callOrder.push('migrate');
        },
        seedDatabase: async () => {
          callOrder.push('seed');
        },
        seedAdmin: async () => {
          callOrder.push('seed-admin');
        },
      },
    });

    expect(callOrder).toEqual(['migrate', 'seed-admin']);
  });
});
