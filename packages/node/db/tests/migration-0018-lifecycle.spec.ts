import { readFileSync, rmSync } from 'node:fs';
import { resolve } from 'node:path';

import type { Pool } from 'pg';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import { createDb, createDbPool, runMigrations } from '../src/index.ts';
import {
  createDrizzleSubsetDir,
  ignoreAdminShutdownPoolError,
  withDatabaseName,
} from './pg-privilege-helpers.ts';

const ownerDatabaseUrl = process.env['TEST_DATABASE_URL'] ?? process.env['DATABASE_URL'];
const drizzleDir = resolve(import.meta.dirname, '../drizzle');
const DML_PRIVILEGES = ['SELECT', 'INSERT', 'UPDATE', 'DELETE'] as const;

async function runSqlFile(pool: Pool, fileName: string): Promise<void> {
  const sqlText = readFileSync(resolve(drizzleDir, fileName), 'utf8');
  for (const stmt of sqlText.split('--> statement-breakpoint')) {
    const trimmed = stmt.trim();
    if (trimmed) {
      await pool.query(trimmed);
    }
  }
}

describe.skipIf(!ownerDatabaseUrl)(
  'PostgreSQL 19 migration 0018_drop_roadmap_milestones_and_maintenance_rows apply -> rollback -> reapply',
  () => {
    let ownerPool: Pool;

    beforeAll(() => {
      ownerPool = createDbPool(ownerDatabaseUrl);
    });

    afterAll(async () => {
      await ownerPool.end();
    });

    it('drops roadmap_milestones and dormant rows idempotently, preserves RBAC deny on double rollback, and reapplies cleanly', async () => {
      const tempPre0018Dir = createDrizzleSubsetDir(drizzleDir, 17, 'aklapper-pre0018-');
      const isolatedDbName = `migration_0018_verify_${Date.now()}`;
      let isoPool: Pool | null = null;

      await ownerPool.query(`CREATE DATABASE "${isolatedDbName}"`);

      try {
        isoPool = createDbPool(withDatabaseName(ownerDatabaseUrl!, isolatedDbName));
        ignoreAdminShutdownPoolError(isoPool);
        const isoDb = createDb(isoPool);

        // 1. Migrate isolated database through 0017 and seed pre-contraction data + active controls.
        await runMigrations(isoDb, tempPre0018Dir);
        const regPre = await isoPool.query<{ oid: string | null }>(
          `SELECT to_regclass('public.roadmap_milestones') AS oid`,
        );
        expect(regPre.rows[0]?.oid).toBeTruthy();

        await isoPool.query(`
          INSERT INTO roadmap_milestones (slug, status, label, sort_order, enabled)
          VALUES ('legacy-phase', 'active', 'Legacy Phase', 1, true);

          INSERT INTO site_content (key, markdown_body, metadata_json)
          VALUES
            ('portal-maintenance', '# Maintenance', '{"heading":"Down"}'::jsonb),
            ('portal-chrome', '# Chrome', '{"brandLabel":"andrew-k.us","maintenanceModeDefault":true}'::jsonb),
            ('portal-home', '# Home', '{"title":"Home"}'::jsonb)
          ON CONFLICT (key) DO UPDATE SET
            markdown_body = EXCLUDED.markdown_body,
            metadata_json = EXCLUDED.metadata_json;

          INSERT INTO terminal_profiles (slug, banner_title, banner_meta, os_label, directory, vcs_branch, vcs_state, context_label, placeholder, quick_commands)
          VALUES
            ('portal-maintenance', 'Maintenance', 'Meta', 'linux', '~', 'main', 'clean', 'maint', 'cmd', ARRAY['roadmap']),
            ('portal-home', 'Portal', 'Meta', 'linux', '~', 'main', 'clean', 'home', 'cmd', ARRAY['ls'])
          ON CONFLICT (slug) DO NOTHING;

          INSERT INTO terminal_commands (profile_slug, name, description, kind, output, allowed_routes, sort_order)
          VALUES
            ('portal-maintenance', 'roadmap', 'Legacy roadmap', 'roadmap', 'Done', ARRAY[]::text[], 1),
            ('portal-home', 'roadmap', 'Custom roadmap', 'roadmap', 'Legacy custom', ARRAY[]::text[], 98),
            ('portal-home', 'whoami', 'Identity', 'static', 'guest', ARRAY[]::text[], 1);

          INSERT INTO terminal_initial_entries (profile_slug, command, output, status, duration_label, timestamp_label, sort_order)
          VALUES ('portal-maintenance', 'status', 'maint', 'ok', '1ms', '00:00:00', 1);

          INSERT INTO terminal_directory_entries (profile_slug, name, description, sort_order, enabled)
          VALUES ('portal-maintenance', 'changes', 'Legacy', 1, true);
        `);

        // 2. Apply 0018 transactionally via Drizzle's migrator, then verify SQL idempotency + non-object JSONB guard.
        await runMigrations(isoDb, drizzleDir);
        await runSqlFile(isoPool, '0018_drop_roadmap_milestones_and_maintenance_rows.sql');

        const regAfterUp = await isoPool.query<{ oid: string | null }>(
          `SELECT to_regclass('public.roadmap_milestones') AS oid`,
        );
        expect(regAfterUp.rows[0]?.oid).toBeNull();

        const maintCounts = await isoPool.query<{
          sc_cnt: number;
          tp_cnt: number;
          tc_cnt: number;
          ti_cnt: number;
          td_cnt: number;
        }>(`
          SELECT
            (SELECT count(*)::int FROM site_content WHERE key = 'portal-maintenance') AS sc_cnt,
            (SELECT count(*)::int FROM terminal_profiles WHERE slug = 'portal-maintenance') AS tp_cnt,
            (SELECT count(*)::int FROM terminal_commands WHERE kind = 'roadmap' OR profile_slug = 'portal-maintenance') AS tc_cnt,
            (SELECT count(*)::int FROM terminal_initial_entries WHERE profile_slug = 'portal-maintenance') AS ti_cnt,
            (SELECT count(*)::int FROM terminal_directory_entries WHERE profile_slug = 'portal-maintenance') AS td_cnt
        `);
        expect(maintCounts.rows[0]).toEqual({
          sc_cnt: 0,
          tp_cnt: 0,
          tc_cnt: 0,
          ti_cnt: 0,
          td_cnt: 0,
        });

        const chromeUp = await isoPool.query<{ metadata_json: Record<string, unknown> }>(
          `SELECT metadata_json FROM site_content WHERE key = 'portal-chrome'`,
        );
        expect(chromeUp.rows[0]?.metadata_json).toEqual({ brandLabel: 'andrew-k.us' });

        const activeSiteHome = await isoPool.query<{ metadata_json: Record<string, unknown> }>(
          `SELECT metadata_json FROM site_content WHERE key = 'portal-home'`,
        );
        expect(activeSiteHome.rows[0]?.metadata_json).toEqual({ title: 'Home' });

        // Non-object JSONB array row on portal-chrome is untouched by jsonb_typeof guard
        await isoPool.query(
          `UPDATE site_content SET metadata_json = '["maintenanceModeDefault"]'::jsonb WHERE key = 'portal-chrome'`,
        );
        await runSqlFile(isoPool, '0018_drop_roadmap_milestones_and_maintenance_rows.sql');
        const arrayChrome = await isoPool.query<{ metadata_json: unknown }>(
          `SELECT metadata_json FROM site_content WHERE key = 'portal-chrome'`,
        );
        expect(arrayChrome.rows[0]?.metadata_json).toEqual(['maintenanceModeDefault']);
        await isoPool.query(
          `UPDATE site_content SET metadata_json = '{"brandLabel":"andrew-k.us"}'::jsonb WHERE key = 'portal-chrome'`,
        );

        const activeHome = await isoPool.query<{ cnt: number }>(
          `SELECT count(*)::int AS cnt FROM terminal_commands WHERE profile_slug = 'portal-home' AND name = 'whoami'`,
        );
        expect(activeHome.rows[0]?.cnt).toBe(1);

        // 3. Roll back 0018 twice: schema + key restored AND full DML REVOKE deny preserved for both roles.
        await runSqlFile(isoPool, '0018_drop_roadmap_milestones_and_maintenance_rows.down.sql');
        await runSqlFile(isoPool, '0018_drop_roadmap_milestones_and_maintenance_rows.down.sql');

        const regAfterDown = await isoPool.query<{ oid: string | null }>(
          `SELECT to_regclass('public.roadmap_milestones') AS oid`,
        );
        expect(regAfterDown.rows[0]?.oid).toBeTruthy();

        const colsRes = await isoPool.query<{ column_name: string }>(
          `SELECT column_name
           FROM information_schema.columns
           WHERE table_schema = 'public' AND table_name = 'roadmap_milestones'
           ORDER BY ordinal_position ASC`,
        );
        expect(colsRes.rows.map(r => r.column_name)).toEqual([
          'slug',
          'status',
          'label',
          'sort_order',
          'enabled',
        ]);

        const chromeDown = await isoPool.query<{ metadata_json: Record<string, unknown> }>(
          `SELECT metadata_json FROM site_content WHERE key = 'portal-chrome'`,
        );
        expect(chromeDown.rows[0]?.metadata_json).toEqual({
          brandLabel: 'andrew-k.us',
          maintenanceModeDefault: false,
        });

        for (const roleName of ['portal_app', 'admin_app'] as const) {
          const roleExists = await isoPool.query<{ exists: boolean }>(
            `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1) AS exists`,
            [roleName],
          );
          expect(roleExists.rows[0]?.exists).toBe(true);
          for (const priv of DML_PRIVILEGES) {
            const privRes = await isoPool.query<{ allowed: boolean }>(
              `SELECT has_table_privilege($1, 'public.roadmap_milestones', $2) AS allowed`,
              [roleName, priv],
            );
            expect(privRes.rows[0]?.allowed).toBe(false);
          }
        }

        // 4. Reapply 0018 cleanly.
        await runSqlFile(isoPool, '0018_drop_roadmap_milestones_and_maintenance_rows.sql');
        const regReapplied = await isoPool.query<{ oid: string | null }>(
          `SELECT to_regclass('public.roadmap_milestones') AS oid`,
        );
        expect(regReapplied.rows[0]?.oid).toBeNull();
      } finally {
        if (isoPool) {
          await isoPool.end().catch(() => undefined);
        }
        await ownerPool
          .query(`DROP DATABASE IF EXISTS "${isolatedDbName}" WITH (FORCE)`)
          .catch(() => undefined);
        rmSync(tempPre0018Dir, { recursive: true, force: true });
      }
    }, 30_000);
  },
);
