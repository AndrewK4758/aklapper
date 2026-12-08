import { randomUUID } from 'node:crypto';

import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import { createDbPool } from '../src/index.ts';
import {
  ADMIN_TERMINAL_SEQUENCE_CASES,
  type AdminPrivilegeTestIds,
  buildAdminCleanupQueries,
  buildAdminFullCrudCases,
  buildAdminNoDeleteCases,
} from './admin-privilege-fixtures.ts';
import {
  assertAdminContactEmailDeliveryReadOnly,
  assertPublicDdlDenied,
  assertTablesFullyDenied,
  assertTablesReadOnly,
  expectSqlState,
  readRoleCatalogFlags,
} from './pg-privilege-helpers.ts';

const ownerDatabaseUrl = process.env['TEST_DATABASE_URL'] ?? process.env['DATABASE_URL'];
const portalDatabaseUrl = process.env['PORTAL_DATABASE_URL'];
const adminDatabaseUrl = process.env['ADMIN_DATABASE_URL'];

describe.skipIf(!ownerDatabaseUrl || !portalDatabaseUrl || !adminDatabaseUrl)(
  'PostgreSQL 19 least-privilege admin_app role, 23-table privilege matrix + rate_limit_buckets RLS',
  () => {
    let ownerPool: Pool;
    let adminPool: Pool;
    let portalPool: Pool;

    beforeAll(() => {
      ownerPool = createDbPool(ownerDatabaseUrl);
      adminPool = createDbPool(adminDatabaseUrl);
      portalPool = createDbPool(portalDatabaseUrl);
    });

    afterAll(async () => {
      await portalPool.end();
      await adminPool.end();
      await ownerPool.end();
    });

    it('enforces exact 23-table admin_app privilege matrix (+ rate_limit_buckets RLS), 4 sequences, dossier search_tsv trigger, WebAuthn flags, contact_email_deliveries metadata read-only + CASCADE, and DDL/drizzle denial', async () => {
      expect(
        (await adminPool.query<{ current_user: string }>('SELECT current_user')).rows[0]
          ?.current_user,
      ).toBe('admin_app');
      expect(await readRoleCatalogFlags(ownerPool, 'admin_app')).toEqual([
        {
          rolcanlogin: true,
          rolsuper: false,
          rolcreatedb: false,
          rolcreaterole: false,
          rolinherit: false,
          rolreplication: false,
          rolbypassrls: false,
        },
      ]);

      const suffix = `${Date.now()}`;
      const credId = `cred_admin_priv_${suffix}`;
      const dossierSlug = `admin-priv-dossier-${suffix}`;
      const ids: AdminPrivilegeTestIds = {
        userId: randomUUID(),
        sessUuid: randomUUID(),
        challengeUuid: randomUUID(),
        quotaRole: `admin_priv_role_${suffix}`,
        siteKey: `admin-priv-content-${suffix}`,
        profileSlug: `admin-priv-profile-${suffix}`,
        skillSlug: `admin-priv-skill-${suffix}`,
        creatorHandle: `admin_priv_creator_${suffix}`,
        analyticsSessId: `sess_admin_priv_${suffix}`,
        menuSlug: `admin-priv-menu-${suffix}`,
        presetSlug: `admin-priv-preset-${suffix}`,
        contactId: randomUUID(),
        sandboxRunId: randomUUID(),
      };

      await ownerPool.query(`INSERT INTO users (id, handle, role) VALUES ($1::uuid, $2, 'admin')`, [
        ids.userId,
        `admin_priv_user_${suffix}`,
      ]);
      await ownerPool.query(
        `INSERT INTO contact_submissions (id, name, phone, email, message, created_at)
         VALUES ($1::uuid, 'Grace Hopper', NULL, 'grace@example.com', 'Owner-seeded contact row for admin privilege check.', NOW())`,
        [ids.contactId],
      );
      await ownerPool.query(
        `INSERT INTO contact_email_deliveries (submission_id, status, delivery_mode, attempt_count, idempotency_key, draft_subject, draft_paragraphs_json)
         VALUES ($1::uuid, 'sending', 'ai', 1, $2, 'Thanks for reaching out', '["Draft paragraph body."]'::jsonb)`,
        [ids.contactId, `contact-thank-you/${ids.contactId}`],
      );
      await ownerPool.query(
        `INSERT INTO sandbox_runs (id, session_id, ip_hash, menu_slug, prompt, status, gate_verdict, is_golden, execution_mode)
         VALUES ($1::uuid, $2, 'abcdef0123456789abcdef01', 'cadence', 'Probe prompt', 'ready', 'pending', false, 'fast')`,
        [ids.sandboxRunId, `sandbox_admin_priv_${suffix}`],
      );

      try {
        // 1. SELECT-only tables (3): users, sandbox_turns, ask_turns.
        await assertTablesReadOnly(adminPool, [
          { table: 'users', column: 'id' },
          { table: 'sandbox_turns', column: 'id' },
          { table: 'ask_turns', column: 'attempt_id' },
        ]);

        // 2. SELECT/INSERT/UPDATE tables (9) deny DELETE with 42501, including nullable WebAuthn flags.
        await adminPool.query(
          `INSERT INTO webauthn_credentials (credential_id, user_id, public_key, counter, transports)
           VALUES ($1, $2::uuid, 'cHVibGljX2tleQ', 0, ARRAY['internal'])`,
          [credId, ids.userId],
        );
        expect(
          (
            await adminPool.query<{
              backup_eligible: boolean | null;
              backup_state: boolean | null;
            }>(
              `SELECT backup_eligible, backup_state FROM webauthn_credentials WHERE credential_id = $1`,
              [credId],
            )
          ).rows,
        ).toEqual([{ backup_eligible: null, backup_state: null }]);
        await adminPool.query(
          `UPDATE webauthn_credentials SET counter = 1, backup_eligible = true, backup_state = true WHERE credential_id = $1`,
          [credId],
        );
        expect(
          (
            await adminPool.query<{
              counter: number;
              backup_eligible: boolean | null;
              backup_state: boolean | null;
            }>(
              `SELECT counter, backup_eligible, backup_state FROM webauthn_credentials WHERE credential_id = $1`,
              [credId],
            )
          ).rows,
        ).toEqual([{ counter: 1, backup_eligible: true, backup_state: true }]);
        await expectSqlState(
          adminPool.query(`DELETE FROM webauthn_credentials WHERE credential_id = $1`, [credId]),
          '42501',
        );

        for (const [ins, upd, del] of buildAdminNoDeleteCases(ids)) {
          await adminPool.query(ins[0], [...ins[1]]);
          await adminPool.query(upd[0], [...upd[1]]);
          await expectSqlState(adminPool.query(del[0], [...del[1]]), '42501');
        }

        // 3. Full CRUD tables (8) + 3 terminal sequences + career_dossiers_refresh_search_tsv() trigger.
        await adminPool.query(
          `INSERT INTO totp_secrets (user_id, encrypted_secret, enabled, backup_codes_hash)
           VALUES ($1::uuid, 'v1.iv.tag.ct', true, ARRAY['hash-a', 'hash-b'])`,
          [ids.userId],
        );
        expect(
          (
            await adminPool.query<{ user_id: string }>(
              `UPDATE totp_secrets SET backup_codes_hash = array_remove(backup_codes_hash, $2::text)
               WHERE user_id = $1::uuid AND $2::text = ANY(backup_codes_hash) RETURNING user_id`,
              [ids.userId, 'hash-a'],
            )
          ).rows,
        ).toEqual([{ user_id: ids.userId }]);
        await adminPool.query(`DELETE FROM totp_secrets WHERE user_id = $1::uuid`, [ids.userId]);

        for (const [ins, upd, del] of buildAdminFullCrudCases(ids)) {
          await adminPool.query(ins[0], [...ins[1]]);
          await adminPool.query(upd[0], [...upd[1]]);
          await adminPool.query(del[0], [...del[1]]);
        }

        for (const [table, insertSql, updateCol, updateVal] of ADMIN_TERMINAL_SEQUENCE_CASES) {
          const rowId = (await adminPool.query<{ id: number }>(insertSql, [ids.profileSlug]))
            .rows[0]!.id;
          expect(rowId).toBeGreaterThan(0);
          await adminPool.query(
            `UPDATE "public"."${table}" SET "${updateCol}" = $1 WHERE id = $2`,
            [updateVal, rowId],
          );
          await adminPool.query(`DELETE FROM "public"."${table}" WHERE id = $1`, [rowId]);
        }

        const dossierInsert = await adminPool.query<{ tsv: string }>(
          `INSERT INTO career_dossiers (slug, kind, title, domain_label, role_title, timeframe, skills, summary_body, sections_json, publish_status, sort_order)
           VALUES ($1, 'project', 'Least Privilege Trigger Probe', 'Security', 'Architect', '2026', ARRAY['PostgreSQL'], 'Verifies trigger execution under admin_app.', '[]'::jsonb, 'draft', 99)
           RETURNING search_tsv::text AS tsv`,
          [dossierSlug],
        );
        expect(dossierInsert.rows[0]?.tsv).toContain('privileg');
        await adminPool.query(
          `UPDATE career_dossiers SET title = 'Updated Trigger Probe' WHERE slug = $1`,
          [dossierSlug],
        );
        await adminPool.query(`DELETE FROM career_dossiers WHERE slug = $1`, [dossierSlug]);

        // 4. contact_submissions (SELECT + DELETE) and contact_email_deliveries (metadata SELECT only + ON DELETE CASCADE).
        expect(
          (
            await adminPool.query<{ id: string }>(
              `SELECT id FROM contact_submissions WHERE id = $1::uuid`,
              [ids.contactId],
            )
          ).rows,
        ).toEqual([{ id: ids.contactId }]);
        await assertAdminContactEmailDeliveryReadOnly(adminPool, ids.contactId);
        await expectSqlState(
          adminPool.query(
            `INSERT INTO contact_submissions (name, email, message) VALUES ('Ada Lovelace', 'ada@example.com', 'Admin must not insert contact submissions.')`,
          ),
          '42501',
        );
        await expectSqlState(
          adminPool.query(`UPDATE contact_submissions SET name = 'Mutated' WHERE id = $1::uuid`, [
            ids.contactId,
          ]),
          '42501',
        );
        await adminPool.query(`DELETE FROM contact_submissions WHERE id = $1::uuid`, [
          ids.contactId,
        ]);
        const cascaded = await ownerPool.query<{ submission_id: string }>(
          `SELECT submission_id FROM contact_email_deliveries WHERE submission_id = $1::uuid`,
          [ids.contactId],
        );
        expect(cascaded.rows).toHaveLength(0);

        // 5. sandbox_runs: SELECT + UPDATE; deny INSERT + DELETE.
        expect(
          (
            await adminPool.query<{ id: string }>(
              `SELECT id FROM sandbox_runs WHERE id = $1::uuid`,
              [ids.sandboxRunId],
            )
          ).rows,
        ).toEqual([{ id: ids.sandboxRunId }]);
        await adminPool.query(
          `UPDATE sandbox_runs SET gate_verdict = 'approved' WHERE id = $1::uuid`,
          [ids.sandboxRunId],
        );
        await expectSqlState(adminPool.query(`INSERT INTO sandbox_runs DEFAULT VALUES`), '42501');
        await expectSqlState(
          adminPool.query(`DELETE FROM sandbox_runs WHERE id = $1::uuid`, [ids.sandboxRunId]),
          '42501',
        );

        // 6. analytics_events: SELECT + INSERT (analytics_events_id_seq); deny UPDATE + DELETE.
        const eventId = (
          await adminPool.query<{ id: number }>(
            `INSERT INTO analytics_events (session_id, type, name, path, metadata_json) VALUES ($1, 'client_error', 'admin_error', '/cms', '{}'::jsonb) RETURNING id`,
            [ids.analyticsSessId],
          )
        ).rows[0]?.id;
        expect(eventId).toBeGreaterThan(0);
        await expect(
          adminPool.query(`SELECT id FROM analytics_events WHERE session_id = $1`, [
            ids.analyticsSessId,
          ]),
        ).resolves.toBeDefined();
        await expectSqlState(
          adminPool.query(`UPDATE analytics_events SET path = '/ops' WHERE session_id = $1`, [
            ids.analyticsSessId,
          ]),
          '42501',
        );
        await expectSqlState(
          adminPool.query(`DELETE FROM analytics_events WHERE session_id = $1`, [
            ids.analyticsSessId,
          ]),
          '42501',
        );

        // 7. Excluded drizzle.__drizzle_migrations and public DDL fail with 42501; retired roadmap_milestones is dropped.
        await assertTablesFullyDenied(adminPool, [
          { schema: 'drizzle', table: '__drizzle_migrations', column: 'id' },
        ]);
        const droppedReg = await adminPool.query<{ oid: string | null }>(
          `SELECT to_regclass('public.roadmap_milestones') AS oid`,
        );
        expect(droppedReg.rows[0]?.oid).toBeNull();
        await assertPublicDdlDenied(adminPool, `admin_ddl_probe_${suffix}`, 'users', 'menu_items');
      } finally {
        for (const [sql, params] of buildAdminCleanupQueries(ids)) {
          await ownerPool.query(sql, [...params]);
        }
      }
    });

    it('grants admin_app full CRUD on rate_limit_buckets across all prefixes while keeping portal_app strictly RLS-confined', async () => {
      const tag = `admin_rls_${Date.now()}`;
      const authLoginKey = `auth:login:ip:${tag}`;
      const globalKey = `global:2026-11-27_${tag}`;
      const adminKey = `admin:analytics:user:${tag}`;
      const aiDayKey = `contact_email:ai_day:2026-11-28_${tag}`;
      const contactKey = `contact:ip:${tag}`;
      const analyticsKey = `analytics:ip:${tag}`;
      const contactEmailIpKey = `contact_email:ip:${tag}`;
      const contactEmailDayKey = `contact_email:day:2026-11-28_${tag}`;
      const allKeys = [
        authLoginKey,
        globalKey,
        adminKey,
        aiDayKey,
        contactKey,
        analyticsKey,
        contactEmailIpKey,
        contactEmailDayKey,
      ];

      try {
        for (const key of allKeys) {
          const upserted = await adminPool.query<{ scope_key: string; turns_used: number }>(
            `INSERT INTO rate_limit_buckets (scope_key, window_start, turns_used, tokens_used)
             VALUES ($1, NOW(), 1, 0)
             ON CONFLICT (scope_key) DO UPDATE SET turns_used = rate_limit_buckets.turns_used + 1
             RETURNING scope_key, turns_used`,
            [key],
          );
          expect(upserted.rows).toEqual([{ scope_key: key, turns_used: 1 }]);
        }

        const adminVisible = await adminPool.query<{ scope_key: string }>(
          `SELECT scope_key FROM rate_limit_buckets WHERE scope_key LIKE $1 ORDER BY scope_key`,
          [`%${tag}`],
        );
        expect(adminVisible.rows.map(row => row.scope_key)).toEqual(allKeys.toSorted());

        expect(
          (
            await adminPool.query<{ turns_used: number }>(
              `UPDATE rate_limit_buckets SET turns_used = 7 WHERE scope_key = $1 RETURNING turns_used`,
              [authLoginKey],
            )
          ).rows,
        ).toEqual([{ turns_used: 7 }]);

        const portalVisible = await portalPool.query<{ scope_key: string }>(
          `SELECT scope_key FROM rate_limit_buckets WHERE scope_key LIKE $1 ORDER BY scope_key`,
          [`%${tag}`],
        );
        expect(portalVisible.rows.map(row => row.scope_key)).toEqual(
          [analyticsKey, contactEmailDayKey, contactEmailIpKey, contactKey].toSorted(),
        );
        for (const hiddenKey of [authLoginKey, globalKey, adminKey, aiDayKey]) {
          await expectSqlState(
            portalPool.query(
              `INSERT INTO rate_limit_buckets (scope_key, window_start, turns_used, tokens_used) VALUES ($1, NOW(), 1, 0)`,
              [`${hiddenKey}_new`],
            ),
            '42501',
          );
          expect(
            (
              await portalPool.query(
                `UPDATE rate_limit_buckets SET turns_used = 999 WHERE scope_key = $1`,
                [hiddenKey],
              )
            ).rowCount,
          ).toBe(0);
        }

        const deleted = await adminPool.query<{ scope_key: string }>(
          `DELETE FROM rate_limit_buckets WHERE scope_key = ANY($1::text[]) RETURNING scope_key`,
          [allKeys],
        );
        expect(deleted.rows.map(row => row.scope_key).toSorted()).toEqual(allKeys.toSorted());
      } finally {
        await ownerPool.query(`DELETE FROM rate_limit_buckets WHERE scope_key = ANY($1::text[])`, [
          allKeys,
        ]);
      }
    });
  },
);
