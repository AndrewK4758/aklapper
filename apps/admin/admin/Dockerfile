# syntax=docker/dockerfile:1
FROM node:26-slim AS builder
WORKDIR /workspace

RUN npm install -g pnpm@12.23.0

COPY package.json pnpm-lock.yaml pnpm-workspace.yaml tsconfig.base.json ./
COPY packages/shared/core/package.json ./packages/shared/core/
COPY packages/shared/ui/package.json ./packages/shared/ui/
COPY packages/node/runtime/package.json ./packages/node/runtime/
COPY packages/tooling/package.json ./packages/tooling/
COPY apps/admin/admin/package.json ./apps/admin/admin/

RUN --mount=type=cache,id=pnpm-store,target=/root/.local/share/pnpm/store \
  pnpm install --frozen-lockfile --ignore-scripts

COPY packages/shared/core ./packages/shared/core
COPY packages/shared/ui ./packages/shared/ui
COPY packages/node/runtime ./packages/node/runtime
COPY packages/tooling ./packages/tooling
COPY apps/admin/admin ./apps/admin/admin

RUN pnpm --dir packages/shared/core exec tsc --build tsconfig.lib.json \
  && pnpm --dir packages/node/runtime exec tsc --build tsconfig.lib.json \
  && pnpm --dir packages/tooling exec tsc --build tsconfig.lib.json \
  && pnpm --dir packages/shared/ui exec vite build \
  && pnpm --dir apps/admin/admin exec react-router build --mode production
RUN --mount=type=cache,id=pnpm-store,target=/root/.local/share/pnpm/store \
  pnpm --config.shamefully-hoist=true --filter @aklapper/admin deploy --prod --legacy /prod/admin \
  && rm -rf /prod/admin/dist \
  && cp -r /workspace/apps/admin/admin/dist /prod/admin/dist \
  && mkdir -p /prod/admin/src \
  && cp /workspace/apps/admin/admin/src/server.ts /prod/admin/src/server.ts \
  && cp -r /workspace/packages/shared/core/dist /prod/admin/node_modules/@aklapper/core/dist \
  && cp -r /workspace/packages/node/runtime/dist /prod/admin/node_modules/@aklapper/node-runtime/dist

FROM node:26-slim AS runtime
WORKDIR /app

ENV NODE_ENV=production
ENV HOST=0.0.0.0
ENV PORT=8080

COPY --from=builder --chown=node:node /prod/admin ./

EXPOSE 8080
USER node

CMD ["node", "./src/server.ts"]
