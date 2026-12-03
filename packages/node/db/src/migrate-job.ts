import { loadWorkspaceEnv } from '@aklapper/node-runtime/env';
import type { Pool } from 'pg';

import { createDb, createDbPool } from './client.ts';
import { runMigrationCli } from './migrate.ts';
import { seedAdminUserFromEnv } from './seed-admin.ts';
import { seedDatabase } from './seed.ts';

export type MigrateJobSeedMode = 'bootstrap' | 'upsert';

export interface MigrateJobConfig {
  readonly runSeedContent: boolean;
  readonly runSeedAdmin: boolean;
  readonly seedMode: MigrateJobSeedMode;
}

export function resolveMigrateJobConfig(
  env: Readonly<Record<string, string | undefined>> = process.env,
): MigrateJobConfig {
  const runSeedContent = env['RUN_SEED_CONTENT'] === 'true';
  const runSeedAdmin = env['RUN_SEED_ADMIN'] === 'true';
  const rawMode = (env['SEED_MODE'] ?? 'bootstrap').trim();
  if (rawMode !== 'bootstrap' && rawMode !== 'upsert') {
    throw new Error(`Unsupported SEED_MODE "${rawMode}"; expected "bootstrap" or "upsert".`);
  }
  return {
    runSeedContent,
    runSeedAdmin,
    seedMode: rawMode,
  };
}

export interface MigrateJobHandlers {
  readonly runMigrations: () => Promise<void>;
  readonly seedDatabase: (options: {
    mode: MigrateJobSeedMode;
    env: Record<string, string | undefined>;
  }) => Promise<void>;
  readonly seedAdmin: (env: Record<string, string | undefined>) => Promise<unknown>;
}

export interface RunMigrateJobOptions {
  readonly pool?: Pool;
  readonly env?: Readonly<Record<string, string | undefined>>;
  readonly handlers?: MigrateJobHandlers;
}

export async function runMigrateJobCli(options: RunMigrateJobOptions = {}): Promise<void> {
  const env = options.env ?? process.env;
  const config = resolveMigrateJobConfig(env);

  if (options.handlers) {
    await executeMigrateJob(config, env, options.handlers);
    return;
  }

  const ownsPool = !options.pool;
  const pool = options.pool ?? createDbPool();
  const db = createDb(pool);

  try {
    await executeMigrateJob(config, env, {
      runMigrations: async () => runMigrationCli({ pool }),
      seedDatabase: async seedOpts => seedDatabase(db, seedOpts),
      seedAdmin: async activeEnv => seedAdminUserFromEnv(db, activeEnv),
    });
  } finally {
    if (ownsPool) {
      await pool.end();
    }
  }
}

async function executeMigrateJob(
  config: MigrateJobConfig,
  env: Readonly<Record<string, string | undefined>>,
  handlers: MigrateJobHandlers,
): Promise<void> {
  await handlers.runMigrations();

  if (!config.runSeedContent && !config.runSeedAdmin) {
    return;
  }

  const effectiveEnv: Record<string, string | undefined> = { ...env };
  if (!config.runSeedAdmin) {
    delete effectiveEnv['ADMIN_PASSWORD'];
  }

  if (config.runSeedContent) {
    await handlers.seedDatabase({ mode: config.seedMode, env: effectiveEnv });
    console.info(
      JSON.stringify({
        event: 'db.migrate_job.seed_content',
        mode: config.seedMode,
        status: 'applied',
      }),
    );
    return;
  }

  if (config.runSeedAdmin) {
    await handlers.seedAdmin(effectiveEnv);
  }
}

if (import.meta.main) {
  loadWorkspaceEnv({ startDir: import.meta.dirname });
  await runMigrateJobCli();
}
