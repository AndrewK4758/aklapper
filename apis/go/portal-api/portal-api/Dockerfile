# syntax=docker/dockerfile:1
FROM golang:1.27-alpine AS builder
WORKDIR /src
COPY go.work go.work.sum ./
COPY packages/go/kit/go.* ./packages/go/kit/
COPY apis/go/portal-api/portal-api/go.* ./apis/go/portal-api/portal-api/
COPY apis/go/portal-api/portal-api-e2e/go.* ./apis/go/portal-api/portal-api-e2e/
COPY apis/go/admin-api/admin-api/go.* ./apis/go/admin-api/admin-api/
COPY apis/go/admin-api/admin-api-e2e/go.* ./apis/go/admin-api/admin-api-e2e/
COPY apis/go/ai-ask/ai-ask/go.* ./apis/go/ai-ask/ai-ask/
COPY apis/go/ai-ask/ai-ask-e2e/go.* ./apis/go/ai-ask/ai-ask-e2e/
COPY apis/go/cadence-demo/cadence-demo/go.* ./apis/go/cadence-demo/cadence-demo/
COPY apis/go/cadence-demo/cadence-demo-e2e/go.* ./apis/go/cadence-demo/cadence-demo-e2e/
RUN --mount=type=cache,id=go-mod,target=/go/pkg/mod \
  cd /src/apis/go/portal-api/portal-api && go mod download
COPY packages/go/kit ./packages/go/kit
COPY apis/go/portal-api/portal-api ./apis/go/portal-api/portal-api
RUN --mount=type=cache,id=go-mod,target=/go/pkg/mod \
  --mount=type=cache,id=go-build-portal-api,target=/root/.cache/go-build \
  CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/portal-api ./apis/go/portal-api/portal-api

FROM gcr.io/distroless/static-debian12:nonroot
ENV APP_ENV=production
ENV GEOLITE2_DB_DIR=/data/geolite2
COPY --from=builder /out/portal-api /portal-api
COPY --chown=nonroot:nonroot apis/go/portal-api/portal-api/data/geolite2 /data/geolite2
EXPOSE 8084
USER nonroot:nonroot
ENTRYPOINT ["/portal-api"]
