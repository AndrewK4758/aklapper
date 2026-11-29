import { randomUUID } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import { getTableConfig } from 'drizzle-orm/pg-core';
import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import {
  contactEmailDeliveries,
  contactSubmissions,
  createDb,
  createDbPool,
  runMigrations,
} from '../src/index.ts';
import { ignoreAdminShutdownPoolError, withDatabaseName } from './pg-privilege-helpers.ts';

const ownerDatabaseUrl = process.env['TEST_DATABASE_URL'] ?? process.env['DATABASE_URL'];

async function indexExists(pool: Pool, indexName: string): Promise<boolean> {
  const res = await pool.query<{ exists: boolean }>(
    `SELECT EXISTS (
       SELECT 1 FROM pg_indexes
       WHERE schemaname = 'public' AND indexname = $1
     ) AS exists`,
    [indexName],
  );
  return res.rows[0]?.exists === true;
}

describe('0015_inbox_sse_cursor_indexes schema and migration invariants', () => {
  it('declares composite cursor btree indexes on contactSubmissions and contactEmailDeliveries', () => {
    const subIndexes = getTableConfig(contactSubmissions).indexes.map(i => i.config.name);
    const delIndexes = getTableConfig(contactEmailDeliveries).indexes.map(i => i.config.name);
    expect(subIndexes).toContain('contact_submissions_created_at_id_idx');
    expect(delIndexes).toContain('contact_email_deliveries_updated_at_submission_id_idx');
  });
});

describe.skipIf(!ownerDatabaseUrl)(
  'PostgreSQL 19 migration 0015_inbox_sse_cursor_indexes apply -> rollback -> reapply',
  () => {
    const dbName = `aklapper_m0015_${randomUUID().replace(/-/g, '').slice(0, 12)}`;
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

    it('creates both cursor indexes, drops them cleanly on rollback, and reapplies idempotently', async () => {
      await runMigrations(createDb(testPool));
      expect(await indexExists(testPool, 'contact_submissions_created_at_id_idx')).toBe(true);
      expect(
        await indexExists(testPool, 'contact_email_deliveries_updated_at_submission_id_idx'),
      ).toBe(true);

      const drizzleDir = resolve(import.meta.dirname, '../drizzle');
      const downSql = readFileSync(
        resolve(drizzleDir, '0015_inbox_sse_cursor_indexes.down.sql'),
        'utf8',
      );
      const upSql = readFileSync(resolve(drizzleDir, '0015_inbox_sse_cursor_indexes.sql'), 'utf8');

      for (const stmt of downSql.split('--> statement-breakpoint')) {
        const trimmed = stmt.trim();
        if (trimmed) await testPool.query(trimmed);
      }
      expect(await indexExists(testPool, 'contact_submissions_created_at_id_idx')).toBe(false);
      expect(
        await indexExists(testPool, 'contact_email_deliveries_updated_at_submission_id_idx'),
      ).toBe(false);

      // Reapply idempotently.
      for (const stmt of upSql.split('--> statement-breakpoint')) {
        const trimmed = stmt.trim();
        if (trimmed) await testPool.query(trimmed);
      }
      expect(await indexExists(testPool, 'contact_submissions_created_at_id_idx')).toBe(true);
      expect(
        await indexExists(testPool, 'contact_email_deliveries_updated_at_submission_id_idx'),
      ).toBe(true);
    }, 30_000);
  },
);
