#!/usr/bin/env bash
# Build the freshness plugin (.so) in the same Go workspace and image as the gateway.
# Run from the project root in Git Bash. Requires Docker Desktop running.
set -euo pipefail

ROOT="$(pwd -W)"
mkdir -p build/data/plugins

MSYS_NO_PATHCONV=1 docker run --rm \
  -v "$ROOT:/work" \
  -e CGO_ENABLED=1 -e GOOS=linux \
  golang:1.27.3-bookworm bash -c '
    set -e
    apt-get update -qq && apt-get install -y -qq gcc libc6-dev >/dev/null 2>&1
    cd /work/bifrost-src
    rm -f go.work go.work.sum
    go work init ./core ./framework ./transports ./examples/plugins/hello-world ../plugin
    for d in ./plugins/*/; do [ -f "$d/go.mod" ] && go work use "$d"; done
    go work sync >/dev/null 2>&1 || true
    cd /work/plugin
    go build -buildmode=plugin -trimpath -o /work/build/data/plugins/freshness.so .
    echo PLUGIN_BUILD_OK
  '
ls -la build/data/plugins/
