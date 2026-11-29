import { randomUUID } from 'node:crypto';
import { readdirSync, readFileSync, rmSync } from 'node:fs';
import { resolve } from 'node:path';

import { getTableConfig } from 'drizzle-orm/pg-core';
import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import { contactEmailDeliveries, createDb, createDbPool, runMigrations } from '../src/index.ts';
import { contactEmailDeliveries as schemaContactEmailDeliveries } from '../src/schema.ts';
import {
  assertAdminContactEmailDeliveryReadOnly,
  assertPortalContactEmailDeliveryBounds,
  createDrizzleSubsetDir,
  expectSqlState,
  ignoreAdminShutdownPoolError,
  readRateLimitBucketsRlsState,
  withDatabaseName,
} from './pg-privilege-helpers.ts';

const ownerDatabaseUrl = process.env['TEST_DATABASE_URL'] ?? process.env['DATABASE_URL'];
const portalDatabaseUrl = process.env['PORTAL_DATABASE_URL'];
const adminDatabaseUrl = process.env['ADMIN_DATABASE_URL'];

const EXPECTED_POLICIES = [
  'rate_limit_buckets_admin_all',
  'rate_limit_buckets_portal_insert',
  'rate_limit_buckets_portal_select',
  'rate_limit_buckets_portal_update',
];

async function tableExists(pool: Pool, regclassName: string): Promise<boolean> {
  const res = await pool.query<{ oid: string | null }>(`SELECT to_regclass($1)::text AS oid`, [
    regclassName,
  ]);
  return res.rows[0]?.oid !== null;
}

describe('0013_contact_email_deliveries Drizzle schema and SQL migration invariants', () => {
  it('defines contactEmailDeliveries schema, journal entry 13, additive expand SQL, and idempotent rollback SQL', () => {
    expect(contactEmailDeliveries).toBe(schemaContactEmailDeliveries);
    expect(contactEmailDeliveries.submissionId.name).toBe('submission_id');
    expect(contactEmailDeliveries.status.name).toBe('status');
    expect(contactEmailDeliveries.deliveryMode.name).toBe('delivery_mode');
    expect(contactEmailDeliveries.attemptCount.name).toBe('attempt_count');
    expect(contactEmailDeliveries.idempotencyKey.name).toBe('idempotency_key');
    expect(contactEmailDeliveries.providerMessageId.name).toBe('provider_message_id');
    expect(contactEmailDeliveries.lastErrorCode.name).toBe('last_error_code');
    expect(contactEmailDeliveries.draftSubject.name).toBe('draft_subject');
    expect(contactEmailDeliveries.draftParagraphsJson.name).toBe('draft_paragraphs_json');
    expect(contactEmailDeliveries.leaseExpiresAt.name).toBe('lease_expires_at');
    expect(contactEmailDeliveries.sentAt.name).toBe('sent_at');
    expect(contactEmailDeliveries.createdAt.name).toBe('created_at');
    expect(contactEmailDeliveries.updatedAt.name).toBe('updated_at');

    const config = getTableConfig(contactEmailDeliveries);
    expect(config.name).toBe('contact_email_deliveries');
    expect(config.foreignKeys.map(fk => ({ name: fk.getName(), onDelete: fk.onDelete }))).toEqual([
      { name: 'contact_email_deliveries_submission_id_fk', onDelete: 'cascade' },
    ]);
    expect(config.indexes.map(idx => idx.config.name)).toContain(
      'contact_email_deliveries_status_lease_idx',
    );
    expect(config.checks.map(chk => chk.name)).toEqual(
      expect.arrayContaining([
        'contact_email_deliveries_attempt_count_check',
        'contact_email_deliveries_delivery_mode_check',
        'contact_email_deliveries_draft_paragraphs_length_check',
        'contact_email_deliveries_draft_subject_length_check',
        'contact_email_deliveries_status_check',
      ]),
    );

    const drizzleDir = resolve(import.meta.dirname, '../drizzle');
    const journal = JSON.parse(readFileSync(resolve(drizzleDir, 'meta/_journal.json'), 'utf8')) as {
      entries: Array<{ idx: number; when: number; tag: string }>;
    };
    const entry12 = journal.entries.find(e => e.idx === 12);
    const entry13 = journal.entries.find(e => e.idx === 13);
    expect(entry13?.tag).toBe('0013_contact_email_deliveries');
    expect(entry13?.when ?? 0).toBeGreaterThan(entry12?.when ?? 0);

    const files = readdirSync(drizzleDir);
    expect(files).toContain('0013_contact_email_deliveries.sql');
    expect(files).toContain('0013_contact_email_deliveries.down.sql');

    const upSql = readFileSync(resolve(drizzleDir, '0013_contact_email_deliveries.sql'), 'utf8');
    const downSql = readFileSync(
      resolve(drizzleDir, '0013_contact_email_deliveries.down.sql'),
      'utf8',
    );
    expect(upSql).toContain('CREATE TABLE IF NOT EXISTS "public"."contact_email_deliveries"');
    expect(upSql).toContain(
      'CREATE INDEX IF NOT EXISTS "contact_email_deliveries_status_lease_idx"',
    );
    expect(upSql).toContain(
      'GRANT INSERT ON TABLE "public"."contact_email_deliveries" TO "portal_app"',
    );
    expect(upSql).not.toMatch(/\bDROP\s+(?:TABLE|COLUMN|POLICY|ROLE)\b/i);
    expect(upSql).not.toMatch(/\bFORCE\s+ROW\s+LEVEL\s+SECURITY\b/i);
    expect(upSql).not.toMatch(/\bPASSWORD\b/i);
    expect(upSql).not.toMatch(/\bCONCURRENTLY\b/i);
    expect(upSql).not.toContain('contact_email:ai_day');

    expect(downSql).toContain("to_regclass('public.contact_email_deliveries') IS NOT NULL");
    expect(downSql).toContain('DROP TABLE IF EXISTS "public"."contact_email_deliveries"');
    expect(downSql).not.toMatch(/\bDISABLE\s+ROW\s+LEVEL\s+SECURITY\b/i);
    expect(downSql).not.toMatch(/\bDROP\s+ROLE\b/i);
    expect(downSql).not.toContain('rate_limit_buckets_admin_all');
  });
});

describe.skipIf(!ownerDatabaseUrl || !portalDatabaseUrl || !adminDatabaseUrl)(
  'PostgreSQL 19 migration 0013_contact_email_deliveries apply -> double-rollback -> reapply lifecycle',
  () => {
    let ownerPool: Pool;

    beforeAll(() => {
      ownerPool = createDbPool(ownerDatabaseUrl);
    });

    afterAll(async () => {
      await ownerPool.end();
    });

    it('applies 0013 from 0012 baseline, enforces CHECK/CASCADE/RBAC/RLS bounds, survives double rollback without 42P01, and reapplies cleanly', async () => {
      const drizzleDir = resolve(import.meta.dirname, '../drizzle');
      const up0013 = readFileSync(resolve(drizzleDir, '0013_contact_email_deliveries.sql'), 'utf8');
      const down0013 = readFileSync(
        resolve(drizzleDir, '0013_contact_email_deliveries.down.sql'),
        'utf8',
      );

      const tempPre0013Dir = createDrizzleSubsetDir(drizzleDir, 12, 'aklapper-pre0013-');
      const tempThrough0013Dir = createDrizzleSubsetDir(drizzleDir, 13, 'aklapper-through0013-');
      const isolatedDbName = `migration_0013_verify_${Date.now()}`;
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

        // 1. Pre-0013 baseline (0000..0012): no delivery table and portal_app cannot touch contact_email:* buckets.
        await runMigrations(isoDb, tempPre0013Dir);
        expect(await tableExists(isoOwnerPool, 'public.contact_email_deliveries')).toBe(false);
        for (const key of [
          'contact_email:ip:pre0013',
          'contact_email:rcpt:pre0013',
          'contact_email:day:2026-11-28',
        ]) {
          await expectSqlState(
            isoPortalPool.query(
              `INSERT INTO rate_limit_buckets (scope_key, window_start, turns_used, tokens_used) VALUES ($1, NOW(), 1, 0)`,
              [key],
            ),
            '42501',
          );
        }

        // 2. Apply 0013 via Drizzle migrator + verify idempotent SQL re-execution.
        await runMigrations(isoDb, tempThrough0013Dir);
        await isoOwnerPool.query(up0013);
        expect(await tableExists(isoOwnerPool, 'public.contact_email_deliveries')).toBe(true);
        expect(
          await tableExists(isoOwnerPool, 'public.contact_email_deliveries_status_lease_idx'),
        ).toBe(true);
        expect(await readRateLimitBucketsRlsState(isoOwnerPool)).toEqual({
          rlsEnabled: true,
          rlsForced: false,
          policies: EXPECTED_POLICIES,
        });

        // 3. Verify portal_app & admin_app column-scoped grants, CHECK constraints, and ON DELETE CASCADE.
        const submissionId = randomUUID();
        await isoPortalPool.query(
          `INSERT INTO contact_submissions (id, name, email, message, created_at)
           VALUES ($1::uuid, 'Grace Hopper', 'grace@example.com', 'Testing thank-you email delivery table boundaries.', NOW())`,
          [submissionId],
        );
        await expectSqlState(
          isoPortalPool.query(`SELECT id FROM contact_submissions LIMIT 1`),
          '42501',
        );
        await expectSqlState(
          isoPortalPool.query(`SELECT attempt_id FROM ask_turns LIMIT 1`),
          '42501',
        );
        await isoPortalPool.query(
          `INSERT INTO contact_email_deliveries (submission_id, status, delivery_mode, idempotency_key)
           VALUES ($1::uuid, 'pending', 'pending', $2)`,
          [submissionId, `contact-thank-you/${submissionId}`],
        );
        await isoOwnerPool.query(
          `UPDATE contact_email_deliveries
           SET draft_subject = 'Thanks for reaching out',
               draft_paragraphs_json = '["Thank you for your inquiry."]'::jsonb
           WHERE submission_id = $1::uuid`,
          [submissionId],
        );
        await assertPortalContactEmailDeliveryBounds(isoPortalPool, submissionId);
        await assertAdminContactEmailDeliveryReadOnly(isoAdminPool, submissionId);

        // CHECK constraint enforcement (23514).
        await expectSqlState(
          isoOwnerPool.query(
            `UPDATE contact_email_deliveries SET status = 'bogus' WHERE submission_id = $1::uuid`,
            [submissionId],
          ),
          '23514',
        );
        await expectSqlState(
          isoOwnerPool.query(
            `UPDATE contact_email_deliveries SET delivery_mode = 'bogus' WHERE submission_id = $1::uuid`,
            [submissionId],
          ),
          '23514',
        );
        await expectSqlState(
          isoOwnerPool.query(
            `UPDATE contact_email_deliveries SET attempt_count = -1 WHERE submission_id = $1::uuid`,
            [submissionId],
          ),
          '23514',
        );
        await expectSqlState(
          isoOwnerPool.query(
            `UPDATE contact_email_deliveries SET draft_subject = $2 WHERE submission_id = $1::uuid`,
            [submissionId, 's'.repeat(121)],
          ),
          '23514',
        );
        await expectSqlState(
          isoOwnerPool.query(
            `UPDATE contact_email_deliveries SET draft_paragraphs_json = $2::jsonb WHERE submission_id = $1::uuid`,
            [submissionId, JSON.stringify(['p'.repeat(1401)])],
          ),
          '23514',
        );

        // admin_app DELETE on contact_submissions cascades cleanly to contact_email_deliveries.
        await isoAdminPool.query(`DELETE FROM contact_submissions WHERE id = $1::uuid`, [
          submissionId,
        ]);
        const remainingDeliveries = await isoOwnerPool.query<{ submission_id: string }>(
          `SELECT submission_id FROM contact_email_deliveries WHERE submission_id = $1::uuid`,
          [submissionId],
        );
        expect(remainingDeliveries.rows).toHaveLength(0);

        // 4. Narrow RLS allows contact_email:{ip,rcpt,day}:* and denies ai_day, auth, global, and wildcard-like probes.
        const allowedKeys = [
          'contact_email:ip:abc123',
          'contact_email:rcpt:def456',
          'contact_email:day:2026-11-28',
        ];
        const deniedKeys = [
          'contact_email:ai_day:2026-11-28',
          'auth:login:probe0013',
          'global:2026-11-28',
          'contactXemail:ip:wildcard_probe',
        ];
        await isoOwnerPool.query(
          `INSERT INTO rate_limit_buckets (scope_key, window_start, turns_used, tokens_used)
           SELECT unnest($1::text[]), NOW(), 1, 0`,
          [deniedKeys],
        );
        for (const key of allowedKeys) {
          const res = await isoPortalPool.query<{ scope_key: string; turns_used: number }>(
            `INSERT INTO rate_limit_buckets (scope_key, window_start, turns_used, tokens_used)
             VALUES ($1, NOW(), 1, 0)
             ON CONFLICT (scope_key) DO UPDATE SET turns_used = rate_limit_buckets.turns_used + 1
             RETURNING scope_key, turns_used`,
            [key],
          );
          expect(res.rows).toEqual([{ scope_key: key, turns_used: 1 }]);
        }
        for (const key of deniedKeys) {
          await expectSqlState(
            isoPortalPool.query(
              `INSERT INTO rate_limit_buckets (scope_key, window_start, turns_used, tokens_used)
               VALUES ($1, NOW(), 1, 0)`,
              [`${key}:new`],
            ),
            '42501',
          );
          expect(
            (
              await isoPortalPool.query(
                `UPDATE rate_limit_buckets SET turns_used = 99 WHERE scope_key = $1`,
                [key],
              )
            ).rowCount,
          ).toBe(0);
        }
        const visibleKeys = await isoPortalPool.query<{ scope_key: string }>(
          `SELECT scope_key FROM rate_limit_buckets ORDER BY scope_key`,
        );
        expect(visibleKeys.rows.map(r => r.scope_key)).toEqual(allowedKeys.toSorted());

        // 5. Double rollback (down0013 twice consecutively) succeeds without 42P01 and restores exact 0011 RLS.
        await isoOwnerPool.query(down0013);
        await isoOwnerPool.query(down0013);
        expect(await tableExists(isoOwnerPool, 'public.contact_email_deliveries')).toBe(false);
        expect(await readRateLimitBucketsRlsState(isoOwnerPool)).toEqual({
          rlsEnabled: true,
          rlsForced: false,
          policies: EXPECTED_POLICIES,
        });
        for (const key of [
          'contact_email:ip:post_down',
          'contact_email:rcpt:post_down',
          'contact_email:day:2026-11-29',
        ]) {
          await expectSqlState(
            isoPortalPool.query(
              `INSERT INTO rate_limit_buckets (scope_key, window_start, turns_used, tokens_used) VALUES ($1, NOW(), 1, 0)`,
              [key],
            ),
            '42501',
          );
        }
        await expect(
          isoPortalPool.query(
            `INSERT INTO rate_limit_buckets (scope_key, window_start, turns_used, tokens_used)
             VALUES ('contact:ip:post_down_0013', NOW(), 1, 0) RETURNING scope_key`,
          ),
        ).resolves.toBeDefined();

        // 6. Reapply 0013 cleanly and verify table, index, grants, and narrowed RLS restore completely.
        await isoOwnerPool.query(up0013);
        expect(await tableExists(isoOwnerPool, 'public.contact_email_deliveries')).toBe(true);
        expect(
          await tableExists(isoOwnerPool, 'public.contact_email_deliveries_status_lease_idx'),
        ).toBe(true);
        const reappliedSubmissionId = randomUUID();
        await isoPortalPool.query(
          `INSERT INTO contact_submissions (id, name, email, message, created_at)
           VALUES ($1::uuid, 'Ada Lovelace', 'ada@example.com', 'Confirming 0013 reapply restores full delivery workflow.', NOW())`,
          [reappliedSubmissionId],
        );
        await isoPortalPool.query(
          `INSERT INTO contact_email_deliveries (submission_id, status, delivery_mode, idempotency_key)
           VALUES ($1::uuid, 'pending', 'pending', $2)`,
          [reappliedSubmissionId, `contact-thank-you/${reappliedSubmissionId}`],
        );
        await assertPortalContactEmailDeliveryBounds(isoPortalPool, reappliedSubmissionId);
        await assertAdminContactEmailDeliveryReadOnly(isoAdminPool, reappliedSubmissionId);
        await expect(
          isoPortalPool.query(
            `INSERT INTO rate_limit_buckets (scope_key, window_start, turns_used, tokens_used)
             VALUES ('contact_email:day:2026-11-30', NOW(), 1, 0) RETURNING scope_key`,
          ),
        ).resolves.toBeDefined();
      } finally {
        if (isoAdminPool) await isoAdminPool.end();
        if (isoPortalPool) await isoPortalPool.end();
        if (isoOwnerPool) await isoOwnerPool.end();
        await ownerPool.query(`DROP DATABASE IF EXISTS "${isolatedDbName}" WITH (FORCE)`);
        rmSync(tempPre0013Dir, { recursive: true, force: true });
        rmSync(tempThrough0013Dir, { recursive: true, force: true });
      }
    });
  },
);
