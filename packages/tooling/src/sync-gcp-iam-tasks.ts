import {
  addCloudRunServiceBinding,
  addCloudTasksQueueBinding,
  addProjectBinding,
  addSecretBinding,
  addServiceAccountBinding,
  ensureCloudTasksQueue,
  removeProjectIamBinding,
  type GcloudExecRunner,
} from './sync-gcp-iam-primitives.ts';

export const DEFAULT_CONTACT_EMAIL_TASKS_QUEUE = 'contact-thank-you-email';

export const AI_ASK_SA_REQUIRED_SECRETS = ['DATABASE_URL', 'INTERNAL_AUTH_SECRET'] as const;
export const AI_ASK_SA_OPTIONAL_SECRETS = [
  'QDRANT_API_KEY',
  'AI_PRIVACY_DENYLIST',
  'DOSSIER_PRIVACY_DENYLIST',
  'RESEND_API_KEY',
] as const;

export const CADENCE_DEMO_SA_REQUIRED_SECRETS = ['DATABASE_URL', 'INTERNAL_AUTH_SECRET'] as const;
export const CADENCE_DEMO_SA_OPTIONAL_SECRETS = [
  'QDRANT_API_KEY',
  'AI_PRIVACY_DENYLIST',
  'DOSSIER_PRIVACY_DENYLIST',
] as const;

export interface ContactEmailTasksIamContext {
  readonly projectId: string;
  readonly region: string;
  readonly deployerSa: string;
  readonly runtimeSa?: string;
  readonly aiAskSa?: string;
  readonly tasksInvokerSa?: string;
  readonly portalApiSa?: string;
  readonly cloudTasksQueue?: string;
  readonly dryRun: boolean;
  readonly execGcloud: GcloudExecRunner;
}

function bindPerSecretAccess(
  context: {
    readonly projectId: string;
    readonly dryRun: boolean;
    readonly execGcloud: GcloudExecRunner;
  },
  serviceAccount: string,
  requiredSecrets: readonly string[],
  optionalSecrets: readonly string[],
): void {
  const member = `serviceAccount:${serviceAccount}`;
  for (const secretId of requiredSecrets) {
    addSecretBinding(
      context.projectId,
      secretId,
      member,
      'roles/secretmanager.secretAccessor',
      context.dryRun,
      context.execGcloud,
    );
  }
  for (const secretId of optionalSecrets) {
    addSecretBinding(
      context.projectId,
      secretId,
      member,
      'roles/secretmanager.secretAccessor',
      context.dryRun,
      context.execGcloud,
      { optional: true },
    );
  }
}

function ensureServiceAccountExists(
  projectId: string,
  saEmail: string,
  displayName: string,
  dryRun: boolean,
  execGcloud: GcloudExecRunner,
): void {
  const accountId = saEmail.split('@')[0]?.trim() ?? '';
  if (!accountId || !saEmail.endsWith(`@${projectId}.iam.gserviceaccount.com`)) {
    return;
  }
  if (dryRun) {
    console.log(`[dry-run] Would ensure service account ${saEmail} exists in ${projectId}.`);
    return;
  }
  try {
    execGcloud(['iam', 'service-accounts', 'describe', saEmail, `--project=${projectId}`]);
    return;
  } catch (err) {
    const message = err instanceof Error ? err.message : String(err);
    if (!/NOT_FOUND|Unknown service account|does not exist/i.test(message)) {
      throw err;
    }
  }
  execGcloud([
    'iam',
    'service-accounts',
    'create',
    accountId,
    `--project=${projectId}`,
    `--display-name=${displayName}`,
  ]);
}

export function ensureContactEmailAndAiAskBindings(context: ContactEmailTasksIamContext): void {
  const { projectId, region, deployerSa, dryRun, execGcloud } = context;

  const normalizedRuntimeSa = context.runtimeSa?.trim();
  if (normalizedRuntimeSa) {
    for (const role of ['roles/run.invoker', 'roles/aiplatform.user']) {
      addProjectBinding(
        projectId,
        `serviceAccount:${normalizedRuntimeSa}`,
        role,
        dryRun,
        execGcloud,
      );
    }
    addServiceAccountBinding(
      projectId,
      normalizedRuntimeSa,
      'roles/iam.serviceAccountUser',
      `serviceAccount:${deployerSa}`,
      dryRun,
      execGcloud,
    );
    bindPerSecretAccess(
      context,
      normalizedRuntimeSa,
      CADENCE_DEMO_SA_REQUIRED_SECRETS,
      CADENCE_DEMO_SA_OPTIONAL_SECRETS,
    );
    removeProjectIamBinding(
      projectId,
      `serviceAccount:${normalizedRuntimeSa}`,
      'roles/secretmanager.secretAccessor',
      dryRun,
      execGcloud,
    );
  }

  const normalizedAiAskSa = context.aiAskSa?.trim();
  if (normalizedAiAskSa) {
    ensureServiceAccountExists(
      projectId,
      normalizedAiAskSa,
      'aklapper ai-ask Cloud Run runtime',
      dryRun,
      execGcloud,
    );
    addServiceAccountBinding(
      projectId,
      normalizedAiAskSa,
      'roles/iam.serviceAccountUser',
      `serviceAccount:${deployerSa}`,
      dryRun,
      execGcloud,
    );
    addProjectBinding(
      projectId,
      `serviceAccount:${normalizedAiAskSa}`,
      'roles/aiplatform.user',
      dryRun,
      execGcloud,
    );
    bindPerSecretAccess(
      context,
      normalizedAiAskSa,
      AI_ASK_SA_REQUIRED_SECRETS,
      AI_ASK_SA_OPTIONAL_SECRETS,
    );
  }

  const normalizedTasksInvokerSa = context.tasksInvokerSa?.trim();
  const normalizedPortalApiSa = context.portalApiSa?.trim();
  if (normalizedTasksInvokerSa) {
    ensureServiceAccountExists(
      projectId,
      normalizedTasksInvokerSa,
      'aklapper Cloud Tasks OIDC invoker for ai-ask',
      dryRun,
      execGcloud,
    );
    addCloudRunServiceBinding(
      projectId,
      region,
      'ai-ask',
      `serviceAccount:${normalizedTasksInvokerSa}`,
      'roles/run.invoker',
      dryRun,
      execGcloud,
      { optional: true },
    );
    if (normalizedPortalApiSa) {
      addServiceAccountBinding(
        projectId,
        normalizedTasksInvokerSa,
        'roles/iam.serviceAccountUser',
        `serviceAccount:${normalizedPortalApiSa}`,
        dryRun,
        execGcloud,
      );
    }
  }

  const queueName = context.cloudTasksQueue?.trim() || DEFAULT_CONTACT_EMAIL_TASKS_QUEUE;
  if (normalizedPortalApiSa && (normalizedTasksInvokerSa || context.cloudTasksQueue?.trim())) {
    ensureCloudTasksQueue(projectId, region, queueName, dryRun, execGcloud);
    addCloudTasksQueueBinding(
      projectId,
      region,
      queueName,
      `serviceAccount:${normalizedPortalApiSa}`,
      'roles/cloudtasks.enqueuer',
      dryRun,
      execGcloud,
    );
  }
}
