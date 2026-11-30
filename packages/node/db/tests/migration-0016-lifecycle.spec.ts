import { randomUUID } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import { createDb, createDbPool, runMigrations } from '../src/index.ts';
import { ignoreAdminShutdownPoolError, withDatabaseName } from './pg-privilege-helpers.ts';

const ownerDatabaseUrl = process.env['TEST_DATABASE_URL'] ?? process.env['DATABASE_URL'];
const drizzleDir = resolve(import.meta.dirname, '../drizzle');
const PORTAL_POLICIES = [
  'rate_limit_buckets_portal_insert',
  'rate_limit_buckets_portal_select',
  'rate_limit_buckets_portal_update',
] as const;

interface PolicyRow {
  readonly policyname: string;
  readonly qual: string | null;
  readonly with_check: string | null;
}

async function readPortalPolicies(pool: Pool): Promise<Map<string, string>> {
  const res = await pool.query<PolicyRow>(
    `SELECT policyname, qual, with_check
     FROM pg_policies
     WHERE schemaname = 'public' AND tablename = 'rate_limit_buckets' AND policyname = ANY($1)
     ORDER BY policyname`,
    [PORTAL_POLICIES],
  );
  return new Map(
    res.rows.map(row => [row.policyname, `${row.qual ?? ''} ${row.with_check ?? ''}`]),
  );
}

async function runSqlFile(pool: Pool, fileName: string): Promise<void> {
  const sql = readFileSync(resolve(drizzleDir, fileName), 'utf8');
  for (const stmt of sql.split('--> statement-breakpoint')) {
    const trimmed = stmt.trim();
    if (trimmed) await pool.query(trimmed);
  }
}

function expectAntiSpamPrefixes(policies: Map<string, string>, present: boolean): void {
  expect([...policies.keys()]).toEqual([...PORTAL_POLICIES]);
  for (const definition of policies.values()) {
    expect(definition.includes('contact:global:')).toBe(present);
    expect(definition.includes('contact:nonce:')).toBe(present);
    expect(definition).toContain('contact:ip:%');
    expect(definition).toContain('contact_email:day:');
  }
}

describe.skipIf(!ownerDatabaseUrl)(
  'PostgreSQL 19 migration 0016_contact_anti_spam_rls apply -> rollback -> reapply',
  () => {
    const dbName = `aklapper_m0016_${randomUUID().replace(/-/g, '').slice(0, 12)}`;
    let adminPool: Pool;
    let testPool: Pool;

    beforeAll(async () => {
      adminPool = createDbPool(withDatabaseName(ownerDatabaseUrl!, 'postgres'));
      await adminPool.query(`CREATE DATABASE "${dbName}"`);
      testPool = createDbPool(withDatabaseName(ownerDatabaseUrl!, dbName));
    }, 30_000);

    afterAll(async () => {
      await testPool?.end().catch(ignoreAdminShutdownPoolError);
      if (adminPool) {
        await adminPool
          .query(
            `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`,
            [dbName],
          )
          .catch(() => undefined);
        await adminPool.query(`DROP DATABASE IF EXISTS "${dbName}"`).catch(() => undefined);
        await adminPool.end().catch(() => undefined);
      }
    }, 30_000);

    it('widens portal_app RLS for contact global/nonce prefixes, restores 0013 policies on rollback, and reapplies idempotently', async () => {
      await runMigrations(createDb(testPool));
      const applied = await readPortalPolicies(testPool);
      expect(applied.size).toBe(PORTAL_POLICIES.length);
      expectAntiSpamPrefixes(applied, true);

      await runSqlFile(testPool, '0016_contact_anti_spam_rls.down.sql');
      const rolledBack = await readPortalPolicies(testPool);
      expect(rolledBack.size).toBe(PORTAL_POLICIES.length);
      expectAntiSpamPrefixes(rolledBack, false);

      await runSqlFile(testPool, '0016_contact_anti_spam_rls.sql');
      await runSqlFile(testPool, '0016_contact_anti_spam_rls.sql');
      const reapplied = await readPortalPolicies(testPool);
      expect(reapplied.size).toBe(PORTAL_POLICIES.length);
      expectAntiSpamPrefixes(reapplied, true);
    }, 30_000);
  },
);
