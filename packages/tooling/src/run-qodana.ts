import { spawnSync } from 'node:child_process';
import process from 'node:process';

interface QodanaTarget {
  readonly config: string;
  readonly resultsDir: string;
  readonly port: number;
}

const QODANA_TARGETS: Readonly<Record<string, QodanaTarget>> = {
  js: {
    config: 'qodana.yaml',
    resultsDir: './reports/qodana-js',
    port: 8080,
  },
  'qodana.yaml': {
    config: 'qodana.yaml',
    resultsDir: './reports/qodana-js',
    port: 8080,
  },
  go: {
    config: 'qodana-go.yaml',
    resultsDir: './reports/qodana-go',
    port: 8081,
  },
  'qodana-go.yaml': {
    config: 'qodana-go.yaml',
    resultsDir: './reports/qodana-go',
    port: 8081,
  },
};

function printUsage(): void {
  process.stderr.write(
    [
      'Usage: pnpm qodana <js|go> [extra qodana scan flags...]',
      '',
      'Targets:',
      '  js  Run jetbrains/qodana-js (qodana.yaml -> ./reports/qodana-js, port 8080)',
      '  go  Run jetbrains/qodana-go (qodana-go.yaml -> ./reports/qodana-go, port 8081)',
      '',
    ].join('\n'),
  );
}

function main(): void {
  const [targetArg, ...extraArgs] = process.argv.slice(2);
  if (!targetArg || targetArg === '-h' || targetArg === '--help') {
    printUsage();
    process.exit(targetArg ? 0 : 1);
  }

  const target = QODANA_TARGETS[targetArg];
  if (!target) {
    process.stderr.write(`Unknown Qodana target: "${targetArg}"\n\n`);
    printUsage();
    process.exit(1);
  }

  const hasCustomPort = extraArgs.some(
    arg => arg === '--show-report-port' || arg.startsWith('--show-report-port='),
  );
  const hasWithinDocker = extraArgs.some(
    arg => arg === '--within-docker' || arg.startsWith('--within-docker='),
  );
  const args = [
    'scan',
    '--config',
    target.config,
    '--results-dir',
    target.resultsDir,
    ...(hasWithinDocker ? [] : ['--within-docker=false']),
    '--show-report',
    ...(hasCustomPort ? [] : ['--show-report-port', String(target.port)]),
    ...extraArgs,
  ];

  const result = spawnSync('qodana', args, { stdio: 'inherit' });
  if (result.error) {
    process.stderr.write(`Failed to launch qodana: ${result.error.message}\n`);
    process.exit(1);
  }
  process.exit(result.status ?? 1);
}

main();
