# Freshness Gateway

A Bifrost plugin that detects stale facts in LLM answers, re-verifies them against live web sources with Tavily, and returns every response with per-claim freshness scores and citations.

Built for the [Global AI Hackathon](https://hackculture.io/hackathons/ai-global-hackathon) (Geek Room / HackCulture).
Primary theme: **Build a Stale-Answer Detector for AI Applications** (Tavily + Bifrost).
Also targets: **Open-Source Bifrost Gateway** (upstream-ready plugin).

> Status: working prototype. The plugin loads in Bifrost, extracts time-sensitive claims, verifies them with Tavily, and adds a `freshness` report to chat completions (verified end to end against a fake provider and fake Tavily; live testing, evaluation and demo UI still to do). Sections marked TODO are filled in as the project is built.

Try it locally: see [docs/BUILD.md](docs/BUILD.md) (`bash scripts/build-all.sh`, `bash scripts/test-plugin.sh`).

## Problem
LLMs answer from training data. Pricing, API versions, regulations and company facts change, so users receive confident answers that are out of date, with no signal about which parts to distrust.

## Solution
A gateway layer that sits between any app and its LLM provider:

1. **Extract** factual claims from the model response.
2. **Classify** each claim's volatility (pricing, API/version, regulation, company info, stable fact).
3. **Verify** volatile claims against live web sources via Tavily.
4. **Score** each claim: `current`, `stale`, or `unverifiable`, with a freshness score, source citations and a suggested correction.
5. **Return** the original response plus a structured freshness report.

Because it runs as a Bifrost plugin, any app routed through Bifrost gets freshness checking without code changes.

## Why Bifrost + Tavily
| Technology | Role |
|---|---|
| Bifrost (Maxim AI) | Gateway and plugin host; model routing, fallback and caching; cost tracking per verified claim |
| Tavily | Live web search/extract used as ground truth for claim verification |

## Features (planned)
- Claim extraction and volatility classification
- Tavily-backed verification with cited sources
- Per-claim freshness score and verdict
- Suggested corrections inline
- Volatility-aware caching of verification results (TTL by claim type)
- Evaluation benchmark with precision/recall numbers (TODO)
- Demo UI comparing raw vs. checked answers (TODO)

## Quick start
Bifrost plugins are Go shared objects (`.so`) and only load into a **dynamically linked** Bifrost build that was compiled with the same Go version and dependency versions as the plugin. The default (static) Bifrost binary cannot load them. The Dockerfile builds the gateway and the plugin together at a pinned upstream commit, so you do not have to set any of that up.

```bash
# 1. keys (never commit .env)
cp .env.example .env              # fill in TAVILY_API_KEY and OPENAI_API_KEY

# 2. build and run (first build takes several minutes; it also runs the plugin tests)
docker compose up --build

# 3. ask something time-sensitive through the gateway (OpenAI-compatible endpoint)
curl http://localhost:8080/v1/chat/completions -H "Content-Type: application/json" \
  -d '{"model":"openai/gpt-4o-mini","messages":[{"role":"user","content":"How much does ChatGPT Plus cost per month?"}]}'
```
The response is the normal chat completion plus a top-level `freshness` object and the headers `X-Freshness-Score` and `X-Freshness-Stale-Claims`. Open `demo/index.html` in a browser for a side-by-side view (raw answer vs. checked answer).

Plugin config (in `docker/config.json`): `tavily_api_key` (`env.NAME` reads an environment variable), `verify_timeout_ms`, `max_claims_per_response`, `judge_model` (optional LLM judge through the gateway), `ttl_seconds` per claim type.

Development without Docker Compose: `bash scripts/build-all.sh` (gateway + plugin), `bash scripts/test-plugin.sh` (vet + tests), see [docs/BUILD.md](docs/BUILD.md).

### Response shape
```json
"freshness": {
  "summary": "2 of 2 claims look outdated",
  "overall_score": 0.15,
  "claims": [{
    "claim": "The Pro plan costs $20 per month",
    "category": "pricing",
    "verdict": "stale",
    "freshness_score": 0.15,
    "suggested_correction": "$25",
    "reason": "current web summary gives $25, not $20",
    "sources": [{"title": "Pricing", "url": "https://..."}]
  }]
}
```

### Fail-open behavior
A verification error, timeout or missing key never breaks the request: the original answer is returned and affected claims are marked `unverifiable`. Streaming responses pass through unchanged.

## Repository layout (planned)
```
/plugin        Bifrost plugin source
/eval          Benchmark claims, ground truth, scoring scripts
/demo          Demo UI
/docs          Design doc, architecture, API reference
```

## Evaluation
Offline suite (`plugin/eval_test.go`, details in [eval/RESULTS.md](eval/RESULTS.md)): 23 hand-labelled claims with frozen search results, including adversarial wording ("up from $20", "v3 is deprecated").

| Metric | Result |
|---|---|
| Verdict accuracy | 96% (22/23) |
| Stale detection precision | 100% (9/9), zero false alarms |
| Stale detection recall | 90% (9/10) |

This tests the extraction and verdict logic on controlled evidence; it does not measure live web search quality, and the cases were written by us. The one miss is intentional (one source, no summary: reported `unverifiable` rather than risk a false "stale"). Live results, latency and Tavily cost per claim (1 credit per basic search, fewer with caching) are measured with `scripts/live-test.sh`.

## Submission checklist
Organizers confirmed four options (Bifrost only, Tavily only, combined, or two separate projects). This is a **combined** project:
- [ ] HackCulture form: primary problem statement = **Open-Source Bifrost Gateway**; tick the optional Tavily integration checkbox for **Stale-Answer Detector**
- [ ] Public GitHub repo with this README (excludes `bifrost-src/`, `build/`, `.env`; see `.gitignore`)
- [ ] Pitch deck: problem, solution, technical architecture, working prototype, and what Bifrost and Tavily each contribute
- [ ] Optional: demo video / deployed demo (not required)
- [ ] Deadline: 15 Nov 2026, 11:59 PM

Note for judges on "works with a standard Bifrost installation": plugins require the dynamic Bifrost build described under Quick start; the Dockerfile reproduces it exactly. Promoting the plugin to a built-in one would follow the layout of `plugins/semanticcache` in the Bifrost repo.

## Tools used
Bifrost, Tavily, LLM provider(s) via Bifrost. AI usage is described in the deck and `docs/DESIGN.md`.

## License
MIT, see [LICENSE](LICENSE). The plugin builds against [Bifrost](https://github.com/maximhq/bifrost) (Apache-2.0), which the Dockerfile fetches at a pinned commit; Bifrost source is not included in this repository.
