export type SqlTuple = readonly [sql: string, params: readonly unknown[]];

export interface AdminPrivilegeTestIds {
  readonly userId: string;
  readonly sessUuid: string;
  readonly challengeUuid: string;
  readonly quotaRole: string;
  readonly siteKey: string;
  readonly profileSlug: string;
  readonly skillSlug: string;
  readonly creatorHandle: string;
  readonly analyticsSessId: string;
  readonly menuSlug: string;
  readonly presetSlug: string;
  readonly contactId: string;
  readonly sandboxRunId: string;
}

export function buildAdminNoDeleteCases(
  ids: AdminPrivilegeTestIds,
): ReadonlyArray<readonly [SqlTuple, SqlTuple, SqlTuple]> {
  return [
    [
      [
        `INSERT INTO auth_sessions (id, user_id, role, expires_at) VALUES ($1::uuid, $2::uuid, 'admin', NOW() + INTERVAL '12 hours')`,
        [ids.sessUuid, ids.userId],
      ],
      [`UPDATE auth_sessions SET revoked_at = NOW() WHERE id = $1::uuid`, [ids.sessUuid]],
      [`DELETE FROM auth_sessions WHERE id = $1::uuid`, [ids.sessUuid]],
    ],
    [
      [
        `INSERT INTO webauthn_challenges (id, challenge, user_id, kind, expires_at) VALUES ($1::uuid, 'challenge-token', $2::uuid, 'login', NOW() + INTERVAL '5 minutes')`,
        [ids.challengeUuid, ids.userId],
      ],
      [
        `UPDATE webauthn_challenges SET consumed_at = NOW() WHERE id = $1::uuid`,
        [ids.challengeUuid],
      ],
      [`DELETE FROM webauthn_challenges WHERE id = $1::uuid`, [ids.challengeUuid]],
    ],
    [
      [
        `INSERT INTO quota_policies (role, max_turns_per_session, max_tokens_per_run, max_daily_global_tokens) VALUES ($1, 10, 2000, 20000)`,
        [ids.quotaRole],
      ],
      [`UPDATE quota_policies SET max_turns_per_session = 12 WHERE role = $1`, [ids.quotaRole]],
      [`DELETE FROM quota_policies WHERE role = $1`, [ids.quotaRole]],
    ],
    [
      [
        `INSERT INTO site_content (key, markdown_body, metadata_json) VALUES ($1, 'body', '{}'::jsonb)`,
        [ids.siteKey],
      ],
      [`UPDATE site_content SET markdown_body = 'updated' WHERE key = $1`, [ids.siteKey]],
      [`DELETE FROM site_content WHERE key = $1`, [ids.siteKey]],
    ],
    [
      [
        `INSERT INTO terminal_profiles (slug, banner_title, banner_meta, directory, vcs_branch, context_label, placeholder) VALUES ($1, 'Admin Probe', 'meta', '~/probe', 'main', 'ops', 'type command')`,
        [ids.profileSlug],
      ],
      [`UPDATE terminal_profiles SET banner_meta = 'updated' WHERE slug = $1`, [ids.profileSlug]],
      [`DELETE FROM terminal_profiles WHERE slug = $1`, [ids.profileSlug]],
    ],
    [
      [
        `INSERT INTO agensi_skills (slug, name, summary, tags, url, sort_order, creator_handle, is_published, source) VALUES ($1, 'Admin Probe Skill', 'Summary', '{}'::text[], 'https://agensi.io/s/admin-priv', 1, $2, true, 'live')`,
        [ids.skillSlug, ids.creatorHandle],
      ],
      [`UPDATE agensi_skills SET is_published = false WHERE slug = $1`, [ids.skillSlug]],
      [`DELETE FROM agensi_skills WHERE slug = $1`, [ids.skillSlug]],
    ],
    [
      [
        `INSERT INTO agensi_sync_state (creator_handle, last_status, item_count) VALUES ($1, 'ok', 1)`,
        [ids.creatorHandle],
      ],
      [
        `UPDATE agensi_sync_state SET item_count = 3 WHERE creator_handle = $1`,
        [ids.creatorHandle],
      ],
      [`DELETE FROM agensi_sync_state WHERE creator_handle = $1`, [ids.creatorHandle]],
    ],
    [
      [
        `INSERT INTO analytics_sessions (session_id, ip_hash, app, is_bot) VALUES ($1, 'abcdef0123456789abcdef01', 'admin', false)`,
        [ids.analyticsSessId],
      ],
      [
        `UPDATE analytics_sessions SET last_seen_at = NOW() WHERE session_id = $1`,
        [ids.analyticsSessId],
      ],
      [`DELETE FROM analytics_sessions WHERE session_id = $1`, [ids.analyticsSessId]],
    ],
  ];
}

export function buildAdminFullCrudCases(
  ids: AdminPrivilegeTestIds,
): ReadonlyArray<readonly [SqlTuple, SqlTuple, SqlTuple]> {
  return [
    [
      [
        `INSERT INTO menu_items (slug, key_shortcut, title, description, admin_only, sort_order, enabled) VALUES ($1, 'z', 'Probe', 'Probe menu', true, 99, true)`,
        [ids.menuSlug],
      ],
      [`UPDATE menu_items SET title = 'Probe Updated' WHERE slug = $1`, [ids.menuSlug]],
      [`DELETE FROM menu_items WHERE slug = $1`, [ids.menuSlug]],
    ],
    [
      [
        `INSERT INTO cadence_presets (slug, title, starter_prompt, expected_kind, starter_artifact_html, sort_order) VALUES ($1, 'Preset', 'Prompt', 'diagram', '<p>ok</p>', 99)`,
        [ids.presetSlug],
      ],
      [`UPDATE cadence_presets SET title = 'Preset 2' WHERE slug = $1`, [ids.presetSlug]],
      [`DELETE FROM cadence_presets WHERE slug = $1`, [ids.presetSlug]],
    ],
  ];
}

export const ADMIN_TERMINAL_SEQUENCE_CASES: ReadonlyArray<
  readonly [table: string, insertSql: string, updateCol: string, updateVal: unknown]
> = [
  [
    'terminal_commands',
    `INSERT INTO terminal_commands (profile_slug, name, description, kind, output, sort_order) VALUES ($1, 'probe', 'Probe cmd', 'static', 'ok', 1) RETURNING id`,
    'output',
    'ok2',
  ],
  [
    'terminal_initial_entries',
    `INSERT INTO terminal_initial_entries (profile_slug, command, output, status, duration_label, timestamp_label, sort_order) VALUES ($1, 'whoami', 'admin', 'ok', '1ms', '00:00:00', 1) RETURNING id`,
    'output',
    'ops',
  ],
  [
    'terminal_directory_entries',
    `INSERT INTO terminal_directory_entries (profile_slug, name, description, sort_order, enabled) VALUES ($1, 'probe-dir', 'Probe directory', 1, true) RETURNING id`,
    'enabled',
    false,
  ],
];

export function buildAdminCleanupQueries(ids: AdminPrivilegeTestIds): readonly SqlTuple[] {
  return [
    [`DELETE FROM sandbox_runs WHERE id = $1::uuid`, [ids.sandboxRunId]],
    [`DELETE FROM contact_submissions WHERE id = $1::uuid`, [ids.contactId]],
    [`DELETE FROM analytics_events WHERE session_id = $1`, [ids.analyticsSessId]],
    [`DELETE FROM analytics_sessions WHERE session_id = $1`, [ids.analyticsSessId]],
    [`DELETE FROM agensi_skills WHERE slug = $1`, [ids.skillSlug]],
    [`DELETE FROM agensi_sync_state WHERE creator_handle = $1`, [ids.creatorHandle]],
    [`DELETE FROM terminal_profiles WHERE slug = $1`, [ids.profileSlug]],
    [`DELETE FROM site_content WHERE key = $1`, [ids.siteKey]],
    [`DELETE FROM quota_policies WHERE role = $1`, [ids.quotaRole]],
    [`DELETE FROM users WHERE id = $1::uuid`, [ids.userId]],
  ];
}
