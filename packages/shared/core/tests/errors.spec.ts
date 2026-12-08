import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

import { describe, expect, it, vi } from 'vitest';
import { z } from 'zod';

import {
  classifyServerError,
  enforcePublicErrorBoundary,
  scrubSensitiveText,
  StreamDeadlineError,
  type BoundaryFaultEvent,
} from '../src/error-classification.ts';
import {
  ADMIN_ROUTE_PATHS,
  AppErrorCodeSchema,
  createPublicAppError,
  extractPrivacySanitizationFindings,
  isPortalNavigableRoutePath,
  isPublicAppError,
  isStreamResult,
  PORTAL_NAVIGABLE_ROUTE_PATHS,
  PORTAL_ROUTE_PATHS,
  PublicAppErrorSchema,
  type ContactActionResult,
  type PublicAppError,
  type StreamResult,
} from '../src/index.ts';

describe('@aklapper/core error contracts and server error classification', () => {
  it('classifies wrapped DrizzleQueryError causes, AggregateError, pg connection messages, timeouts, constraints, and unknown errors accurately', () => {
    const context = { correlationId: 'req-001', source: 'portal.menu.loader' };

    const pgConnFailure = Object.assign(new Error('connection failure'), { code: '08006' });
    const drizzleConnErr = Object.assign(
      new Error('Failed query: select * from menu_items params: []', { cause: pgConnFailure }),
      { name: 'DrizzleQueryError' },
    );

    const connRefused = Object.assign(new Error('connect ECONNREFUSED 127.0.0.1:5432'), {
      code: 'ECONNREFUSED',
    });
    const aggregateErr = new AggregateError([connRefused], 'All connection attempts failed');

    const dbUnavailableCases: readonly unknown[] = [
      drizzleConnErr,
      aggregateErr,
      new Error('Connection terminated'),
      new Error('Connection terminated unexpectedly'),
      new Error('Connection terminated due to connection timeout'),
      new Error('timeout exceeded when trying to connect'),
      new Error('DATABASE_URL is required to initialize PostgreSQL pool'),
    ];

    for (const candidate of dbUnavailableCases) {
      const classified = classifyServerError(candidate, context);
      expect(classified.publicError.code).toBe('ERR_DB_UNAVAILABLE');
      expect(classified.publicError.status).toBe(503);
      expect(classified.publicError.correlationId).toBe('req-001');
      expect(classified.publicError.action.length).toBeGreaterThan(0);
      expect(classified.telemetry).toEqual(
        expect.objectContaining({
          event: 'ssr.error.classification_branch',
          seam_type: 'RULE_DIVERGENCE',
          code: 'ERR_DB_UNAVAILABLE',
        }),
      );
    }

    const pgClassified = classifyServerError(drizzleConnErr, context);
    expect(pgClassified.diagnostic.pgCode).toBe('08006');
    expect(pgClassified.diagnostic.reasoning.length).toBeGreaterThan(0);

    for (const pgCode of ['23502', '23514', '23505']) {
      const pgConstraint = Object.assign(new Error('constraint violated'), { code: pgCode });
      const drizzleConstraint = Object.assign(
        new Error('Failed query: insert', { cause: pgConstraint }),
        {
          name: 'DrizzleQueryError',
        },
      );
      const classified = classifyServerError(drizzleConstraint, context);
      expect(classified.publicError.code).toBe('ERR_CONSTRAINT');
      expect(classified.publicError.status).toBe(422);
      expect(classified.diagnostic.pgCode).toBe(pgCode);
    }

    const deadlineErr = new StreamDeadlineError(4_000, 'portal.menu.loader');
    const timeoutClassified = classifyServerError(deadlineErr, context);
    expect(timeoutClassified.publicError.code).toBe('ERR_STREAM_TIMEOUT');
    expect(timeoutClassified.publicError.status).toBe(504);
    expect(timeoutClassified.telemetry.code).toBe('ERR_STREAM_TIMEOUT');

    const abortErr = new DOMException('Client disconnected', 'AbortError');
    const abortClassified = classifyServerError(abortErr, context);
    expect(abortClassified.publicError.code).toBe('ERR_STREAM_ABORTED');
    expect(abortClassified.publicError.status).toBe(499);
    expect(abortClassified.diagnostic.severity).toBe('WARN');

    const zodResult = z.object({ name: z.string().min(2) }).safeParse({ name: '' });
    expect(zodResult.success).toBe(false);
    const zodError = zodResult.success ? null : zodResult.error;
    const zodClassified = classifyServerError(zodError, context);
    expect(zodClassified.publicError.code).toBe('ERR_VALIDATION');
    expect(zodClassified.publicError.status).toBe(400);

    const routeNotFound = { status: 404, statusText: 'Not Found', data: null, internal: false };
    const notFoundClassified = classifyServerError(routeNotFound, context);
    expect(notFoundClassified.publicError.code).toBe('ERR_NOT_FOUND');
    expect(notFoundClassified.publicError.status).toBe(404);

    const unknownClassified = classifyServerError(new Error('totally unexpected boom'), context);
    expect(unknownClassified.publicError.code).toBe('ERR_INTERNAL');
    expect(unknownClassified.publicError.status).toBe(500);
    expect(unknownClassified.telemetry).toEqual(
      expect.objectContaining({
        event: 'ssr.error.classification_branch',
        code: 'ERR_INTERNAL',
      }),
    );

    const privacyErr = Object.assign(new Error('Content failed privacy sanitization policy.'), {
      name: 'PrivacySanitizationError',
      code: 'ERR_CONSTRAINT',
      status: 422,
      findings: [
        {
          ruleId: 'denylist.term_1',
          category: 'denylist',
          field: 'summaryBody',
          location: 'line:1',
        },
      ],
    });
    const privacyClassified = classifyServerError(privacyErr, context);
    expect(privacyClassified.publicError.code).toBe('ERR_CONSTRAINT');
    expect(privacyClassified.publicError.status).toBe(422);
    expect(extractPrivacySanitizationFindings(privacyErr)).toEqual([
      {
        ruleId: 'denylist.term_1',
        category: 'denylist',
        field: 'summaryBody',
        location: 'line:1',
      },
    ]);
    expect(extractPrivacySanitizationFindings(new Error('plain'))).toBeNull();

    // Cycle-safe cause unwrapping must never hang
    const cyclicA = new Error('cyclic A') as Error & { cause?: unknown };
    cyclicA.cause = new Error('cyclic B', { cause: cyclicA });
    expect(classifyServerError(cyclicA, context).publicError.code).toBe('ERR_INTERNAL');
  });

  it('redacts raw SQL, credentials, stacks, and Drizzle bound PII from both PublicAppError and DiagnosticAppError', () => {
    const context = { correlationId: 'req-redact-1', source: 'portal.contact.action' };

    const pgCause = Object.assign(new Error('connection failure during insert'), {
      code: '08006',
    });
    pgCause.stack = [
      'Error: connection failure during insert',
      '    at Socket.<anonymous> (/app/node_modules/pg/lib/connection.js:120:14)',
      '    at Socket.emit (node:events:519:28)',
    ].join('\n');

    const base64Payload =
      'QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVowMTIzNDU2Nzg5QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo=';
    const drizzleMessage = `Failed query: INSERT INTO contact_submissions (name, email, phone, attachment) VALUES ($1, $2, $3, $4) params: [Grace Hopper, grace@example.com, +1-555-0100, ${base64Payload}]`;
    const drizzleErr = Object.assign(new Error(drizzleMessage, { cause: pgCause }), {
      name: 'DrizzleQueryError',
    });
    drizzleErr.stack = [
      `DrizzleQueryError: ${drizzleMessage}`,
      '    at NodePgPreparedQuery.queryWithCache (/app/node_modules/drizzle-orm/node-postgres/session.js:88:12)',
    ].join('\n');

    const classifiedDrizzle = classifyServerError(drizzleErr, context);
    expect(PublicAppErrorSchema.safeParse(classifiedDrizzle.publicError).success).toBe(true);
    const publicText = `${classifiedDrizzle.publicError.message} ${classifiedDrizzle.publicError.action}`;
    for (const forbidden of [
      'INSERT',
      'contact_submissions',
      'params:',
      'grace@example.com',
      'Grace Hopper',
      'postgres://',
      '.js:',
      '.ts:',
      'at ',
    ]) {
      expect(publicText).not.toContain(forbidden);
    }

    expect(classifiedDrizzle.diagnostic.causeMessage).toBeDefined();
    expect(classifiedDrizzle.diagnostic.causeMessage!.length).toBeLessThanOrEqual(512);
    expect(classifiedDrizzle.diagnostic.causeMessage).not.toContain('Failed query:');
    expect(classifiedDrizzle.diagnostic.causeMessage).not.toContain('params:');
    expect(classifiedDrizzle.diagnostic.causeMessage).not.toContain('grace@example.com');
    expect(classifiedDrizzle.diagnostic.causeMessage).not.toContain(base64Payload);

    expect(classifiedDrizzle.diagnostic.causeStack).toBeDefined();
    expect(classifiedDrizzle.diagnostic.causeStack!.length).toBeLessThanOrEqual(2048);
    expect(classifiedDrizzle.diagnostic.causeStack).not.toContain('Failed query:');
    expect(classifiedDrizzle.diagnostic.causeStack).not.toContain('params:');
    expect(classifiedDrizzle.diagnostic.causeStack).not.toContain('grace@example.com');
    expect(classifiedDrizzle.diagnostic.causeStack).not.toContain(base64Payload);
    for (const line of classifiedDrizzle.diagnostic.causeStack!.split('\n')) {
      expect(line).toMatch(/^\s+at\s+/);
    }

    const credErr = new Error(
      `Failed connecting to postgres://user:pass@host/db with extra context ${'x'.repeat(700)}`,
    );
    credErr.stack = [
      'Error: Failed connecting to postgres://user:pass@host/db',
      '    at connectPool (/app/packages/node/db/src/client.ts:24:11)',
      '    at getSharedDb (/app/packages/node/db/src/client.ts:36:18)',
    ].join('\n');

    const classifiedCred = classifyServerError(credErr, context);
    expect(
      `${classifiedCred.publicError.message} ${classifiedCred.publicError.action}`,
    ).not.toContain('postgres://');
    expect(classifiedCred.diagnostic.causeMessage!.length).toBeLessThanOrEqual(512);
    expect(classifiedCred.diagnostic.causeMessage).not.toContain('postgres://user:pass');
    expect(classifiedCred.diagnostic.causeStack).toBeDefined();
    expect(classifiedCred.diagnostic.causeStack!.length).toBeLessThanOrEqual(2048);
    expect(classifiedCred.diagnostic.causeStack).not.toContain('postgres://user:pass');
    for (const line of classifiedCred.diagnostic.causeStack!.split('\n')) {
      expect(line).toMatch(/^\s+at\s+/);
    }
  });

  it('triggers BOUNDARY_FAULT critical event and substitutes ERR_INTERNAL when a malformed public error leaks SQL or fails schema validation', () => {
    const violations: BoundaryFaultEvent[] = [];
    const onViolation = vi.fn<(fault: BoundaryFaultEvent) => void>(fault => violations.push(fault));

    const sqlLeakCandidate: PublicAppError = {
      code: 'ERR_DB_UNAVAILABLE',
      status: 503,
      message: 'Failed query: SELECT * FROM contact_submissions WHERE id = 1',
      action: 'Retry shortly.',
      correlationId: 'corr-boundary-1',
    };

    const guardedSql = enforcePublicErrorBoundary(sqlLeakCandidate, {
      correlationId: 'corr-boundary-1',
      source: 'portal.contact.action',
      onViolation,
    });

    expect(guardedSql.violation).not.toBeNull();
    expect(guardedSql.violation?.seam_type).toBe('BOUNDARY_FAULT');
    expect(guardedSql.violation?.event).toBe('ssr.error.public_redaction_violation');
    expect(guardedSql.violation?.severity).toBe('CRITICAL');
    expect(guardedSql.publicError.code).toBe('ERR_INTERNAL');
    expect(guardedSql.publicError.status).toBe(500);
    expect(guardedSql.publicError.correlationId).toBe('corr-boundary-1');
    expect(guardedSql.publicError.message).not.toContain('SELECT');

    const schemaInvalidCandidate = {
      code: 'ERR_NOT_A_REAL_CODE',
      status: 200,
      message: '',
      action: '',
    };
    const guardedSchema = enforcePublicErrorBoundary(schemaInvalidCandidate, {
      correlationId: 'corr-boundary-2',
      source: 'portal.root.loader',
      onViolation,
    });

    expect(guardedSchema.violation?.seam_type).toBe('BOUNDARY_FAULT');
    expect(guardedSchema.violation?.event).toBe('ssr.error.public_redaction_violation');
    expect(guardedSchema.publicError.code).toBe('ERR_INTERNAL');
    expect(guardedSchema.publicError.status).toBe(500);
    expect(violations).toHaveLength(2);
  });

  it('distinguishes valid StreamResult envelopes, PublicAppError values, and arbitrary payloads', () => {
    const validErr = createPublicAppError({
      code: 'ERR_DB_UNAVAILABLE',
      status: 503,
      message: 'The backing database is temporarily unavailable.',
      action: 'Retry in a few seconds.',
      correlationId: 'corr-123',
    });

    expect(AppErrorCodeSchema.safeParse(validErr.code).success).toBe(true);
    expect(Object.keys(validErr).toSorted()).toEqual([
      'action',
      'code',
      'correlationId',
      'message',
      'status',
    ]);
    expect(isPublicAppError(validErr)).toBe(true);
    expect(isPublicAppError({ code: 'ERR_INTERNAL', status: 500 })).toBe(false);
    expect(isPublicAppError(null)).toBe(false);

    const okEnvelope: StreamResult<{ count: number }> = { ok: true, data: { count: 4 } };
    const errEnvelope: StreamResult<{ count: number }> = { ok: false, error: validErr };

    expect(isStreamResult(okEnvelope)).toBe(true);
    expect(isStreamResult(errEnvelope)).toBe(true);
    expect(isStreamResult({ ok: false, error: { code: 'ERR_INTERNAL' } })).toBe(false);
    expect(isStreamResult({ ok: true })).toBe(false);
    expect(isStreamResult({ random: true })).toBe(false);
    expect(isStreamResult('plain-string')).toBe(false);
  });

  it('preserves ContactActionResult compatibility, exports all route paths, and keeps @aklapper/core free of node:* imports', () => {
    const legacyFail: ContactActionResult = {
      ok: false,
      source: 'server',
      formError: 'Validation failed',
      fieldErrors: { email: ['Invalid email'] },
    };
    const enrichedFail: ContactActionResult = {
      ok: false,
      source: 'database',
      formError: 'The backing database is temporarily unavailable.',
      fieldErrors: {},
      code: 'ERR_DB_UNAVAILABLE',
      action: 'Retry shortly.',
      correlationId: 'corr-contact-503',
    };
    expect(legacyFail.ok).toBe(false);
    expect(enrichedFail.ok).toBe(false);
    expect(enrichedFail.code).toBe('ERR_DB_UNAVAILABLE');

    expect(PORTAL_NAVIGABLE_ROUTE_PATHS).toEqual([
      '/',
      '/about',
      '/cadence',
      '/chat',
      '/agensi',
      '/contact',
    ]);
    expect(isPortalNavigableRoutePath('/about')).toBe(true);
    expect(isPortalNavigableRoutePath('/contact')).toBe(true);
    expect(isPortalNavigableRoutePath('/api/contact')).toBe(false);
    expect(isPortalNavigableRoutePath('https://evil.example')).toBe(false);

    expect(PORTAL_ROUTE_PATHS).toEqual([
      '/',
      '/about',
      '/cadence',
      '/chat',
      '/agensi',
      '/contact',
      '/pricing-guide',
      '/pricing-guide.pdf',
      '/api/contact',
      '/api/pricing-followup',
      '/api/ask/stream',
      '/api/ask/turns/:attemptId',
      '/api/analytics/ingest',
      '/api/runtime/status',
      '/api/cadence/runs/:runId/stream',
    ]);
    expect(PORTAL_ROUTE_PATHS).not.toContain('/changes-in-progress');
    expect(ADMIN_ROUTE_PATHS).toEqual([
      '/',
      '/login',
      '/analytics',
      '/cms',
      '/inbox',
      '/inbox/:id/attachment',
      '/quotas',
      '/ops',
      '/api/analytics/ingest',
      '/api/inbox/stream',
      '/api/ops/runtime/status',
    ]);

    const srcDir = join(import.meta.dirname, '..', 'src');
    const sourceFiles = readdirSync(srcDir).filter(file => file.endsWith('.ts'));
    expect(sourceFiles.length).toBeGreaterThan(0);
    for (const file of sourceFiles) {
      const content = readFileSync(join(srcDir, file), 'utf8');
      expect(content).not.toMatch(/from\s+['"]node:/);
    }
  });

  it('scrubSensitiveText redacts credentials, headers, URL userinfo, emails, v1 tokens, SQL, and blobs cleanly without false positives or backtracking', () => {
    const base64Blob = 'A'.repeat(66) + '==';
    const sensitiveInput = [
      'Failed query: select * from secret_table where id = $1',
      'https://user:pass@db.example.com/path?email=alice@example.com&api_key=sec123',
      'x-internal-auth=tok-secret',
    ].join(' ');

    const scrubbed = scrubSensitiveText(sensitiveInput);
    expect(scrubbed).toBe('[redacted query]');
    const paramsScrubbed = scrubSensitiveText('DB failure params: ["secret-row"]');
    expect(paramsScrubbed).toBe('DB failure [redacted params]');
    expect(paramsScrubbed).not.toContain('secret-row');

    const nonSqlInput = [
      'postgresql://dbuser:dbpass@pg.internal:5432/db',
      'https://user:pass@db.example.com/path?email=alice@example.com&api_key=secret',
      'x-internal-auth=tok',
      'x-internal-client-ip=signed-ip',
      'x-api-key=key123',
      'query?api_key=qsSecret&email=bob@example.com',
      'authorization: Bearer abc+def/12==',
      'Authorization: Basic dXNlcjpwYXNz',
      'Bearer standaloneToken/12+34==',
      base64Blob,
    ].join(' | ');

    const scrubbedNonSql = scrubSensitiveText(nonSqlInput);
    expect(scrubbedNonSql).toContain('postgresql://[redacted]');
    expect(scrubbedNonSql).toContain(
      'https://[redacted]@db.example.com/path?email=[redacted-email]&api_key=[redacted]',
    );
    expect(scrubbedNonSql).toContain('x-internal-auth=[redacted]');
    expect(scrubbedNonSql).toContain('x-internal-client-ip=[redacted]');
    expect(scrubbedNonSql).toContain('x-api-key=[redacted]');
    expect(scrubbedNonSql).toContain('query?api_key=[redacted]&email=[redacted-email]');
    expect(scrubbedNonSql).toContain('authorization=[redacted]');
    expect(scrubbedNonSql).toContain('Bearer [redacted]');
    expect(scrubbedNonSql).toContain('[redacted-blob]');
    for (const secret of [
      'dbuser:dbpass',
      'user:pass',
      'alice@example.com',
      'bob@example.com',
      'key123',
      'qsSecret',
      'abc+def/12==',
      'dXNlcjpwYXNz',
      'standaloneToken/12+34==',
      base64Blob,
    ]) {
      expect(scrubbedNonSql).not.toContain(secret);
    }

    // S-1.2: Bare 3-part and 4-part v1 tokens become [redacted-token]
    const v1Scrubbed = scrubSensitiveText(
      'token v1.MTc5NTAwMDAwMDAw.0011223344556677 and enc v1.iv1234567890.tag1234567890.ct12345678',
    );
    expect(v1Scrubbed).toBe('token [redacted-token] and enc [redacted-token]');

    // S-1.3: Benign gRPC names, semver, clean URLs (including root query/fragment emails), correlationId, and trailing error context
    const benign = scrubSensitiveText(
      'corr-123 portal.v1.ContactService v1.2.3 https://example.com/api/v1/contact authorization=secret downstream timeout',
    );
    expect(benign).toBe(
      'corr-123 portal.v1.ContactService v1.2.3 https://example.com/api/v1/contact authorization=[redacted] downstream timeout',
    );
    expect(scrubSensitiveText('https://example.com?email=alice@other.org')).toBe(
      'https://example.com?email=[redacted-email]',
    );
    expect(scrubSensitiveText('https://api.internal:8443#contact=alice@other.org')).toBe(
      'https://api.internal:8443#contact=[redacted-email]',
    );

    // S-1.4: Quoted & JSON-serialized headers/credentials are scrubbed completely
    const quotedAndJson = scrubSensitiveText(
      '{"x-api-key":"sk_live_12345","api_key":"qsSecret","x-internal-auth":"dev-secret","x-internal-client-ip":"203.0.113.5","authorization":"Basic dXNlcjpwYXNz"} x-internal-client-ip=\'signed-ip\' x-api-key="sk_quoted" Authorization: "Basic c2VjcmV0OnBhc3M="',
    );
    for (const marker of [
      'x-api-key=[redacted]',
      'api_key=[redacted]',
      'x-internal-auth=[redacted]',
      'x-internal-client-ip=[redacted]',
      'authorization=[redacted]',
    ]) {
      expect(quotedAndJson).toContain(marker);
    }
    for (const secret of [
      'sk_live_12345',
      'qsSecret',
      'dev-secret',
      '203.0.113.5',
      'dXNlcjpwYXNz',
      'signed-ip',
      'sk_quoted',
      'c2VjcmV0OnBhc3M=',
    ]) {
      expect(quotedAndJson).not.toContain(secret);
    }

    // S-1.1: classifyServerError redacts diagnostic.causeMessage and causeStack consistently
    const boom = new Error(
      'upstream call failed x-api-key=secretKey99 https://svc:pw@api.internal/v1?email=ops@example.com',
    );
    boom.stack =
      'Error: boom\n    at call (file.ts:1:1) Bearer top.secret.token== x-internal-auth=tok';
    const classified = classifyServerError(boom, {
      correlationId: 'corr-scrub-server',
      source: 'portal.contact.action',
    });
    expect(classified.diagnostic.causeMessage).toContain('x-api-key=[redacted]');
    expect(classified.diagnostic.causeMessage).toContain(
      'https://[redacted]@api.internal/v1?email=[redacted-email]',
    );
    expect(classified.diagnostic.causeMessage).not.toContain('secretKey99');
    expect(classified.diagnostic.causeMessage).not.toContain('svc:pw');
    expect(classified.diagnostic.causeMessage).not.toContain('ops@example.com');
    expect(classified.diagnostic.causeStack).toContain('Bearer [redacted]');
    expect(classified.diagnostic.causeStack).not.toContain('top.secret.token==');

    // CP-01: Adversarial non-matching scheme/email prefixes finish in linear time without backtracking
    const adversarialStart = performance.now();
    const longSchemePrefix = `${'a.'.repeat(5000)}://`;
    const longEmailPrefix = `${'a.'.repeat(5000)}@`;
    expect(scrubSensitiveText(longSchemePrefix)).toBe(longSchemePrefix);
    expect(scrubSensitiveText(longEmailPrefix)).toBe(longEmailPrefix);
    expect(performance.now() - adversarialStart).toBeLessThan(500);
  });
});
