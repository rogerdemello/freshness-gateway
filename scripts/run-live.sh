#!/usr/bin/env bash
# Start the gateway with the freshness plugin against REAL Tavily and a REAL model provider,
# using the locally built plugin (scripts/build-all.sh). For a self-contained run, use docker compose instead.
# Keys come from .env (see .env.example); they are passed to the container as environment variables
# and never written into config files.
# Run from the project root in Git Bash. Requires Docker Desktop.
set -euo pipefail

ENVFILE=".env"
[ -f "$ENVFILE" ] || ENVFILE="build/.env"
[ -f "$ENVFILE" ] || { echo "Missing .env. Copy .env.example to .env and fill it in."; exit 1; }
for v in TAVILY_API_KEY OPENAI_API_KEY; do
  val="$(grep -E "^$v=" "$ENVFILE" | head -1 | cut -d= -f2-)"
  [ -n "$val" ] || { echo "$v is empty in $ENVFILE"; exit 1; }
done
[ -f build/data/plugins/freshness.so ] || { echo "Plugin not built. Run: bash scripts/build-all.sh"; exit 1; }

# Build the live app dir from the shared config (same settings as the Docker image, local plugin path).
mkdir -p build/data-live/plugins
cp build/data/plugins/freshness.so build/data-live/plugins/freshness.so
sed 's#/app/data/plugins/#/app/data-live/plugins/#' docker/config.json > build/data-live/config.json

docker rm -f bifrost-live >/dev/null 2>&1 || true
W="$(pwd -W)/build"
MSYS_NO_PATHCONV=1 docker run -d --name bifrost-live -p 8081:8080 \
  --env-file "$ENVFILE" \
  -v "$W:/app" -w /app debian:bookworm-slim bash -c \
  'apt-get update -qq && apt-get install -y -qq libc6 ca-certificates >/dev/null 2>&1; ./bifrost-http -app-dir /app/data-live -host 0.0.0.0 -port 8080' >/dev/null

echo -n "Waiting for gateway on http://localhost:8081 "
for i in $(seq 1 40); do
  [ "$(curl -s -m 3 -o /dev/null -w '%{http_code}' http://localhost:8081/health)" = "200" ] && { echo "up"; break; }
  echo -n "."; sleep 4
done
docker logs bifrost-live 2>&1 | grep -i "freshness" | tail -n 3
