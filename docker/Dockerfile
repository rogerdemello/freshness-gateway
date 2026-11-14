# Freshness Gateway: the Bifrost gateway (dynamic build, required for plugins) plus the freshness plugin,
# compiled together in one Go workspace. Go plugins only load when gateway and plugin are built identically,
# so this single Dockerfile is the supported way to run the project.
#
#   docker build -f docker/Dockerfile -t freshness-gateway .
#   docker run --rm -p 8080:8080 --env-file .env freshness-gateway
#
# BIFROST_REF pins the upstream commit this was developed and tested against.
FROM golang:1.27.3-bookworm AS builder
ARG BIFROST_REF=c5a4aa0cca1fce26b25729583f342e2b4b95d3f7
RUN apt-get update && apt-get install -y --no-install-recommends gcc libc6-dev libsqlite3-dev git ca-certificates \
    && rm -rf /var/lib/apt/lists/*
ENV CGO_ENABLED=1 GOOS=linux
WORKDIR /src
RUN git init bifrost-src \
    && cd bifrost-src \
    && git remote add origin https://github.com/maximhq/bifrost.git \
    && git fetch --depth 1 origin ${BIFROST_REF} \
    && git checkout FETCH_HEAD
COPY plugin/ /src/plugin/
WORKDIR /src/bifrost-src
# The gateway embeds a ui/ directory; a placeholder is enough because we only use the API.
RUN mkdir -p transports/bifrost-http/ui && echo "<html><body>Freshness Gateway API</body></html>" > transports/bifrost-http/ui/index.html
RUN --mount=type=cache,target=/go/pkg/mod go work init ./core ./framework ./transports ../plugin \
    && for d in ./plugins/*/; do if [ -f "$d/go.mod" ]; then go work use "$d"; fi; done \
    && (go work sync || true)
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build cd transports/bifrost-http && go build -ldflags="-w -s" -trimpath -o /out/bifrost-http .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build cd /src/plugin && GOWORK=/src/bifrost-src/go.work go test ./... \
    && GOWORK=/src/bifrost-src/go.work go build -buildmode=plugin -trimpath -o /out/freshness.so .

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends libc6 ca-certificates wget \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY --from=builder /out/bifrost-http /app/bifrost-http
COPY --from=builder /out/freshness.so /app/data/plugins/freshness.so
COPY docker/config.json /app/data/config.json
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=40s CMD wget -qO- http://127.0.0.1:8080/health || exit 1
CMD ["/app/bifrost-http", "-app-dir", "/app/data", "-host", "0.0.0.0", "-port", "8080"]
