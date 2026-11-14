# Build and run (Windows + Docker)

Verified 2026-11-05: a dynamic Bifrost gateway and the `hello-world` example plugin build in Docker, and the plugin loads (`plugin status: hello-world - active`, `/health` returns 200).

## Environment
| Item | Value |
|---|---|
| Host | Windows 11, Docker Desktop 29.8.2 (Linux engine, WSL2 backend) |
| Build image | `golang:1.27.3-bookworm` (glibc) |
| Runtime image | `debian:bookworm-slim` with `libc6` (must be glibc, same as the build) |
| Go version | 1.27.3 (gateway and plugin must match exactly) |
| Bifrost source | `bifrost-src/` (shallow clone of `maximhq/bifrost` `main`, 2026-11-05) |
| core version | `github.com/maximhq/bifrost/core v1.14.1` (plugin and gateway must match) |

## Key lessons
- **Build from a Go workspace, not `GOWORK=off`.** `main` uses packages (e.g. `framework/mcpdiscovery`) that are not in the released `framework v1.11.1`, so `GOWORK=off` fails. `go.work` is not committed; generate it with `go work init`.
- `transports/bifrost-http` embeds `ui/`; create a placeholder `ui/index.html` to build without the web UI.
- The gateway binary must be dynamically linked; the plugin must be built in the same container image.
- First start takes about 25-30 seconds (database migrations, model catalog init).

## Current workflow (use this)
```bash
bash scripts/build-all.sh      # builds gateway + freshness plugin together (≈3-5 min cold, faster after)
```
Then run the gateway with `build/data/config.json` (see Run below). The plugin source is in `plugin/`.

Hard-won lessons:
- **Always build gateway and plugin in the same run and the same workspace.** A plugin built even slightly differently fails with `plugin was built with a different version of package github.com/mark3labs/mcp-go/server`.
- **Set `GOWORK` explicitly for the plugin build.** `plugin/` lives outside `bifrost-src/`, so Go will not find `go.work` on its own and silently builds standalone against released `core` (this was the cause of the mismatch above). `build-all.sh` exports `GOWORK=/work/bifrost-src/go.work`.
- **Inference needs auth by default.** For local testing set `"client": {"enforce_auth_on_inference": false}` in `config.json`, otherwise requests return 401 `virtual_key_required`.
- **Provider connections to private IPs are blocked** (SSRF protection), but loopback is allowed. The fake OpenAI server for tests therefore runs in the gateway container's network namespace (`--network container:bifrost-test`) and the provider `base_url` is `http://127.0.0.1:9000`.

## Live test (real Tavily + real model)
Keys are passed to the container as environment variables from a local file; they are never written into config files or pasted into chat.

1. Get a Tavily key at https://app.tavily.com/home (hackathon coupon `GEEKROOM2`, valid to Nov 28) and an OpenAI key (or edit `docker/config.json` for another provider).
2. `cp .env.example .env` and fill in `TAVILY_API_KEY` and `OPENAI_API_KEY`. `.env` is git-ignored; never commit it.
3. `bash scripts/build-all.sh` (only if the plugin changed), then `bash scripts/run-live.sh` (gateway on http://localhost:8081, container `bifrost-live`).
4. `bash scripts/live-test.sh` sends four time-sensitive questions and prints each answer with its per-claim verdicts, corrections and sources. Pass your own question as the first argument.
5. Stop with `docker rm -f bifrost-live`.

What to look for: claims the model got wrong because its knowledge is old should come back `stale` with a correction; correct ones `current`; vague ones `unverifiable`. Note any wrong verdicts: they are the cases to add to the evaluation set and use to tune `claims.go` / `verify.go`. Each checked claim costs 1 Tavily credit (basic search), less when cached.

## Test setup (fake provider, no API key)
- `eval/mock/server.py` is a tiny OpenAI-compatible server that always answers "The Pro plan costs $20 per month and the API is on version 3."
- Start order: gateway container first, then `docker run -d --name mock --network container:bifrost-test -v <build>/mock:/m python:3.12-slim python /m/server.py`.
- Test: `curl http://localhost:8080/v1/chat/completions -H "Content-Type: application/json" -d '{"model":"openai/gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}'`
- Verified 2026-11-05: response body contains the injected `"freshness"` object and headers `X-Freshness-Plugin`, `X-Freshness-Version`.

## Build (older manual method, hello-world only)
```bash
cd bifrost-src
W="$(pwd -W)"
mkdir -p transports/bifrost-http/ui ../build
echo "<html><body>placeholder</body></html>" > transports/bifrost-http/ui/index.html

MSYS_NO_PATHCONV=1 docker run --rm \
  -v "$W:/src" -v "$W/../build:/out" \
  -e CGO_ENABLED=1 -e GOOS=linux \
  golang:1.27.3-bookworm bash -c '
    set -e
    apt-get update -qq && apt-get install -y -qq gcc libc6-dev libsqlite3-dev
    cd /src && rm -f go.work go.work.sum
    go work init ./core ./framework ./transports ./examples/plugins/hello-world
    for d in ./plugins/*/; do [ -f "$d/go.mod" ] && go work use "$d"; done
    go work sync || true
    cd transports/bifrost-http && go build -ldflags="-w -s" -trimpath -o /out/bifrost-http .
    cd /src/examples/plugins/hello-world && go build -buildmode=plugin -trimpath -o /out/hello-world.so main.go
  '
```
Outputs: `build/bifrost-http`, `build/hello-world.so`. When the Freshness plugin exists, add its directory to `go work init` and build it the same way.

## Run
`build/data/config.json`:
```json
{
  "plugins": [
    {
      "path": "/app/data/plugins/hello-world.so",
      "name": "hello-world",
      "enabled": true,
      "type": "llm",
      "config": {}
    }
  ]
}
```
```bash
cd build
mkdir -p data/plugins && cp hello-world.so data/plugins/
MSYS_NO_PATHCONV=1 docker run -d --name bifrost-test -p 8080:8080 \
  -v "$(pwd -W):/app" -w /app debian:bookworm-slim bash -c \
  'apt-get update -qq && apt-get install -y -qq libc6 ca-certificates && ./bifrost-http -app-dir /app/data -host 0.0.0.0 -port 8080'
curl http://localhost:8080/health
docker logs bifrost-test | grep -i plugin
docker rm -f bifrost-test      # stop
```

## Not yet verified
- Real provider requests through the gateway (needs a provider API key in the config).
- Whether `HTTPTransportPostHook` can rewrite a chat-completion response body.
- Plugin hot reload and the `Init(config)` signature expected by this release (check `examples/plugins/hello-world/main.go`).
