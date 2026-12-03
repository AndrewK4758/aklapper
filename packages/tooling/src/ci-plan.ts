import { execFileSync } from 'node:child_process';
import { appendFileSync, mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

export interface DockerServiceSpec {
  readonly service: string;
  readonly project: string;
  readonly dockerfile: string;
  readonly runtime: 'cloud-run' | 'cloud-run-job';
}

export const DOCKER_SERVICES: readonly DockerServiceSpec[] = [
  {
    service: 'portal',
    project: 'portal',
    dockerfile: 'apps/portal/portal/Dockerfile',
    runtime: 'cloud-run',
  },
  {
    service: 'admin',
    project: 'admin',
    dockerfile: 'apps/admin/admin/Dockerfile',
    runtime: 'cloud-run',
  },
  {
    service: 'portal-api',
    project: 'go-portal-api',
    dockerfile: 'apis/go/portal-api/portal-api/Dockerfile',
    runtime: 'cloud-run',
  },
  {
    service: 'admin-api',
    project: 'go-admin-api',
    dockerfile: 'apis/go/admin-api/admin-api/Dockerfile',
    runtime: 'cloud-run',
  },
  {
    service: 'cadence-demo',
    project: 'go-cadence-demo',
    dockerfile: 'apis/go/cadence-demo/cadence-demo/Dockerfile',
    runtime: 'cloud-run',
  },
  {
    service: 'ai-ask',
    project: 'go-ai-ask',
    dockerfile: 'apis/go/ai-ask/ai-ask/Dockerfile',
    runtime: 'cloud-run',
  },
  {
    service: 'db-migrate',
    project: 'node-db',
    dockerfile: 'packages/node/db/Dockerfile.migrate',
    runtime: 'cloud-run-job',
  },
] as const;

const PLAYWRIGHT_APP_MAP: Readonly<Record<string, string>> = {
  'portal-e2e': 'portal',
  'admin-e2e': 'admin',
};

const DB_BACKED_TEST_PROJECTS = new Set(['node-db', 'go-kit', 'go-portal-api', 'go-admin-api']);
const DB_BACKED_API_E2E_PROJECTS = new Set([
  'go-ai-ask-e2e',
  'go-portal-api-e2e',
  'go-admin-api-e2e',
  'go-cadence-demo-e2e',
]);
const GO_DEPENDENT_NON_GO_PROJECTS = new Set(['node-db', 'tooling', 'admin-e2e']);
const PROTO_EXACT_PATHS = new Set(['buf.yaml', 'buf.gen.yaml']);
const PROTO_PATH_PREFIXES = [
  'proto/',
  'packages/go/kit/gen/',
  'packages/node/runtime/src/grpc/gen/',
] as const;

export function isProtoCheckTriggerPath(filePath: string): boolean {
  const normalized = filePath.replaceAll('\\', '/').replace(/^\.\//, '');
  if (PROTO_EXACT_PATHS.has(normalized)) {
    return true;
  }
  return PROTO_PATH_PREFIXES.some(prefix => normalized.startsWith(prefix));
}

export interface CiPlanInput {
  readonly runAll: boolean;
  readonly base?: string;
  readonly head?: string;
  readonly affectedAll: readonly string[];
  readonly lintProjects: readonly string[];
  readonly typecheckProjects: readonly string[];
  readonly buildProjects: readonly string[];
  readonly testProjects: readonly string[];
  readonly e2eProjects: readonly string[];
  readonly migrateDb?: boolean;
  readonly changedFiles?: readonly string[];
}

export interface CiPlanOutput {
  readonly runAll: boolean;
  readonly base: string;
  readonly head: string;
  readonly hasProtoCheck: boolean;
  readonly hasLint: boolean;
  readonly hasTypecheck: boolean;
  readonly hasBuild: boolean;
  readonly hasTest: boolean;
  readonly hasApiE2e: boolean;
  readonly hasPlaywright: boolean;
  readonly hasDocker: boolean;
  readonly hasDbMigration: boolean;
  readonly hasDbMigrateImage: boolean;
  readonly needsGo: boolean;
  readonly needsTestDb: boolean;
  readonly needsApiE2eDb: boolean;
  readonly playwrightApps: readonly string[];
  readonly playwrightBuildProjects: readonly string[];
  readonly apiE2eProjects: readonly string[];
  readonly dockerServices: readonly DockerServiceSpec[];
  readonly cloudRunServices: readonly string[];
}

export function buildCiPlan(input: CiPlanInput): CiPlanOutput {
  const affectedSet = new Set(input.affectedAll);
  const playwrightApps = Object.keys(PLAYWRIGHT_APP_MAP).filter(app =>
    input.e2eProjects.includes(app),
  );
  const playwrightBuildProjects = playwrightApps
    .map(app => PLAYWRIGHT_APP_MAP[app])
    .filter((project): project is string => Boolean(project));
  const apiE2eProjects = input.e2eProjects.filter(project => !(project in PLAYWRIGHT_APP_MAP));

  const hasDbMigration = Boolean(input.runAll || affectedSet.has('node-db'));
  const shouldBuildDbMigrate = Boolean(
    input.runAll ||
    affectedSet.has('node-db') ||
    affectedSet.has('go-kit') ||
    (input.migrateDb && hasDbMigration),
  );

  const dockerServices = DOCKER_SERVICES.filter(spec => {
    if (input.runAll) {
      return true;
    }
    if (spec.service === 'db-migrate') {
      return shouldBuildDbMigrate;
    }
    return affectedSet.has(spec.project);
  });

  const cloudRunServices = dockerServices
    .filter(spec => spec.runtime === 'cloud-run')
    .map(spec => spec.service);

  const hasDbMigrateImage = dockerServices.some(spec => spec.service === 'db-migrate');

  const needsGo = input.affectedAll.some(
    project => project.startsWith('go-') || GO_DEPENDENT_NON_GO_PROJECTS.has(project),
  );
  const needsTestDb = input.testProjects.some(project => DB_BACKED_TEST_PROJECTS.has(project));
  const needsApiE2eDb = apiE2eProjects.some(project => DB_BACKED_API_E2E_PROJECTS.has(project));
  const hasProtoCheck = Boolean(
    input.runAll ||
    input.changedFiles === undefined ||
    input.changedFiles.some(isProtoCheckTriggerPath),
  );

  return {
    runAll: input.runAll,
    base: input.base ?? '',
    head: input.head ?? 'HEAD',
    hasProtoCheck,
    hasLint: input.lintProjects.length > 0,
    hasTypecheck: input.typecheckProjects.length > 0,
    hasBuild: input.buildProjects.length > 0 || playwrightBuildProjects.length > 0,
    hasTest: input.testProjects.length > 0,
    hasApiE2e: apiE2eProjects.length > 0,
    hasPlaywright: playwrightApps.length > 0,
    hasDocker: dockerServices.length > 0,
    hasDbMigration,
    hasDbMigrateImage,
    needsGo,
    needsTestDb,
    needsApiE2eDb,
    playwrightApps,
    playwrightBuildProjects,
    apiE2eProjects,
    dockerServices,
    cloudRunServices,
  };
}

export function formatGithubOutputs(plan: CiPlanOutput): Record<string, string> {
  return {
    run_all: String(plan.runAll),
    base: plan.base,
    head: plan.head,
    has_proto_check: String(plan.hasProtoCheck),
    has_lint: String(plan.hasLint),
    has_typecheck: String(plan.hasTypecheck),
    has_build: String(plan.hasBuild),
    has_test: String(plan.hasTest),
    has_api_e2e: String(plan.hasApiE2e),
    has_playwright: String(plan.hasPlaywright),
    has_docker: String(plan.hasDocker),
    has_db_migration: String(plan.hasDbMigration),
    has_db_migrate_image: String(plan.hasDbMigrateImage),
    needs_go: String(plan.needsGo),
    needs_test_db: String(plan.needsTestDb),
    needs_api_e2e_db: String(plan.needsApiE2eDb),
    playwright_apps_json: JSON.stringify(plan.playwrightApps),
    playwright_build_projects: plan.playwrightBuildProjects.join(','),
    api_e2e_projects: plan.apiE2eProjects.join(','),
    docker_matrix_json: JSON.stringify(plan.dockerServices),
    cloud_run_services_json: JSON.stringify(plan.cloudRunServices),
    has_cloud_run: String(plan.cloudRunServices.length > 0),
  };
}

export interface ParsedCiPlanCliArgs {
  readonly runAll: boolean;
  readonly base?: string;
  readonly head?: string;
  readonly migrateDb?: boolean;
}

export function parseCiPlanCliArgs(argv: readonly string[]): ParsedCiPlanCliArgs {
  let runAll = false;
  let base: string | undefined;
  let head: string | undefined;
  let migrateDb: boolean | undefined;

  for (let i = 0; i < argv.length; i += 1) {
    const token = argv[i];
    if (token === '--all') {
      runAll = true;
    } else if (token === '--base') {
      base = argv[i + 1];
      i += 1;
    } else if (token?.startsWith('--base=')) {
      base = token.slice('--base='.length);
    } else if (token === '--head') {
      head = argv[i + 1];
      i += 1;
    } else if (token?.startsWith('--head=')) {
      head = token.slice('--head='.length);
    } else if (token === '--migrate-db') {
      migrateDb = true;
    } else if (token?.startsWith('--migrate-db=')) {
      migrateDb = token.slice('--migrate-db='.length) === 'true';
    } else {
      throw new Error(`Unknown ci-plan option: ${String(token)}`);
    }
  }

  return migrateDb !== undefined ? { runAll, base, head, migrateDb } : { runAll, base, head };
}

interface NxGraphNode {
  readonly data?: {
    readonly targets?: Readonly<Record<string, unknown>>;
  };
}

interface NxGraphFile {
  readonly graph?: {
    readonly nodes?: Readonly<Record<string, NxGraphNode>>;
  };
}

function loadNxProjectTargets(): Map<string, ReadonlySet<string>> {
  const tempDir = mkdtempSync(join(tmpdir(), 'aklapper-ci-plan-'));
  const graphFile = join(tempDir, 'graph.json');
  try {
    execFileSync('pnpm', ['exec', 'nx', 'graph', `--file=${graphFile}`], {
      stdio: 'pipe',
      env: {
        ...process.env,
        NX_DAEMON: 'false',
      },
    });
    const parsed = JSON.parse(readFileSync(graphFile, 'utf8')) as NxGraphFile;
    const nodes = parsed.graph?.nodes;
    if (!nodes || typeof nodes !== 'object') {
      throw new Error('Expected graph.nodes object from nx graph output');
    }
    const targetMap = new Map<string, ReadonlySet<string>>();
    for (const [projectName, node] of Object.entries(nodes)) {
      const targets = node?.data?.targets;
      targetMap.set(
        projectName,
        new Set(targets && typeof targets === 'object' ? Object.keys(targets) : []),
      );
    }
    return targetMap;
  } finally {
    rmSync(tempDir, { recursive: true, force: true });
  }
}

function queryNxAffectedProjects(options: { base?: string; head?: string }): string[] {
  const args = ['exec', 'nx', 'show', 'projects', '--json', '--affected'];
  if (options.base) {
    args.push(`--base=${options.base}`);
  }
  if (options.head) {
    args.push(`--head=${options.head}`);
  }

  const raw = execFileSync('pnpm', args, {
    encoding: 'utf8',
    env: {
      ...process.env,
      NX_DAEMON: 'false',
    },
  }).trim();

  if (!raw) {
    return [];
  }
  const parsed: unknown = JSON.parse(raw);
  if (!Array.isArray(parsed)) {
    throw new Error(`Expected JSON array from nx show projects, got: ${raw}`);
  }
  return parsed.filter((item): item is string => typeof item === 'string');
}

function queryChangedFiles(base: string, head: string): readonly string[] | undefined {
  if (!base) {
    return undefined;
  }
  try {
    const raw = execFileSync('git', ['diff', '--name-only', `${base}...${head}`], {
      encoding: 'utf8',
      stdio: ['ignore', 'pipe', 'pipe'],
    }).trim();
    if (!raw) {
      return [];
    }
    return raw
      .split('\n')
      .map(line => line.trim())
      .filter(Boolean);
  } catch {
    // Fail-closed: if git diff cannot resolve base...head, treat changedFiles as unknown so proto-check runs.
    return undefined;
  }
}

function projectsWithTarget(
  projects: readonly string[],
  targetMap: ReadonlyMap<string, ReadonlySet<string>>,
  target: string,
): string[] {
  return projects.filter(project => targetMap.get(project)?.has(target) ?? false);
}

function main(): void {
  const parsed = parseCiPlanCliArgs(process.argv.slice(2));
  const base = parsed.base ?? process.env['NX_BASE']?.trim() ?? '';
  const head = parsed.head ?? process.env['NX_HEAD']?.trim() ?? 'HEAD';
  const runAll = parsed.runAll || !base;

  const targetMap = loadNxProjectTargets();
  const affectedAll = runAll
    ? Array.from(targetMap.keys()).sort()
    : queryNxAffectedProjects({ base: base || undefined, head });
  const lintProjects = projectsWithTarget(affectedAll, targetMap, 'lint');
  const typecheckProjects = projectsWithTarget(affectedAll, targetMap, 'typecheck');
  const buildProjects = projectsWithTarget(affectedAll, targetMap, 'build');
  const testProjects = projectsWithTarget(affectedAll, targetMap, 'test');
  const e2eProjects = projectsWithTarget(affectedAll, targetMap, 'e2e');
  const changedFiles = runAll ? undefined : queryChangedFiles(base, head);

  const plan = buildCiPlan({
    runAll,
    base,
    head,
    affectedAll,
    lintProjects,
    typecheckProjects,
    buildProjects,
    testProjects,
    e2eProjects,
    migrateDb: parsed.migrateDb ?? process.env['INPUT_MIGRATE_DB'] === 'true',
    changedFiles,
  });

  const outputs = formatGithubOutputs(plan);
  const githubOutputPath = process.env['GITHUB_OUTPUT'];
  if (githubOutputPath) {
    const lines = Object.entries(outputs)
      .map(([key, value]) => `${key}=${value}`)
      .join('\n');
    appendFileSync(githubOutputPath, `${lines}\n`, 'utf8');
  }

  const summaryPath = process.env['GITHUB_STEP_SUMMARY'];
  if (summaryPath) {
    const summaryLines = [
      '### Nx Affected Execution Plan',
      `- **Mode:** ${plan.runAll ? 'all projects' : `affected (\`${plan.base.slice(0, 12)}\` → \`${plan.head.slice(0, 12)}\`)`}`,
      `- **Affected projects (${affectedAll.length}):** ${affectedAll.length > 0 ? affectedAll.map(p => `\`${p}\``).join(', ') : '_none_'}`,
      `- **Jobs scheduled:** proto=${plan.hasProtoCheck}, lint=${plan.hasLint}, typecheck=${plan.hasTypecheck}, build=${plan.hasBuild}, test=${plan.hasTest} (pg=${plan.needsTestDb}), api-e2e=${plan.hasApiE2e} (pg=${plan.needsApiE2eDb}), playwright=${plan.playwrightApps.join(', ') || 'none'}, docker=${plan.dockerServices.map(s => s.service).join(', ') || 'none'}`,
      `- **Go toolchain required:** ${plan.needsGo}`,
      '',
    ].join('\n');
    appendFileSync(summaryPath, summaryLines, 'utf8');
  }

  console.log(JSON.stringify(plan, null, 2));
}

if (import.meta.main) {
  main();
}
