#!/usr/bin/env bash
# Send real questions through the live gateway (scripts/run-live.sh) and print a compact freshness summary.
# Usage: bash scripts/live-test.sh ["your own question"]
set -euo pipefail

URL="${GATEWAY_URL:-http://localhost:8081}"
MODEL="${LIVE_MODEL:-openai/gpt-4o-mini}"

if [ $# -gt 0 ]; then QUESTIONS=("$1"); else QUESTIONS=(
  "How much does ChatGPT Plus cost per month?"
  "What is the latest stable version of Python?"
  "What is the maximum fine under the GDPR?"
  "Who is the CEO of OpenAI and when was the company founded?"
); fi

SUMMARIZE='
import json, sys
d = json.load(sys.stdin)
if "error" in d:
    print("  ERROR:", d["error"]); sys.exit()
ans = d["choices"][0]["message"]["content"].strip().replace("\n", " ")
print("  answer:", ans[:300])
f = d.get("freshness")
if not f:
    print("  (no freshness report)"); sys.exit()
print("  summary: %s | score %.2f | %d ms" % (f["summary"], f["overall_score"], f["latency_ms"]))
for c in f["claims"]:
    line = "   - [%s/%s %.2f] %s" % (c["category"], c["verdict"], c["freshness_score"], c["claim"][:110])
    if c.get("suggested_correction"): line += "  -> " + c["suggested_correction"]
    print(line)
    if c.get("reason"): print("       why:", c["reason"])
    for s in (c.get("sources") or [])[:2]: print("       src:", s["url"])
'

for q in "${QUESTIONS[@]}"; do
  echo "Q: $q"
  BODY=$(printf '{"model":"%s","messages":[{"role":"user","content":%s}]}' "$MODEL" "$(printf '%s' "$q" | sed 's/\\/\\\\/g; s/"/\\"/g; s/^/"/; s/$/"/')")
  curl -s -m 60 "$URL/v1/chat/completions" -H "Content-Type: application/json" -d "$BODY" \
    | MSYS_NO_PATHCONV=1 docker run --rm -i python:3.12-slim python -c "$SUMMARIZE"
  echo
done
