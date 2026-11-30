import { type RouteConfig, index, route } from '@react-router/dev/routes';

export default [
  index('routes/home.tsx'),
  route('about', 'routes/about.tsx'),
  route('cadence', 'routes/cadence.tsx'),
  route('chat', 'routes/chat.tsx'),
  route('agensi', 'routes/agensi.tsx'),
  route('contact', 'routes/contact.tsx'),
  route('pricing-guide', 'routes/pricing-guide.ts'),
  route('pricing-guide.pdf', 'routes/pricing-guide-pdf.ts'),
  route('api/contact', 'routes/api.contact.ts'),
  route('api/pricing-followup', 'routes/api.pricing-followup.ts'),
  route('api/ask/stream', 'routes/api.ask.stream.ts'),
  route('api/ask/turns/:attemptId', 'routes/api.ask.turns.$attemptId.ts'),
  route('api/analytics/ingest', 'routes/api.analytics.ingest.ts'),
  route('api/runtime/status', 'routes/api.runtime.status.ts'),
  route('api/cadence/runs/:runId/stream', 'routes/api.cadence.runs.$runId.stream.ts'),
  route('api/*', 'routes/api.not-found.ts'),
  route('*', 'routes/not-found.tsx'),
] satisfies RouteConfig;
