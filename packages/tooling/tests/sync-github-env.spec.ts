import { execFileSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';

import { describe, expect, it, vi } from 'vitest';

import {
  buildSyncPlan,
  ensureRuntimeServiceAccountBindings,
  MIGRATOR_SA_OPTIONAL_SECRETS,
  MIGRATOR_SA_REQUIRED_SECRETS,
  parseEnvFileContent,
  parseSyncCliArgs,
  resolveSecretId,
  RUN_IAM_BINDER_ROLE_ID,
  runGcpSyncAndBootstrap,
  syncGcpSecretVersions,
} from '../src/index.ts';

const VALID_BASE_ENV: Record<string, string> = {
  GCP_WORKLOAD_IDENTITY_PROVIDER:
    'projects/120904484903/locations/global/workloadIdentityPools/aklapper-pool/providers/github-actions',
  GCP_WIF_SERVICE_ACCOUNT: 'aklapper-deployer@games-424800.iam.gserviceaccount.com',
  GCP_CLOUDRUN_SERVICE_ACCOUNT: 'aklapper-cloudrun@games-424800.iam.gserviceaccount.com',
  GCP_PORTAL_SERVICE_ACCOUNT: 'aklapper-portal@games-424800.iam.gserviceaccount.com',
  GCP_PORTAL_API_SERVICE_ACCOUNT: 'aklapper-portal-api@games-424800.iam.gserviceaccount.com',
  GCP_ADMIN_SERVICE_ACCOUNT: 'aklapper-admin@games-424800.iam.gserviceaccount.com',
  GCP_ADMIN_API_SERVICE_ACCOUNT: 'aklapper-admin-api@games-424800.iam.gserviceaccount.com',
  GCP_MIGRATOR_SERVICE_ACCOUNT: 'aklapper-migrator@games-424800.iam.gserviceaccount.com',
  GCP_PG19_VM_SERVICE_ACCOUNT: 'aklapper-pg19-vm@games-424800.iam.gserviceaccount.com',
  DATABASE_URL: 'postgres://aklapper:super-db-pass@10.128.0.10:5432/aklapper?sslmode=disable',
  PORTAL_DATABASE_URL:
    'postgres://portal_app:portal-db-pass@10.128.0.10:5432/aklapper?sslmode=disable',
  ADMIN_DATABASE_URL:
    'postgres://admin_app:admin-db-pass@10.128.0.10:5432/aklapper?sslmode=disable',
  INTERNAL_AUTH_SECRET: 'internal-secret-val',
  ADMIN_INTERNAL_AUTH_SECRET: 'admin-internal-secret-val',
  TOTP_ENCRYPTION_KEY: 'totp-key-val',
  ANALYTICS_DAILY_SALT: 'analytics-salt-val',
  GCP_PROJECT_ID: 'games-424800',
  GCP_REGION: 'us-central1',
  GCP_LOCATION: 'global',
  GAR_REPOSITORY: 'portfolio',
  AI_PROVIDER: 'vertex',
  VERTEX_MODEL: 'gemini-3.8-flash',
  VERTEX_EMBED_MODEL: 'gemini-embedding-2',
  PUBLIC_PORTAL_URL: 'https://andrew-k.us',
};

describe('@aklapper/tooling GitHub Actions and GCP Secret Manager sync', () => {
  it('parses env files with comments, blank lines, and quoted values', () => {
    const parsed = parseEnvFileContent(`
      # Comment line
      GCP_PROJECT_ID=games-424800
      WEBAUTHN_RP_NAME="andrew-k.us Admin"
      EMPTY_VAL=
      SINGLE_QUOTED='us-central1'
    `);

    expect(parsed).toEqual({
      GCP_PROJECT_ID: 'games-424800',
      WEBAUTHN_RP_NAME: 'andrew-k.us Admin',
      EMPTY_VAL: '',
      SINGLE_QUOTED: 'us-central1',
    });
  });

  it('separates WIF secrets, optional GitHub secrets, Secret Manager credentials, and pure Cloud Run config vars', () => {
    const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      const plan = buildSyncPlan({
        ...VALID_BASE_ENV,
        QDRANT_URL: 'https://cluster.example.qdrant.io',
        QDRANT_API_KEY: 'qdrant-secret-val',
        AGENSI_API_BASE_URL: 'https://www.agensi.io',
        AGENSI_API_PATH: '/creators/aklapper',
        AGENSI_CREATOR_HANDLE: 'aklapper',
        AGENSI_SYNC_DISABLED: 'false',
        AGENSI_API_KEY: 'agensi-secret-val',
        AI_PRIVACY_DENYLIST: '["Synthetic-Test-Term"]',
        VERTEX_THINKING_LEVEL: 'LOW',
        AGENSI_CACHE_TTL_SECONDS: '300',
        AGENSI_FETCH_TIMEOUT_MS: '1800',
        ADMIN_HANDLE: 'admin',
        ADMIN_PASSWORD: 'admin-password-val',
        DOSSIER_PRIVACY_DENYLIST: 'WyJTeW50aGV0aWNDbGllbnRYIl0=',
        RESEND_API_KEY: 're_test_key_value',
        MAXMIND_ACCOUNT_ID: '123456',
        MAXMIND_LICENSE_KEY: 'maxmind-license-secret-val',
        IAP_ACCESSOR_EMAIL: 'owner@example.com',
      });

      expect(plan.missingRequired).toEqual([]);
      expect(plan.placeholderKeys).toEqual([]);
      expect(plan.retiredKeys).toEqual([]);
      expect(plan.secrets.map(s => s.key)).toEqual([
        'GCP_WORKLOAD_IDENTITY_PROVIDER',
        'GCP_WIF_SERVICE_ACCOUNT',
        'QDRANT_API_KEY',
        'AGENSI_API_KEY',
        'AI_PRIVACY_DENYLIST',
        'DOSSIER_PRIVACY_DENYLIST',
        'RESEND_API_KEY',
        'MAXMIND_ACCOUNT_ID',
        'MAXMIND_LICENSE_KEY',
      ]);
      expect(plan.skippedOptionalSecrets).toEqual([]);
      expect(plan.gcpSecrets.map(s => s.envKey)).not.toContain('MAXMIND_ACCOUNT_ID');
      expect(plan.gcpSecrets.map(s => s.envKey)).not.toContain('MAXMIND_LICENSE_KEY');
      expect(plan.gcpSecrets.map(s => s.envKey)).toEqual([
        'DATABASE_URL',
        'PORTAL_DATABASE_URL',
        'ADMIN_DATABASE_URL',
        'INTERNAL_AUTH_SECRET',
        'ADMIN_INTERNAL_AUTH_SECRET',
        'TOTP_ENCRYPTION_KEY',
        'ANALYTICS_DAILY_SALT',
        'QDRANT_API_KEY',
        'ADMIN_PASSWORD',
        'AGENSI_API_KEY',
        'AI_PRIVACY_DENYLIST',
        'DOSSIER_PRIVACY_DENYLIST',
        'RESEND_API_KEY',
      ]);
      expect(plan.variables.map(v => v.key)).toEqual(
        expect.arrayContaining([
          'GCP_PROJECT_ID',
          'GCP_REGION',
          'GAR_REPOSITORY',
          'AI_PROVIDER',
          'GCP_LOCATION',
          'VERTEX_MODEL',
          'VERTEX_THINKING_LEVEL',
          'VERTEX_EMBED_MODEL',
          'ADMIN_HANDLE',
          'GCP_CLOUDRUN_SERVICE_ACCOUNT',
          'GCP_PORTAL_SERVICE_ACCOUNT',
          'GCP_PORTAL_API_SERVICE_ACCOUNT',
          'GCP_ADMIN_SERVICE_ACCOUNT',
          'GCP_ADMIN_API_SERVICE_ACCOUNT',
          'GCP_MIGRATOR_SERVICE_ACCOUNT',
          'GCP_PG19_VM_SERVICE_ACCOUNT',
          'IAP_ACCESSOR_EMAIL',
          'QDRANT_URL',
          'AGENSI_API_BASE_URL',
          'AGENSI_API_PATH',
          'AGENSI_CREATOR_HANDLE',
          'AGENSI_SYNC_DISABLED',
          'AGENSI_CACHE_TTL_SECONDS',
          'AGENSI_FETCH_TIMEOUT_MS',
        ]),
      );
      expect(plan.variables.map(v => v.key)).not.toContain('QDRANT_API_KEY');
      expect(plan.variables.map(v => v.key)).not.toContain('AGENSI_API_KEY');
      expect(resolveSecretId('QDRANT_API_KEY')).toBe('QDRANT_API_KEY');
      expect(resolveSecretId('AGENSI_API_KEY')).toBe('AGENSI_API_KEY');
      expect(warnSpy).not.toHaveBeenCalled();

      const minimalPlan = buildSyncPlan(VALID_BASE_ENV);
      expect(minimalPlan.missingRequired).toEqual([]);
      expect(minimalPlan.retiredKeys).toEqual([]);
      expect(minimalPlan.secrets.map(s => s.key)).toEqual([
        'GCP_WORKLOAD_IDENTITY_PROVIDER',
        'GCP_WIF_SERVICE_ACCOUNT',
      ]);
      expect(minimalPlan.skippedOptionalSecrets).toEqual([
        'QDRANT_API_KEY',
        'AGENSI_API_KEY',
        'AI_PRIVACY_DENYLIST',
        'DOSSIER_PRIVACY_DENYLIST',
        'RESEND_API_KEY',
        'MAXMIND_ACCOUNT_ID',
        'MAXMIND_LICENSE_KEY',
      ]);
      expect(minimalPlan.skippedOptionalVariables).toContain('VERTEX_THINKING_LEVEL');
      expect(minimalPlan.gcpSecrets.map(s => s.envKey)).toEqual([
        'DATABASE_URL',
        'PORTAL_DATABASE_URL',
        'ADMIN_DATABASE_URL',
        'INTERNAL_AUTH_SECRET',
        'ADMIN_INTERNAL_AUTH_SECRET',
        'TOTP_ENCRYPTION_KEY',
        'ANALYTICS_DAILY_SALT',
      ]);
    } finally {
      warnSpy.mockRestore();
    }
  });

  it('rejects all 14 retired keys (including K8s/Cloud SQL/unauth admin/maintenance mode) and emits UNSOUND_CONDITION telemetry', () => {
    const logged: string[] = [];
    const warnSpy = vi.spyOn(console, 'warn').mockImplementation((msg: unknown) => {
      logged.push(String(msg));
    });
    try {
      const plan = buildSyncPlan({
        ...VALID_BASE_ENV,
        DATABASE_URL:
          'postgres://postgres:REPLACE_ME_DB_PASSWORD@10.128.0.10:5432/aklapper?sslmode=disable',
        QDRANT_URL: 'https://cluster.example.qdrant.io',
        ADMIN_BOOTSTRAP_TOKEN: 'legacy-secret-do-not-print',
        AUTH_API_URL: 'https://auth.bgdkapis.us',
        ANALYTICS_API_URL: 'https://analytics.bgdkapis.us',
        CADENCE_ADMIN_URL: 'https://cadence-admin.bgdkapis.us',
        CONTACT_API_URL: 'https://contact.bgdkapis.us',
        CLOUD_RUN_ALLOW_UNAUTH_APIS: 'false',
        CLOUD_SQL_INSTANCE: 'games-424800:us-central1:aklapper',
        GKE_CLUSTER_NAME: 'aklapper-autopilot',
        GKE_CLUSTER_LOCATION: 'us-central1',
        GCP_GKE_WORKLOAD_SA: 'aklapper-gke@games-424800.iam.gserviceaccount.com',
        K8S_WATCH_URL: 'https://k8s-watch.bgdkapis.us',
        CLOUD_RUN_ALLOW_UNAUTH_ADMIN: 'false',
        VERTEX_THINKING_BUDGET: '0',
        PORTAL_MAINTENANCE_MODE: 'false',
      });

      expect(plan.placeholderKeys).toEqual(['DATABASE_URL']);
      expect(plan.missingRequired).toEqual(['QDRANT_API_KEY']);
      expect(plan.retiredKeys).toEqual([
        'ADMIN_BOOTSTRAP_TOKEN',
        'AUTH_API_URL',
        'ANALYTICS_API_URL',
        'CADENCE_ADMIN_URL',
        'CONTACT_API_URL',
        'CLOUD_RUN_ALLOW_UNAUTH_APIS',
        'CLOUD_SQL_INSTANCE',
        'GKE_CLUSTER_NAME',
        'GKE_CLUSTER_LOCATION',
        'GCP_GKE_WORKLOAD_SA',
        'K8S_WATCH_URL',
        'CLOUD_RUN_ALLOW_UNAUTH_ADMIN',
        'VERTEX_THINKING_BUDGET',
        'PORTAL_MAINTENANCE_MODE',
      ]);
      expect(plan.variables.map(v => v.key)).not.toContain('VERTEX_THINKING_BUDGET');
      expect(plan.variables.map(v => v.key)).not.toContain('PORTAL_MAINTENANCE_MODE');
      expect(plan.variables.map(v => v.key)).not.toContain('AUTH_API_URL');
      expect(plan.variables.map(v => v.key)).not.toContain('ANALYTICS_API_URL');
      expect(plan.variables.map(v => v.key)).not.toContain('CADENCE_ADMIN_URL');
      expect(plan.variables.map(v => v.key)).not.toContain('CONTACT_API_URL');
      expect(plan.variables.map(v => v.key)).not.toContain('CLOUD_RUN_ALLOW_UNAUTH_APIS');
      expect(logged.join('\n')).toContain('deploy.env_sync.invalid_input');
      expect(logged.join('\n')).toContain('tooling.env_sync.retired_key_rejected');
      expect(logged.join('\n')).toContain('UNSOUND_CONDITION');
      expect(logged.join('\n')).toContain('K8S_WATCH_URL');
      expect(logged.join('\n')).toContain('PORTAL_MAINTENANCE_MODE');
      expect(logged.join('\n')).not.toContain('legacy-secret-do-not-print');
    } finally {
      warnSpy.mockRestore();
    }
  });

  it('rejects PORTAL_MAINTENANCE_MODE in non-dry-run CLI invocation and removes it from deployment manifests', () => {
    const logged: string[] = [];
    const warnSpy = vi.spyOn(console, 'warn').mockImplementation((msg: unknown) => {
      logged.push(String(msg));
    });
    try {
      const plan = buildSyncPlan({
        ...VALID_BASE_ENV,
        PORTAL_MAINTENANCE_MODE: 'true',
      });
      expect(plan.retiredKeys).toEqual(['PORTAL_MAINTENANCE_MODE']);
      expect(plan.variables.map(v => v.key)).not.toContain('PORTAL_MAINTENANCE_MODE');
      const retiredEvent = logged
        .map(line => JSON.parse(line) as Record<string, unknown>)
        .find(entry => entry['event'] === 'tooling.env_sync.retired_key_rejected');
      expect(retiredEvent).toEqual({
        event: 'tooling.env_sync.retired_key_rejected',
        seam: 'UNSOUND_CONDITION',
        retiredKeys: ['PORTAL_MAINTENANCE_MODE'],
      });
    } finally {
      warnSpy.mockRestore();
    }

    const tmpDir = mkdtempSync(join(tmpdir(), 'sync-github-env-retired-'));
    try {
      const envFile = join(tmpDir, 'prod.env');
      const lines = Object.entries({ ...VALID_BASE_ENV, PORTAL_MAINTENANCE_MODE: 'false' }).map(
        ([k, v]) => `${k}=${v}`,
      );
      writeFileSync(envFile, lines.join('\n'), 'utf8');
      const scriptPath = resolve(import.meta.dirname, '../src/sync-github-env.ts');
      let stderr = '';
      let exitCode = 0;
      try {
        execFileSync(process.execPath, [scriptPath, '--file', envFile], {
          encoding: 'utf8',
          stdio: ['ignore', 'pipe', 'pipe'],
        });
      } catch (err) {
        const execErr = err as { status?: number; stderr?: string };
        exitCode = execErr.status ?? 1;
        stderr = execErr.stderr ?? '';
      }
      expect(exitCode).not.toBe(0);
      expect(stderr).toContain('Remove retired keys before syncing: PORTAL_MAINTENANCE_MODE');
    } finally {
      rmSync(tmpDir, { recursive: true, force: true });
    }

    const repoRoot = resolve(import.meta.dirname, '../../..');
    const workflow = readFileSync(resolve(repoRoot, '.github/workflows/cd-gcp.yml'), 'utf8');
    const envExample = readFileSync(resolve(repoRoot, '.env.example'), 'utf8');

    expect(envExample).not.toContain('PORTAL_MAINTENANCE_MODE');
    expect(workflow).not.toMatch(/PORTAL_MAINTENANCE_MODE\s*[:=]/);
    expect(workflow).toMatch(/--remove-env-vars=[^\n]*PORTAL_MAINTENANCE_MODE/);
  });

  it('versions Secret Manager credentials via stdin and binds minimal-privilege 4-SA + Direct IAP roles without Cloud SQL or GKE', () => {
    const calls: Array<{ args: readonly string[]; input?: string }> = [];
    const runner = (args: readonly string[], input?: string): string => {
      calls.push({ args, input });
      if (args[0] === 'secrets' && args[1] === 'describe') {
        throw new Error('NOT_FOUND');
      }
      return '';
    };

    const infoLogs: string[] = [];
    const infoSpy = vi.spyOn(console, 'info').mockImplementation((msg: unknown) => {
      infoLogs.push(String(msg));
    });
    try {
      syncGcpSecretVersions(
        [
          {
            envKey: 'ADMIN_PASSWORD',
            secretId: 'ADMIN_PASSWORD',
            value: 'admin-stdin-secret-value',
          },
        ],
        'games-424800',
        false,
        runner,
      );
      expect(infoLogs.join('\n')).toContain('deploy.secret_sync.applied');
      expect(infoLogs.join('\n')).toContain('DELTA_AUDIT_GAP');
      expect(infoLogs.join('\n')).not.toContain('admin-stdin-secret-value');
    } finally {
      infoSpy.mockRestore();
    }

    calls.length = 0;
    ensureRuntimeServiceAccountBindings({
      projectId: 'games-424800',
      projectNumber: '120904484903',
      region: 'us-central1',
      deployerSa: 'aklapper-deployer@games-424800.iam.gserviceaccount.com',
      runtimeSa: 'aklapper-cloudrun@games-424800.iam.gserviceaccount.com',
      migratorSa: 'aklapper-migrator@games-424800.iam.gserviceaccount.com',
      pg19VmSa: 'aklapper-pg19-vm@games-424800.iam.gserviceaccount.com',
      iapAccessorEmail: 'owner@example.com',
      dryRun: false,
      execGcloud: runner,
    });

    const renderedArgs = calls.map(c => c.args.join(' '));
    const joined = renderedArgs.join('\n');
    expect(joined).toContain('roles/run.invoker');
    expect(joined).toContain('roles/run.developer');
    expect(joined).toContain(
      'secrets add-iam-policy-binding DATABASE_URL --project=games-424800 --member=serviceAccount:aklapper-cloudrun@games-424800.iam.gserviceaccount.com --role=roles/secretmanager.secretAccessor',
    );
    expect(joined).toContain(
      'projects remove-iam-policy-binding games-424800 --member=serviceAccount:aklapper-cloudrun@games-424800.iam.gserviceaccount.com --role=roles/secretmanager.secretAccessor --condition=None',
    );
    expect(joined).not.toContain(
      'projects add-iam-policy-binding games-424800 --member=serviceAccount:aklapper-cloudrun@games-424800.iam.gserviceaccount.com --role=roles/secretmanager.secretAccessor',
    );
    expect(joined).toContain('roles/aiplatform.user');
    expect(joined).toContain('roles/logging.logWriter');
    expect(joined).toContain('roles/storage.objectCreator');
    expect(joined).toContain('gs://games-424800-pg19-backups');
    expect(joined).toContain('roles/iap.httpsResourceAccessor');
    expect(joined).toContain('service-120904484903@gcp-sa-iap.iam.gserviceaccount.com');
    expect(joined).not.toContain('roles/cloudsql.client');
    expect(joined).not.toContain('svc.id.goog');
  });

  it('fails closed when projectId or deployerSa is missing and succeeds when optional pg19VmSa is omitted', () => {
    const runner = vi.fn<(args: readonly string[], input?: string) => string>(() => '');
    expect(() =>
      ensureRuntimeServiceAccountBindings({
        projectId: 'games-424800',
        deployerSa: '   ',
        dryRun: true,
        execGcloud: runner,
      }),
    ).toThrow(/projectId and deployerSa are required/);
    expect(runner).not.toHaveBeenCalled();

    const logSpy = vi.spyOn(console, 'log').mockImplementation(() => {});
    try {
      ensureRuntimeServiceAccountBindings({
        projectId: 'games-424800',
        projectNumber: '120904484903',
        deployerSa: 'aklapper-deployer@games-424800.iam.gserviceaccount.com',
        runtimeSa: 'aklapper-cloudrun@games-424800.iam.gserviceaccount.com',
        migratorSa: 'aklapper-migrator@games-424800.iam.gserviceaccount.com',
        dryRun: true,
        execGcloud: runner,
      });
      expect(runner).not.toHaveBeenCalled();
      expect(logSpy).toHaveBeenCalled();
    } finally {
      logSpy.mockRestore();
    }
  });

  it('parses CLI arguments with production default and rejects non-production environments', () => {
    expect(parseSyncCliArgs(['--', '--dry-run', '--bootstrap-wif', '--skip-gcp-secrets'])).toEqual({
      env: 'production',
      filePath: '.env.gcp.production.local',
      repo: 'AndrewK4758/aklapper',
      dryRun: true,
      bootstrapWif: true,
      skipGcpSecrets: true,
    });

    expect(() => parseSyncCliArgs(['--env', 'staging'])).toThrow(/production/);
  });

  it('executes Secret Manager secret sync strictly before WIF IAM bootstrap so per-secret bindings succeed', () => {
    const order: string[] = [];
    const plan = buildSyncPlan(VALID_BASE_ENV);
    runGcpSyncAndBootstrap(
      VALID_BASE_ENV,
      plan,
      { repo: 'AndrewK4758/aklapper', dryRun: false, bootstrapWif: true, skipGcpSecrets: false },
      {
        syncSecrets: () => {
          order.push('syncSecrets');
        },
        bootstrapWif: () => {
          order.push('bootstrapWif');
        },
      },
    );
    expect(order).toEqual(['syncSecrets', 'bootstrapWif']);
  });

  it('binds least-privilege portal and portal-api SAs with existence guards for pre-deploy portal-api and optional AGENSI_API_KEY', () => {
    const calls: string[] = [];
    const preDeployRunner = (args: readonly string[]): string => {
      calls.push(args.join(' '));
      if (args[0] === 'iam' && args[1] === 'roles' && args[2] === 'describe') {
        throw new Error('NOT_FOUND');
      }
      if (
        args[0] === 'run' &&
        args[1] === 'services' &&
        args[2] === 'describe' &&
        args[3] === 'portal-api'
      ) {
        throw new Error('NOT_FOUND');
      }
      if (args[0] === 'secrets' && args[1] === 'describe' && args[2] === 'AGENSI_API_KEY') {
        throw new Error('NOT_FOUND');
      }
      return '';
    };

    const logSpy = vi.spyOn(console, 'log').mockImplementation(() => {});
    try {
      ensureRuntimeServiceAccountBindings({
        projectId: 'games-424800',
        projectNumber: '120904484903',
        region: 'us-central1',
        deployerSa: 'aklapper-deployer@games-424800.iam.gserviceaccount.com',
        runtimeSa: 'aklapper-cloudrun@games-424800.iam.gserviceaccount.com',
        portalSa: 'aklapper-portal@games-424800.iam.gserviceaccount.com',
        portalApiSa: 'aklapper-portal-api@games-424800.iam.gserviceaccount.com',
        migratorSa: 'aklapper-migrator@games-424800.iam.gserviceaccount.com',
        dryRun: false,
        execGcloud: preDeployRunner,
      });
    } finally {
      logSpy.mockRestore();
    }

    const joined = calls.join('\n');
    // Deployer gets narrow custom role for Wave 1 portal-api IAM binding.
    expect(joined).toContain(`iam roles create ${RUN_IAM_BINDER_ROLE_ID}`);
    expect(joined).toContain('--permissions=run.services.getIamPolicy,run.services.setIamPolicy');
    expect(joined).toContain(`--role=projects/games-424800/roles/${RUN_IAM_BINDER_ROLE_ID}`);

    // Dedicated portal SA gets ONLY secret-level INTERNAL_AUTH_SECRET + invoker on existing Wave 1 services.
    const portalSecretLines = calls.filter(
      line => line.includes('aklapper-portal@') && line.includes('secretmanager.secretAccessor'),
    );
    expect(portalSecretLines).toEqual([
      'secrets add-iam-policy-binding INTERNAL_AUTH_SECRET --project=games-424800 --member=serviceAccount:aklapper-portal@games-424800.iam.gserviceaccount.com --role=roles/secretmanager.secretAccessor',
    ]);
    expect(joined).not.toContain(
      'projects add-iam-policy-binding games-424800 --member=serviceAccount:aklapper-portal@',
    );
    // Undeployed portal-api is cleanly skipped during initial bootstrap.
    expect(joined).not.toContain('run services add-iam-policy-binding portal-api');
    expect(joined).toContain(
      'run services add-iam-policy-binding ai-ask --project=games-424800 --region=us-central1 --member=serviceAccount:aklapper-portal@games-424800.iam.gserviceaccount.com --role=roles/run.invoker',
    );

    // Dedicated portal-api SA gets strictly PORTAL_DATABASE_URL, INTERNAL_AUTH_SECRET, ANALYTICS_DAILY_SALT (absent AGENSI_API_KEY skipped).
    const portalApiSecretLines = calls.filter(
      line =>
        line.includes('aklapper-portal-api@') && line.includes('secretmanager.secretAccessor'),
    );
    expect(portalApiSecretLines).toHaveLength(3);
    expect(portalApiSecretLines.join('\n')).toContain('PORTAL_DATABASE_URL');
    expect(portalApiSecretLines.join('\n')).toContain('INTERNAL_AUTH_SECRET');
    expect(portalApiSecretLines.join('\n')).toContain('ANALYTICS_DAILY_SALT');
    expect(portalApiSecretLines.join('\n')).not.toContain('AGENSI_API_KEY');
    expect(portalApiSecretLines.join('\n')).not.toContain(' DATABASE_URL ');
    expect(joined).not.toContain(
      'projects add-iam-policy-binding games-424800 --member=serviceAccount:aklapper-portal-api@',
    );

    // Once portal-api and AGENSI_API_KEY exist, repeat bootstrap binds both cleanly.
    const postDeployCalls: string[] = [];
    ensureRuntimeServiceAccountBindings({
      projectId: 'games-424800',
      projectNumber: '120904484903',
      region: 'us-central1',
      deployerSa: 'aklapper-deployer@games-424800.iam.gserviceaccount.com',
      portalSa: 'aklapper-portal@games-424800.iam.gserviceaccount.com',
      portalApiSa: 'aklapper-portal-api@games-424800.iam.gserviceaccount.com',
      dryRun: false,
      execGcloud: args => {
        postDeployCalls.push(args.join(' '));
        return 'ok';
      },
    });
    const postJoined = postDeployCalls.join('\n');
    expect(postJoined).toContain(
      'run services add-iam-policy-binding portal-api --project=games-424800 --region=us-central1 --member=serviceAccount:aklapper-portal@games-424800.iam.gserviceaccount.com --role=roles/run.invoker',
    );
    expect(postJoined).toContain(
      'secrets add-iam-policy-binding AGENSI_API_KEY --project=games-424800 --member=serviceAccount:aklapper-portal-api@games-424800.iam.gserviceaccount.com --role=roles/secretmanager.secretAccessor',
    );
  });

  it('wires optional GeoLite2 pre-build staging on portal-api with conditional v6 cache and strips DB/GeoLite2 from portal Dockerfile', () => {
    const repoRoot = resolve(import.meta.dirname, '../../..');
    const workflow = readFileSync(resolve(repoRoot, '.github/workflows/cd-gcp.yml'), 'utf8');
    const portalDockerfile = readFileSync(
      resolve(repoRoot, 'apps/portal/portal/Dockerfile'),
      'utf8',
    );
    const portalApiDockerfile = readFileSync(
      resolve(repoRoot, 'apis/go/portal-api/portal-api/Dockerfile'),
      'utf8',
    );
    const gitignore = readFileSync(resolve(repoRoot, '.gitignore'), 'utf8');

    expect(gitignore).toContain('*.mmdb');
    expect(portalDockerfile).not.toContain('geolite2');
    expect(portalDockerfile).not.toContain('packages/node/db');
    expect(portalDockerfile).not.toContain('MAXMIND_');
    expect(portalApiDockerfile).toContain(
      'COPY --chown=nonroot:nonroot apis/go/portal-api/portal-api/data/geolite2 /data/geolite2',
    );
    expect(portalApiDockerfile).not.toContain('MAXMIND_');
    expect(workflow).toContain("matrix.service == 'portal-api'");
    expect(workflow).toContain('apis/go/portal-api/portal-api/data/geolite2');
    expect(workflow).not.toContain('apps/portal/portal/data/geolite2');
    expect(workflow).toContain('actions/cache/restore@v6');
    expect(workflow).toContain('actions/cache/save@v6');
    expect(workflow).toContain("steps.geolite2-stage.outputs.geolite2_ready == 'true'");
    expect(workflow).toContain('MaxMind.com');

    const adminDockerfile = readFileSync(resolve(repoRoot, 'apps/admin/admin/Dockerfile'), 'utf8');
    expect(adminDockerfile).not.toContain('packages/node/db');
    expect(adminDockerfile).not.toContain('drizzle');
  });

  it('binds least-privilege admin SSR and admin-api SAs and fails closed on blank or asymmetric admin SA inputs', () => {
    const calls: string[] = [];
    const runner = (args: readonly string[]): string => {
      calls.push(args.join(' '));
      return 'ok';
    };

    expect(() =>
      ensureRuntimeServiceAccountBindings({
        projectId: 'games-424800',
        deployerSa: 'aklapper-deployer@games-424800.iam.gserviceaccount.com',
        adminSa: '   ',
        adminApiSa: 'aklapper-admin-api@games-424800.iam.gserviceaccount.com',
        dryRun: true,
        execGcloud: runner,
      }),
    ).toThrow(/GCP_ADMIN_SERVICE_ACCOUNT/);

    expect(() =>
      ensureRuntimeServiceAccountBindings({
        projectId: 'games-424800',
        deployerSa: 'aklapper-deployer@games-424800.iam.gserviceaccount.com',
        adminSa: 'aklapper-admin@games-424800.iam.gserviceaccount.com',
        dryRun: true,
        execGcloud: runner,
      }),
    ).toThrow(/Both adminSa/);

    ensureRuntimeServiceAccountBindings({
      projectId: 'games-424800',
      projectNumber: '120904484903',
      region: 'us-central1',
      deployerSa: 'aklapper-deployer@games-424800.iam.gserviceaccount.com',
      adminSa: 'aklapper-admin@games-424800.iam.gserviceaccount.com',
      adminApiSa: 'aklapper-admin-api@games-424800.iam.gserviceaccount.com',
      dryRun: false,
      execGcloud: runner,
    });

    const joined = calls.join('\n');
    const adminSecretLines = calls.filter(
      line => line.includes('aklapper-admin@') && line.includes('secretmanager.secretAccessor'),
    );
    expect(adminSecretLines).toEqual([
      'secrets add-iam-policy-binding ADMIN_INTERNAL_AUTH_SECRET --project=games-424800 --member=serviceAccount:aklapper-admin@games-424800.iam.gserviceaccount.com --role=roles/secretmanager.secretAccessor',
      'secrets add-iam-policy-binding INTERNAL_AUTH_SECRET --project=games-424800 --member=serviceAccount:aklapper-admin@games-424800.iam.gserviceaccount.com --role=roles/secretmanager.secretAccessor',
    ]);
    for (const svc of ['admin-api', 'portal-api', 'ai-ask', 'cadence-demo']) {
      expect(joined).toContain(
        `run services add-iam-policy-binding ${svc} --project=games-424800 --region=us-central1 --member=serviceAccount:aklapper-admin@games-424800.iam.gserviceaccount.com --role=roles/run.invoker`,
      );
    }

    const adminApiSecretLines = calls.filter(
      line => line.includes('aklapper-admin-api@') && line.includes('secretmanager.secretAccessor'),
    );
    expect(adminApiSecretLines.join('\n')).toContain('ADMIN_DATABASE_URL');
    expect(adminApiSecretLines.join('\n')).toContain('ADMIN_INTERNAL_AUTH_SECRET');
    expect(adminApiSecretLines.join('\n')).toContain('TOTP_ENCRYPTION_KEY');
    expect(adminApiSecretLines.join('\n')).toContain('ANALYTICS_DAILY_SALT');
    expect(adminApiSecretLines.join('\n')).toContain('DOSSIER_PRIVACY_DENYLIST');
    expect(adminApiSecretLines.join('\n')).toContain('QDRANT_API_KEY');
    expect(adminApiSecretLines.join('\n')).toContain('AGENSI_API_KEY');
    expect(adminApiSecretLines.join('\n')).not.toContain(' DATABASE_URL ');
    expect(joined).toContain(
      'run services add-iam-policy-binding ai-ask --project=games-424800 --region=us-central1 --member=serviceAccount:aklapper-admin-api@games-424800.iam.gserviceaccount.com --role=roles/run.invoker',
    );
    expect(joined).not.toContain(
      'projects add-iam-policy-binding games-424800 --member=serviceAccount:aklapper-admin@',
    );
    expect(joined).not.toContain(
      'projects add-iam-policy-binding games-424800 --member=serviceAccount:aklapper-admin-api@',
    );
  });

  it('isolates RESEND_API_KEY to ai-ask SA, revokes legacy runtime SA project secretAccessor, and binds queue-level Cloud Tasks enqueuer', () => {
    const calls: string[] = [];
    const runner = (args: readonly string[]): string => {
      calls.push(args.join(' '));
      if (args[0] === 'tasks' && args[1] === 'queues' && args[2] === 'describe') {
        throw new Error('NOT_FOUND');
      }
      return 'ok';
    };

    ensureRuntimeServiceAccountBindings({
      projectId: 'games-424800',
      projectNumber: '120904484903',
      region: 'us-central1',
      deployerSa: 'aklapper-deployer@games-424800.iam.gserviceaccount.com',
      runtimeSa: 'aklapper-cloudrun@games-424800.iam.gserviceaccount.com',
      portalApiSa: 'aklapper-portal-api@games-424800.iam.gserviceaccount.com',
      aiAskSa: 'aklapper-ai-ask@games-424800.iam.gserviceaccount.com',
      tasksInvokerSa: 'aklapper-tasks-invoker@games-424800.iam.gserviceaccount.com',
      cloudTasksQueue: 'contact-thank-you-email',
      dryRun: false,
      execGcloud: runner,
    });

    const joined = calls.join('\n');

    // Legacy cadence-demo runtime SA receives per-secret non-Resend bindings and revokes project-level secretAccessor.
    const runtimeSecretLines = calls.filter(
      line => line.includes('aklapper-cloudrun@') && line.includes('secretmanager.secretAccessor'),
    );
    expect(runtimeSecretLines.join('\n')).toContain('secrets add-iam-policy-binding DATABASE_URL');
    expect(runtimeSecretLines.join('\n')).toContain(
      'secrets add-iam-policy-binding INTERNAL_AUTH_SECRET',
    );
    expect(runtimeSecretLines.join('\n')).not.toContain('RESEND_API_KEY');
    expect(joined).toContain(
      'projects remove-iam-policy-binding games-424800 --member=serviceAccount:aklapper-cloudrun@games-424800.iam.gserviceaccount.com --role=roles/secretmanager.secretAccessor --condition=None',
    );
    expect(joined).not.toContain(
      'projects add-iam-policy-binding games-424800 --member=serviceAccount:aklapper-cloudrun@games-424800.iam.gserviceaccount.com --role=roles/secretmanager.secretAccessor',
    );

    // Dedicated ai-ask SA owns RESEND_API_KEY + Vertex AI user role.
    const aiAskSecretLines = calls.filter(
      line => line.includes('aklapper-ai-ask@') && line.includes('secretmanager.secretAccessor'),
    );
    expect(aiAskSecretLines.join('\n')).toContain('secrets add-iam-policy-binding DATABASE_URL');
    expect(aiAskSecretLines.join('\n')).toContain(
      'secrets add-iam-policy-binding INTERNAL_AUTH_SECRET',
    );
    expect(aiAskSecretLines.join('\n')).toContain('secrets add-iam-policy-binding RESEND_API_KEY');
    expect(joined).toContain(
      'projects add-iam-policy-binding games-424800 --member=serviceAccount:aklapper-ai-ask@games-424800.iam.gserviceaccount.com --role=roles/aiplatform.user',
    );

    // Tasks invoker SA receives run.invoker on ai-ask ONLY + actAs granted to portalApiSa.
    const invokerRunLines = calls.filter(
      line => line.includes('aklapper-tasks-invoker@') && line.includes('roles/run.invoker'),
    );
    expect(invokerRunLines).toEqual([
      'run services add-iam-policy-binding ai-ask --project=games-424800 --region=us-central1 --member=serviceAccount:aklapper-tasks-invoker@games-424800.iam.gserviceaccount.com --role=roles/run.invoker',
    ]);
    expect(joined).toContain(
      'iam service-accounts add-iam-policy-binding aklapper-tasks-invoker@games-424800.iam.gserviceaccount.com --project=games-424800 --role=roles/iam.serviceAccountUser --member=serviceAccount:aklapper-portal-api@games-424800.iam.gserviceaccount.com',
    );

    // Cloud Tasks queue created with bounded rates + retry horizon, and portalApiSa gets queue-level enqueuer only (zero project-level bindings).
    expect(joined).toContain(
      'tasks queues create contact-thank-you-email --project=games-424800 --location=us-central1 --max-dispatches-per-second=1 --max-concurrent-dispatches=2 --max-attempts=6 --max-retry-duration=72000s',
    );
    expect(joined).toContain(
      'tasks queues add-iam-policy-binding contact-thank-you-email --project=games-424800 --location=us-central1 --member=serviceAccount:aklapper-portal-api@games-424800.iam.gserviceaccount.com --role=roles/cloudtasks.enqueuer',
    );
    expect(joined).not.toContain(
      'projects add-iam-policy-binding games-424800 --member=serviceAccount:aklapper-portal-api@',
    );
  });

  it('binds migrator SA to per-secret DATABASE_URL and present optional secrets, retains deployer serviceAccountUser, and revokes project-level secretAccessor strictly afterward', () => {
    expect(MIGRATOR_SA_REQUIRED_SECRETS).toEqual(['DATABASE_URL']);
    expect(MIGRATOR_SA_OPTIONAL_SECRETS).toEqual(['DOSSIER_PRIVACY_DENYLIST', 'ADMIN_PASSWORD']);

    const calls: string[] = [];
    ensureRuntimeServiceAccountBindings({
      projectId: 'games-424800',
      region: 'us-central1',
      deployerSa: 'aklapper-deployer@games-424800.iam.gserviceaccount.com',
      migratorSa: 'aklapper-migrator@games-424800.iam.gserviceaccount.com',
      dryRun: false,
      execGcloud: args => {
        calls.push(args.join(' '));
        return 'ok';
      },
    });

    const joined = calls.join('\n');
    expect(joined).toContain(
      'iam service-accounts add-iam-policy-binding aklapper-migrator@games-424800.iam.gserviceaccount.com --project=games-424800 --role=roles/iam.serviceAccountUser --member=serviceAccount:aklapper-deployer@games-424800.iam.gserviceaccount.com',
    );

    const migratorSecretGrants = calls.filter(
      line =>
        line.startsWith('secrets add-iam-policy-binding ') &&
        line.includes('aklapper-migrator@games-424800.iam.gserviceaccount.com') &&
        line.includes('--role=roles/secretmanager.secretAccessor'),
    );
    expect(migratorSecretGrants).toEqual([
      'secrets add-iam-policy-binding DATABASE_URL --project=games-424800 --member=serviceAccount:aklapper-migrator@games-424800.iam.gserviceaccount.com --role=roles/secretmanager.secretAccessor',
      'secrets add-iam-policy-binding DOSSIER_PRIVACY_DENYLIST --project=games-424800 --member=serviceAccount:aklapper-migrator@games-424800.iam.gserviceaccount.com --role=roles/secretmanager.secretAccessor',
      'secrets add-iam-policy-binding ADMIN_PASSWORD --project=games-424800 --member=serviceAccount:aklapper-migrator@games-424800.iam.gserviceaccount.com --role=roles/secretmanager.secretAccessor',
    ]);

    expect(
      calls.filter(
        line => line.includes('aklapper-migrator@') && line.includes('roles/run.invoker'),
      ),
    ).toEqual([]);
    expect(joined).not.toContain(
      'projects add-iam-policy-binding games-424800 --member=serviceAccount:aklapper-migrator@games-424800.iam.gserviceaccount.com --role=roles/secretmanager.secretAccessor',
    );

    const revokeCmd =
      'projects remove-iam-policy-binding games-424800 --member=serviceAccount:aklapper-migrator@games-424800.iam.gserviceaccount.com --role=roles/secretmanager.secretAccessor --condition=None';
    const revokeIndex = calls.indexOf(revokeCmd);
    expect(revokeIndex).toBeGreaterThan(-1);
    for (const grantCmd of migratorSecretGrants) {
      expect(calls.indexOf(grantCmd)).toBeLessThan(revokeIndex);
    }
  });

  it('skips absent optional migrator secrets cleanly and omits all migrator IAM calls when migratorSa is blank', () => {
    const calls: string[] = [];
    const logs: string[] = [];
    const logSpy = vi.spyOn(console, 'log').mockImplementation((msg: unknown) => {
      logs.push(String(msg));
    });
    try {
      ensureRuntimeServiceAccountBindings({
        projectId: 'games-424800',
        region: 'us-central1',
        deployerSa: 'aklapper-deployer@games-424800.iam.gserviceaccount.com',
        migratorSa: 'aklapper-migrator@games-424800.iam.gserviceaccount.com',
        dryRun: false,
        execGcloud: args => {
          calls.push(args.join(' '));
          if (
            args[0] === 'secrets' &&
            args[1] === 'describe' &&
            (args[2] === 'DOSSIER_PRIVACY_DENYLIST' || args[2] === 'ADMIN_PASSWORD')
          ) {
            throw new Error('NOT_FOUND');
          }
          return 'ok';
        },
      });
    } finally {
      logSpy.mockRestore();
    }

    const migratorSecretGrants = calls.filter(
      line =>
        line.startsWith('secrets add-iam-policy-binding ') &&
        line.includes('aklapper-migrator@games-424800.iam.gserviceaccount.com') &&
        line.includes('--role=roles/secretmanager.secretAccessor'),
    );
    expect(migratorSecretGrants).toEqual([
      'secrets add-iam-policy-binding DATABASE_URL --project=games-424800 --member=serviceAccount:aklapper-migrator@games-424800.iam.gserviceaccount.com --role=roles/secretmanager.secretAccessor',
    ]);
    expect(calls.join('\n')).not.toContain(
      'projects add-iam-policy-binding games-424800 --member=serviceAccount:aklapper-migrator@',
    );
    expect(logs.join('\n')).toContain(
      'Skipping optional secret IAM binding for absent secret "DOSSIER_PRIVACY_DENYLIST" in project games-424800.',
    );
    expect(logs.join('\n')).toContain(
      'Skipping optional secret IAM binding for absent secret "ADMIN_PASSWORD" in project games-424800.',
    );

    const blankMigratorCalls: string[] = [];
    ensureRuntimeServiceAccountBindings({
      projectId: 'games-424800',
      region: 'us-central1',
      deployerSa: 'aklapper-deployer@games-424800.iam.gserviceaccount.com',
      migratorSa: '   ',
      dryRun: false,
      execGcloud: args => {
        blankMigratorCalls.push(args.join(' '));
        return 'ok';
      },
    });
    expect(
      blankMigratorCalls.filter(
        line =>
          line.startsWith('secrets add-iam-policy-binding ') ||
          line.startsWith('iam service-accounts add-iam-policy-binding ') ||
          line.startsWith('projects remove-iam-policy-binding '),
      ),
    ).toEqual([]);
  });

  it('handles idempotent migrator revocation, fails closed on unexpected revocation errors, and aborts before revocation on required secret failure', () => {
    const logs: string[] = [];
    const logSpy = vi.spyOn(console, 'log').mockImplementation((msg: unknown) => {
      logs.push(String(msg));
    });
    try {
      ensureRuntimeServiceAccountBindings({
        projectId: 'games-424800',
        region: 'us-central1',
        deployerSa: 'aklapper-deployer@games-424800.iam.gserviceaccount.com',
        migratorSa: 'aklapper-migrator@games-424800.iam.gserviceaccount.com',
        dryRun: false,
        execGcloud: args => {
          if (args[0] === 'projects' && args[1] === 'remove-iam-policy-binding') {
            throw new Error('Policy binding not found');
          }
          return 'ok';
        },
      });
    } finally {
      logSpy.mockRestore();
    }
    expect(logs.join('\n')).toContain(
      'Project IAM binding roles/secretmanager.secretAccessor for serviceAccount:aklapper-migrator@games-424800.iam.gserviceaccount.com already absent on games-424800.',
    );

    expect(() =>
      ensureRuntimeServiceAccountBindings({
        projectId: 'games-424800',
        region: 'us-central1',
        deployerSa: 'aklapper-deployer@games-424800.iam.gserviceaccount.com',
        migratorSa: 'aklapper-migrator@games-424800.iam.gserviceaccount.com',
        dryRun: false,
        execGcloud: args => {
          if (args[0] === 'projects' && args[1] === 'remove-iam-policy-binding') {
            throw new Error('PERMISSION_DENIED');
          }
          return 'ok';
        },
      }),
    ).toThrow(/PERMISSION_DENIED/);

    const partialCalls: string[] = [];
    expect(() =>
      ensureRuntimeServiceAccountBindings({
        projectId: 'games-424800',
        region: 'us-central1',
        deployerSa: 'aklapper-deployer@games-424800.iam.gserviceaccount.com',
        migratorSa: 'aklapper-migrator@games-424800.iam.gserviceaccount.com',
        dryRun: false,
        execGcloud: args => {
          partialCalls.push(args.join(' '));
          if (
            args[0] === 'secrets' &&
            args[1] === 'add-iam-policy-binding' &&
            args[2] === 'DATABASE_URL'
          ) {
            throw new Error('NOT_FOUND');
          }
          return 'ok';
        },
      }),
    ).toThrow(/NOT_FOUND/);
    expect(
      partialCalls.filter(
        line =>
          line.startsWith('projects remove-iam-policy-binding ') &&
          line.includes('aklapper-migrator@games-424800.iam.gserviceaccount.com'),
      ),
    ).toEqual([]);
  });

  it('logs dry-run per-secret grants and project revocation for migrator SA without executing gcloud', () => {
    const runner = vi.fn<(args: readonly string[], input?: string) => string>(() => 'ok');
    const logs: string[] = [];
    const logSpy = vi.spyOn(console, 'log').mockImplementation((msg: unknown) => {
      logs.push(String(msg));
    });
    try {
      ensureRuntimeServiceAccountBindings({
        projectId: 'games-424800',
        region: 'us-central1',
        deployerSa: 'aklapper-deployer@games-424800.iam.gserviceaccount.com',
        migratorSa: 'aklapper-migrator@games-424800.iam.gserviceaccount.com',
        dryRun: true,
        execGcloud: runner,
      });
    } finally {
      logSpy.mockRestore();
    }

    expect(runner).not.toHaveBeenCalled();
    const dryRunOutput = logs.join('\n');
    expect(dryRunOutput).toContain(
      '[dry-run] Would grant roles/iam.serviceAccountUser on service account aklapper-migrator@games-424800.iam.gserviceaccount.com (games-424800) to serviceAccount:aklapper-deployer@games-424800.iam.gserviceaccount.com.',
    );
    expect(dryRunOutput).toContain(
      '[dry-run] Would grant roles/secretmanager.secretAccessor on secret DATABASE_URL (games-424800) to serviceAccount:aklapper-migrator@games-424800.iam.gserviceaccount.com.',
    );
    expect(dryRunOutput).toContain(
      '[dry-run] Would grant roles/secretmanager.secretAccessor on secret DOSSIER_PRIVACY_DENYLIST (games-424800) if present to serviceAccount:aklapper-migrator@games-424800.iam.gserviceaccount.com.',
    );
    expect(dryRunOutput).toContain(
      '[dry-run] Would grant roles/secretmanager.secretAccessor on secret ADMIN_PASSWORD (games-424800) if present to serviceAccount:aklapper-migrator@games-424800.iam.gserviceaccount.com.',
    );
    expect(dryRunOutput).toContain(
      '[dry-run] Would revoke roles/secretmanager.secretAccessor on project games-424800 from serviceAccount:aklapper-migrator@games-424800.iam.gserviceaccount.com.',
    );

    const blankLogs: string[] = [];
    const blankLogSpy = vi.spyOn(console, 'log').mockImplementation((msg: unknown) => {
      blankLogs.push(String(msg));
    });
    try {
      ensureRuntimeServiceAccountBindings({
        projectId: 'games-424800',
        region: 'us-central1',
        deployerSa: 'aklapper-deployer@games-424800.iam.gserviceaccount.com',
        migratorSa: '   ',
        dryRun: true,
        execGcloud: runner,
      });
    } finally {
      blankLogSpy.mockRestore();
    }

    expect(runner).not.toHaveBeenCalled();
    expect(blankLogs.join('\n')).not.toContain('secretmanager.secretAccessor');
    expect(blankLogs.join('\n')).not.toContain('migrator');
  });

  it('excludes unrelated runtime and role-provisioning secrets from migrator SA across a full multi-SA bootstrap', () => {
    const calls: string[] = [];
    ensureRuntimeServiceAccountBindings({
      projectId: 'games-424800',
      projectNumber: '120904484903',
      region: 'us-central1',
      deployerSa: 'aklapper-deployer@games-424800.iam.gserviceaccount.com',
      runtimeSa: 'aklapper-cloudrun@games-424800.iam.gserviceaccount.com',
      portalSa: 'aklapper-portal@games-424800.iam.gserviceaccount.com',
      portalApiSa: 'aklapper-portal-api@games-424800.iam.gserviceaccount.com',
      adminSa: 'aklapper-admin@games-424800.iam.gserviceaccount.com',
      adminApiSa: 'aklapper-admin-api@games-424800.iam.gserviceaccount.com',
      aiAskSa: 'aklapper-ai-ask@games-424800.iam.gserviceaccount.com',
      tasksInvokerSa: 'aklapper-tasks-invoker@games-424800.iam.gserviceaccount.com',
      migratorSa: 'aklapper-migrator@games-424800.iam.gserviceaccount.com',
      dryRun: false,
      execGcloud: args => {
        calls.push(args.join(' '));
        return 'ok';
      },
    });

    const migratorSecretLines = calls
      .filter(
        line =>
          line.startsWith('secrets add-iam-policy-binding ') &&
          line.includes('aklapper-migrator@games-424800.iam.gserviceaccount.com'),
      )
      .join('\n');

    const excludedSecrets = [
      'RESEND_API_KEY',
      'PORTAL_DATABASE_URL',
      'ADMIN_DATABASE_URL',
      'INTERNAL_AUTH_SECRET',
      'ADMIN_INTERNAL_AUTH_SECRET',
      'TOTP_ENCRYPTION_KEY',
      'ANALYTICS_DAILY_SALT',
      'QDRANT_API_KEY',
      'AGENSI_API_KEY',
      'AI_PRIVACY_DENYLIST',
    ];
    for (const secretId of excludedSecrets) {
      expect(migratorSecretLines).not.toContain(`secrets add-iam-policy-binding ${secretId} `);
    }
    expect(calls.join('\n')).not.toContain(
      'projects add-iam-policy-binding games-424800 --member=serviceAccount:aklapper-migrator@',
    );
  });
});
