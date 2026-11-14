#!/usr/bin/env bash
# Build the Bifrost gateway AND the freshness plugin in ONE Go workspace.
# Go plugins only load if every shared package version matches exactly, so the
# two must always be built together (same image, same workspace, same run).
# Run from the project root in Git Bash. Requires Docker Desktop running.
set -euo pipefail

ROOT="$(pwd -W)"
mkdir -p build/data/plugins bifrost-src/transports/bifrost-http/ui
[ -f bifrost-src/transports/bifrost-http/ui/index.html ] || \
  echo "<html><body>placeholder</body></html>" > bifrost-src/transports/bifrost-http/ui/index.html

MSYS_NO_PATHCONV=1 docker run --rm \
  -v "$ROOT:/work" -v freshness-gomod:/go/pkg/mod -v freshness-gobuild:/root/.cache/go-build \
  -e CGO_ENABLED=1 -e GOOS=linux \
  golang:1.27.3-bookworm bash -c '
    set -e
    apt-get update -qq && apt-get install -y -qq gcc libc6-dev libsqlite3-dev >/dev/null 2>&1
    cd /work/bifrost-src
    rm -f go.work go.work.sum
    go work init ./core ./framework ./transports ../plugin
    for d in ./plugins/*/; do [ -f "$d/go.mod" ] && go work use "$d"; done
    go work sync >/dev/null 2>&1 || true
    cd transports/bifrost-http
    go build -ldflags="-w -s" -trimpath -o /work/build/bifrost-http .
    echo GATEWAY_BUILD_OK
    cd /work/plugin
    export GOWORK=/work/bifrost-src/go.work
    go build -buildmode=plugin -trimpath -o /work/build/data/plugins/freshness.so .
    echo PLUGIN_BUILD_OK
  '
ls -la build/bifrost-http build/data/plugins/
