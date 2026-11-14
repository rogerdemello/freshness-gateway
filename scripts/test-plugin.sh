#!/usr/bin/env bash
# Run the freshness plugin unit tests in the same Docker image and Go workspace used for builds.
# Run from the project root in Git Bash. Requires Docker Desktop running.
set -euo pipefail

ROOT="$(pwd -W)"

MSYS_NO_PATHCONV=1 docker run --rm \
  -v "$ROOT:/work" -v freshness-gomod:/go/pkg/mod -v freshness-gobuild:/root/.cache/go-build \
  -e CGO_ENABLED=1 -e GOOS=linux \
  golang:1.27.3-bookworm bash -c '
    set -e
    apt-get update -qq && apt-get install -y -qq gcc libc6-dev >/dev/null 2>&1
    cd /work/bifrost-src
    rm -f go.work go.work.sum
    go work init ./core ./framework ./transports ../plugin
    for d in ./plugins/*/; do [ -f "$d/go.mod" ] && go work use "$d"; done
    go work sync >/dev/null 2>&1 || true
    cd /work/plugin
    export GOWORK=/work/bifrost-src/go.work
    go vet ./... && echo VET_OK
    go test -race -count=1 -v -run "TestEvalSuite" ./... 2>&1 | tail -n 45; go test -race -count=1 ./... 2>&1
  '
