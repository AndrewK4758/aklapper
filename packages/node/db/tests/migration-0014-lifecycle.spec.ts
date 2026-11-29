import { randomUUID } from 'node:crypto';
import { readdirSync, readFileSync, rmSync } from 'node:fs';
import { resolve } from 'node:path';

import { getTableConfig } from 'drizzle-orm/pg-core';
import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import { contactEmailDeliveries, createDb, createDbPool, runMigrations } from '../src/index.ts';
import {
  assertAdminContactEmailDeliveryReadOnly,
  assertPortalContactEmailDeliveryBounds,
  createDrizzleSubsetDir,
  expectSqlState,
  ignoreAdminShutdownPoolError,
  withDatabaseName,
} from './pg-privilege-helpers.ts';

const ownerDatabaseUrl = process.env['TEST_DATABASE_URL'] ?? process.env['DATABASE_URL'];
const portalDatabaseUrl = process.env['PORTAL_DATABASE_URL'];
const adminDatabaseUrl = process.env['ADMIN_DATABASE_URL'];

async function columnNames(pool: Pool, tableName: string): Promise<string[]> {
  const res = await pool.query<{ column_name: string }>(
    `SELECT column_name
     FROM information_schema.columns
     WHERE table_schema = 'public' AND table_name = $1
     ORDER BY column_name`,
    [tableName],
  );
  return res.rows.map(r => r.column_name);
}

async function indexExists(pool: Pool, regclassName: string): Promise<boolean> {
  const res = await pool.query<{ oid: string | null }>(`SELECT to_regclass($1)::text AS oid`, [
    regclassName,
  ]);
  return res.rows[0]?.oid !== null;
}

describe('0014_contact_owner_notifications Drizzle schema and SQL migration invariants', () => {
  it('defines ownerNotify* columns, journal entry 14, additive expand SQL, and idempotent rollback SQL', () => {
    expect(contactEmailDeliveries.ownerNotifyStatus.name).toBe('owner_notify_status');
    expect(contactEmailDeliveries.ownerNotifyAttemptCount.name).toBe('owner_notify_attempt_count');
    expect(contactEmailDeliveries.ownerNotifyProviderMessageId.name).toBe(
      'owner_notify_provider_message_id',
    );
    expect(contactEmailDeliveries.ownerNotifyLastErrorCode.name).toBe(
      'owner_notify_last_error_code',
    );
    expect(contactEmailDeliveries.ownerNotifyLeaseExpiresAt.name).toBe(
      'owner_notify_lease_expires_at',
    );
    expect(contactEmailDeliveries.ownerNotifySentAt.name).toBe('owner_notify_sent_at');

    const config = getTableConfig(contactEmailDeliveries);
    expect(config.indexes.map(idx => idx.config.name)).toContain(
      'contact_email_deliveries_owner_status_lease_idx',
    );
    expect(config.checks.map(chk => chk.name)).toEqual(
      expect.arrayContaining([
        'contact_email_deliveries_owner_notify_status_check',
        'contact_email_deliveries_owner_notify_attempt_count_check',
      ]),
    );

    const drizzleDir = resolve(import.meta.dirname, '../drizzle');
    const journal = JSON.parse(readFileSync(resolve(drizzleDir, 'meta/_journal.json'), 'utf8')) as {
      entries: Array<{ idx: number; when: number; tag: string }>;
    };
    const entry13 = journal.entries.find(e => e.idx === 13);
    const entry14 = journal.entries.find(e => e.idx === 14);
    expect(entry14?.tag).toBe('0014_contact_owner_notifications');
    expect(entry14?.when ?? 0).toBeGreaterThan(entry13?.when ?? 0);

    const files = readdirSync(drizzleDir);
    expect(files).toContain('0014_contact_owner_notifications.sql');
    expect(files).toContain('0014_contact_owner_notifications.down.sql');

    const upSql = readFileSync(resolve(drizzleDir, '0014_contact_owner_notifications.sql'), 'utf8');
    const downSql = readFileSync(
      resolve(drizzleDir, '0014_contact_owner_notifications.down.sql'),
      'utf8',
    );
    expect(upSql).toContain('ADD COLUMN IF NOT EXISTS "owner_notify_status"');
    expect(upSql).toContain(
      'CREATE INDEX IF NOT EXISTS "contact_email_deliveries_owner_status_lease_idx"',
    );
    expect(upSql).not.toMatch(/\bDROP\s+(?:TABLE|COLUMN|POLICY|ROLE)\b/i);
    expect(upSql).not.toMatch(/\bCONCURRENTLY\b/i);
    expect(upSql).not.toContain('draft_subject');
    expect(upSql).not.toContain('draft_paragraphs_json');

    expect(downSql).toContain("to_regclass('public.contact_email_deliveries') IS NOT NULL");
    expect(downSql).toContain('DROP COLUMN IF EXISTS "owner_notify_status"');
    expect(downSql).toContain(
      'DROP INDEX IF EXISTS "public"."contact_email_deliveries_owner_status_lease_idx"',
    );
  });
});

describe.skipIf(!ownerDatabaseUrl || !portalDatabaseUrl || !adminDatabaseUrl)(
  'PostgreSQL 19 migration 0014_contact_owner_notifications apply -> double-rollback -> reapply lifecycle',
  () => {
    let ownerPool: Pool;

    beforeAll(() => {
      ownerPool = createDbPool(ownerDatabaseUrl);
    });

    afterAll(async () => {
      await ownerPool.end();
    });

    it('applies 0014 from 0013 baseline, enforces CHECK & least-privilege 42501 grants, survives double rollback, and reapplies cleanly', async () => {
      const drizzleDir = resolve(import.meta.dirname, '../drizzle');
      const up0014 = readFileSync(
        resolve(drizzleDir, '0014_contact_owner_notifications.sql'),
        'utf8',
      );
      const down0014 = readFileSync(
        resolve(drizzleDir, '0014_contact_owner_notifications.down.sql'),
        'utf8',
      );

      const tempThrough0013Dir = createDrizzleSubsetDir(drizzleDir, 13, 'aklapper-pre0014-');
      const tempThrough0014Dir = createDrizzleSubsetDir(drizzleDir, 14, 'aklapper-through0014-');
      const isolatedDbName = `migration_0014_verify_${Date.now()}`;
      let isoOwnerPool: Pool | null = null;
      let isoPortalPool: Pool | null = null;
      let isoAdminPool: Pool | null = null;

      await ownerPool.query(`CREATE DATABASE "${isolatedDbName}"`);

      try {
        isoOwnerPool = createDbPool(withDatabaseName(ownerDatabaseUrl!, isolatedDbName));
        isoPortalPool = createDbPool(withDatabaseName(portalDatabaseUrl!, isolatedDbName));
        isoAdminPool = createDbPool(withDatabaseName(adminDatabaseUrl!, isolatedDbName));
        ignoreAdminShutdownPoolError(isoOwnerPool);
        ignoreAdminShutdownPoolError(isoPortalPool);
        ignoreAdminShutdownPoolError(isoAdminPool);

        const isoDb = createDb(isoOwnerPool);

        // 1. Migrate through 0013 baseline.
        await runMigrations(isoDb, tempThrough0013Dir);
        const preCols = await columnNames(isoOwnerPool, 'contact_email_deliveries');
        expect(preCols).not.toContain('owner_notify_status');

        // 2. Apply 0014 via Drizzle migrator + verify idempotent SQL re-execution.
        await runMigrations(isoDb, tempThrough0014Dir);
        await isoOwnerPool.query(up0014);

        const expectedOwnerCols = [
          'owner_notify_attempt_count',
          'owner_notify_last_error_code',
          'owner_notify_lease_expires_at',
          'owner_notify_provider_message_id',
          'owner_notify_sent_at',
          'owner_notify_status',
        ];
        expect(await columnNames(isoOwnerPool, 'contact_email_deliveries')).toEqual(
          expect.arrayContaining(expectedOwnerCols),
        );
        expect(
          await indexExists(isoOwnerPool, 'public.contact_email_deliveries_owner_status_lease_idx'),
        ).toBe(true);

        // 3. Seed submission & delivery row and verify CHECK + least-privilege grants.
        const submissionId = randomUUID();
        await isoPortalPool.query(
          `INSERT INTO contact_submissions (id, name, email, message, created_at)
           VALUES ($1::uuid, 'Grace Hopper', 'grace@example.com', 'Testing owner notify grants.', NOW())`,
          [submissionId],
        );
        await isoPortalPool.query(
          `INSERT INTO contact_email_deliveries (submission_id, status, delivery_mode, idempotency_key)
           VALUES ($1::uuid, 'pending', 'pending', $2)`,
          [submissionId, `contact-thank-you/${submissionId}`],
        );

        // Existing 0013 bounds remain intact.
        await isoOwnerPool.query(
          `UPDATE contact_email_deliveries SET status = 'pending', last_error_code = NULL WHERE submission_id = $1::uuid`,
          [submissionId],
        );
        await assertPortalContactEmailDeliveryBounds(isoPortalPool, submissionId);
        await assertAdminContactEmailDeliveryReadOnly(isoAdminPool, submissionId);

        // portal_app can select owner_notify_* and update owner_notify_status/last_error_code only.
        const portalOwnerRow = await isoPortalPool.query<{
          owner_notify_status: string;
          owner_notify_attempt_count: number;
        }>(
          `SELECT owner_notify_status, owner_notify_attempt_count, owner_notify_provider_message_id,
                  owner_notify_last_error_code, owner_notify_lease_expires_at, owner_notify_sent_at
           FROM contact_email_deliveries WHERE submission_id = $1::uuid`,
          [submissionId],
        );
        expect(portalOwnerRow.rows).toMatchObject([
          { owner_notify_status: 'pending', owner_notify_attempt_count: 0 },
        ]);

        await isoPortalPool.query(
          `UPDATE contact_email_deliveries
           SET owner_notify_status = 'failed', owner_notify_last_error_code = 'enqueue_failed', updated_at = NOW()
           WHERE submission_id = $1::uuid`,
          [submissionId],
        );
        await expectSqlState(
          isoPortalPool.query(
            `UPDATE contact_email_deliveries SET owner_notify_attempt_count = 9 WHERE submission_id = $1::uuid`,
            [submissionId],
          ),
          '42501',
        );
        await expectSqlState(
          isoPortalPool.query(
            `INSERT INTO rate_limit_buckets (scope_key, window_start, turns_used, tokens_used)
             VALUES ('contact_email:owner_day:2026-11-29', NOW(), 1, 0)`,
          ),
          '42501',
        );

        // admin_app can select owner_notify_* and is denied on mutations.
        const adminOwnerRow = await isoAdminPool.query<{ owner_notify_status: string }>(
          `SELECT owner_notify_status, owner_notify_attempt_count, owner_notify_provider_message_id,
                  owner_notify_last_error_code, owner_notify_lease_expires_at, owner_notify_sent_at
           FROM contact_email_deliveries WHERE submission_id = $1::uuid`,
          [submissionId],
        );
        expect(adminOwnerRow.rows).toMatchObject([{ owner_notify_status: 'failed' }]);
        await expectSqlState(
          isoAdminPool.query(
            `UPDATE contact_email_deliveries SET owner_notify_status = 'sent' WHERE submission_id = $1::uuid`,
            [submissionId],
          ),
          '42501',
        );

        // CHECK constraints (23514).
        await expectSqlState(
          isoOwnerPool.query(
            `UPDATE contact_email_deliveries SET owner_notify_status = 'bogus' WHERE submission_id = $1::uuid`,
            [submissionId],
          ),
          '23514',
        );
        await expectSqlState(
          isoOwnerPool.query(
            `UPDATE contact_email_deliveries SET owner_notify_attempt_count = -1 WHERE submission_id = $1::uuid`,
            [submissionId],
          ),
          '23514',
        );

        // 4. Double rollback succeeds cleanly and preserves 0013 table + grants.
        await isoOwnerPool.query(down0014);
        await isoOwnerPool.query(down0014);
        const downCols = await columnNames(isoOwnerPool, 'contact_email_deliveries');
        for (const col of expectedOwnerCols) {
          expect(downCols).not.toContain(col);
        }
        expect(
          await indexExists(isoOwnerPool, 'public.contact_email_deliveries_owner_status_lease_idx'),
        ).toBe(false);
        await isoOwnerPool.query(
          `UPDATE contact_email_deliveries SET status = 'pending', last_error_code = NULL WHERE submission_id = $1::uuid`,
          [submissionId],
        );
        await assertPortalContactEmailDeliveryBounds(isoPortalPool, submissionId);
        await assertAdminContactEmailDeliveryReadOnly(isoAdminPool, submissionId);

        // 5. Reapply 0014 restores all columns, index, and least-privilege grants.
        await isoOwnerPool.query(up0014);
        expect(await columnNames(isoOwnerPool, 'contact_email_deliveries')).toEqual(
          expect.arrayContaining(expectedOwnerCols),
        );
        expect(
          await indexExists(isoOwnerPool, 'public.contact_email_deliveries_owner_status_lease_idx'),
        ).toBe(true);
        const reappliedRow = await isoAdminPool.query<{ owner_notify_status: string }>(
          `SELECT owner_notify_status FROM contact_email_deliveries WHERE submission_id = $1::uuid`,
          [submissionId],
        );
        expect(reappliedRow.rows).toEqual([{ owner_notify_status: 'pending' }]);
      } finally {
        if (isoAdminPool) await isoAdminPool.end();
        if (isoPortalPool) await isoPortalPool.end();
        if (isoOwnerPool) await isoOwnerPool.end();
        await ownerPool.query(`DROP DATABASE IF EXISTS "${isolatedDbName}" WITH (FORCE)`);
        rmSync(tempThrough0013Dir, { recursive: true, force: true });
        rmSync(tempThrough0014Dir, { recursive: true, force: true });
      }
    });
  },
);
