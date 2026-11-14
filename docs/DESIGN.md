# Freshness Gateway: Design Doc

## Goals
- Detect potentially stale claims in LLM responses (pricing, API versions, regulations, company info).
- Re-verify against live web sources and give each claim a freshness score.
- Ship as a Bifrost plugin that works with a standard Bifrost install, with docs and tests.

## Non-goals
- Verifying every claim type (opinions, math, stable facts are skipped).
- Replacing the model's answer; we annotate and suggest corrections.

## Judging criteria mapping
| Criterion | How we address it |
|---|---|
| Innovation | Freshness as a gateway-level concern, volatility-aware caching |
| Technical execution | Real Bifrost plugin, tests, eval harness |
| Problem and impact | Stale answers are common and costly in production apps |
| Use of AI | LLM claim extraction/classification plus verification judgment |
| User experience | Raw vs. checked answer demo, inline citations |
| Scalability | Gateway layer, caching, async verification |

## Architecture
```
App -> Bifrost -> [Freshness plugin] -> LLM provider
                        |
                        +-> claim extractor (LLM call via Bifrost)
                        +-> volatility classifier
                        +-> Tavily search/extract
                        +-> verifier (LLM compares claim vs. sources)
                        +-> cache (TTL by volatility)
Response = original answer + freshness report (per-claim verdict, score, sources, correction)
```

## Components
1. **Claim extractor**: splits the response into atomic, checkable claims.
2. **Volatility classifier**: labels each claim `pricing | version | regulation | company | stable`. Stable claims skip verification.
3. **Verifier**: builds a Tavily query, fetches sources, asks an LLM to judge the claim against evidence.
4. **Scorer**: freshness score 0-1 from agreement, source recency and source count; verdict `current | stale | unverifiable`.
5. **Cache**: keyed by normalized claim; TTL by volatility (e.g. pricing short, regulation longer).
6. **Report**: JSON schema attached to the response (mechanism depends on plugin API, see open questions).

## Bifrost plugin API findings (read from the maximhq/bifrost repo: `core/schemas/plugin.go`, `docs/plugins/*`)
- **Plugin form:** Go native plugin compiled as a `.so` (`go build -buildmode=plugin`). WASM plugins are deprecated; use Go.
- **Platform constraint:** Linux and macOS only, no cross-compilation, same architecture and **same Go version** as the Bifrost binary. Bifrost must be a *dynamic build* (not the default). **This project is developed on Windows, so use WSL2 or Docker for building and running.**
- **Response mutation is supported.** `LLMPlugin.PostLLMHook(ctx, resp, bifrostErr) (*BifrostResponse, *BifrostError, error)` can modify the response. This is where the freshness report is attached.
- **Hook order:** `PreRequestHook` (once) -> `PreLLMHook` (per provider attempt) -> provider -> `PostLLMHook` (per attempt, reverse order). `PreLLMHook` can short-circuit via `LLMPluginShortCircuit`, which is how cached verification results can skip work.
- **HTTP transport hooks** (`HTTPTransportPostHook`, `HTTPTransportResponseHeadersHook`) can edit the final HTTP body and headers. Useful for a header such as a report ID or a link to a sidecar report endpoint.
- **Streaming:** `HTTPTransportStreamChunkHook` sees each chunk before it reaches the client. Claim verification needs the full text, so for streams, verify after the stream completes and deliver the report separately (header or follow-up endpoint).
- **Errors:** plugin errors are logged as warnings and not returned to the caller, so a verification failure never breaks the user's request. Fail open and mark claims `unverifiable`.
- **Reference code:** `plugins/semanticcache`, `plugins/jsonparser`, `examples/plugins/llm-only`, and `docs/contributing/adding-a-plugin.mdx` (for upstream PR conventions).

## Decisions from the findings
1. Implement as a Go `LLMPlugin` using `PostLLMHook` to attach the report to the response.
2. Non-streaming path first; streaming support is a stretch goal.
3. Develop and test in WSL2 or Docker; document the dynamic-build steps in the README.
4. Verification calls (Tavily plus LLM judge) add latency in a synchronous hook. Mitigate with a volatility filter, claim cache, and a configurable timeout that fails open.

## Resolved questions (checked against the maximhq/bifrost `main` branch and Tavily docs)

**1. Where does the report go?**
`BifrostResponseExtraFields` (`core/schemas/bifrost.go`) has only typed fields (`CacheDebug`, `GuardrailDebug`, `RoutingMetadata`, `RawResponse`, ...) and no free-form metadata map. Options:
- **Preferred:** add a `freshness` object to the JSON body in `HTTPTransportPostHook` (HTTP transport only), and set a summary header (e.g. `X-Freshness-Score`) in `HTTPTransportResponseHeadersHook`.
- **Fallback:** append a short "Freshness notes" block to the assistant message text in `PostLLMHook` (works in SDK mode too, but alters the content).
- **Upstream route:** adding a typed `FreshnessDebug` field to `ExtraFields` (like `GuardrailDebug`) would be a core change; avoid for the hackathon.

**2. Can the plugin call LLMs through Bifrost?**
Not directly as a dynamic `.so`: `Init(config any) error` receives only config, not the Bifrost client. The in-tree `semanticcache` plugin gets one by being compiled in and having the server call `SetEmbeddingRequestExecutor` on it. For the hackathon, the plugin should call the Bifrost gateway's own HTTP endpoint (OpenAI-compatible) for claim extraction and judging, using a config-supplied base URL and key, and tag those requests with a header so the plugin skips them (prevents recursion).

**3. Config schema.**
Plugin config is a JSON object from `config.json`, delivered to `Init` as `map[string]interface{}` (see `examples/plugins/llm-only`). Planned keys:
```json
{
  "tavily_api_key": "env.TAVILY_API_KEY",
  "bifrost_base_url": "http://localhost:8080",
  "judge_model": "openai/gpt-4o-mini",
  "verify_timeout_ms": 4000,
  "max_claims_per_response": 8,
  "ttl_seconds": { "pricing": 3600, "version": 86400, "regulation": 604800, "company": 86400 },
  "fail_open": true
}
```
(Exact secret/env syntax in Bifrost config still to confirm.)

**4. Tavily limits and cost.**
- Rate limits: 100 requests/min (development keys), 1,000/min (production keys). Returns HTTP 429 with `Retry-After` when exceeded.
- Credits: basic search = 1 credit, advanced search = 2 credits. Use basic search per volatile claim, cap claims per response, and cache results.
- Hackathon credits: 8,000 per participant (code `GEEKROOM2`), so roughly 8,000 basic claim checks before caching.

**5. Upstream PR requirements.**
`docs/contributing/adding-a-plugin.mdx` and `CONTRIBUTING.md` are empty files on `main`, so there is no written guide to follow. Infer from existing plugins: each lives in `plugins/<name>/` with its own `go.mod`, `main.go`, tests and `changelog.md`, exports `PluginName` and `Init(...)`, and is registered by a `case` in `transports/bifrost-http/server/plugins.go`. For the hackathon, ship as a standalone dynamic plugin; note in the README that it can be promoted to an in-tree plugin following this layout.

## Environment (resolved)
Pinned and verified in [BUILD.md](BUILD.md): Go 1.27.3, `core v1.14.1`, glibc (Debian bookworm), built in Docker from a local Go workspace. The hello-world plugin loads into the gateway.

## Milestone 0 result (verified 2026-11-05)
The scaffolded plugin (`plugin/main.go`) loads in the gateway and `HTTPTransportPostHook` successfully rewrites a non-streaming chat completion body, adding a top-level `freshness` object, and sets response headers (`X-Freshness-Plugin`, `X-Freshness-Version`). The "report in the JSON body" design is confirmed. Hook signatures are plain package-level functions (`Init(config any) error`, `GetName()`, `PreRequestHook`, `PreLLMHook`, `PostLLMHook`, `HTTPTransportPostHook`, `HTTPTransportResponseHeadersHook`, `Cleanup`), matching `examples/plugins/hello-world`.

## Milestone 1 result (verified 2026-11-05)
Implemented in `plugin/`: `claims.go` (extraction + volatility classification), `verify.go` (Tavily client, heuristic and optional LLM judge, scoring, TTL cache), `main.go` (config, parallel verification under one deadline, report injection, headers). `scripts/test-plugin.sh` runs vet and unit tests with the race detector (all passing); `scripts/build-all.sh` builds gateway and plugin.

End-to-end through the real gateway with a fake provider and fake Tavily: the answer "The Pro plan costs $20 per month and the API is on version 3." produced two `stale` claims with corrections `$25` and `v4.2`, overall score 0.15, headers `X-Freshness-Score: 0.15`, `X-Freshness-Stale-Claims: 2`, about 10 ms; a repeat request is served from the cache (`cached: true`).

Lessons from testing: (1) search queries put the claim first and the user question after as context; (2) the search engine's own summary outranks stray mentions of the old value in sources ("up from $20", "v3 is deprecated"), which previously caused false "current" verdicts.

### Known limitations
- Claim extraction is pattern-based (prices, versions, years/percentages near law or company keywords). It misses unusual phrasings; LLM-based extraction is the planned upgrade.
- The heuristic judge can only call price and version claims stale; regulation and company claims are confirmed or left `unverifiable` unless `judge_model` is set (LLM judge is implemented but untested against a real model).
- Not yet tested against live Tavily, a real LLM provider, or streaming responses (streaming bodies pass through unchanged).
- Verification runs synchronously in the response path (bounded by `verify_timeout_ms`, fails open).

## Next
1. Live test with a real Tavily key and a real model; tune on real results.
2. Build the evaluation set (50-100 dated claims) and report precision/recall.
3. LLM-based claim extraction and the LLM judge, measured against the heuristic baseline.
4. Demo UI (raw vs. checked answer), then pitch deck.

## Remaining open items
- Exact secret/env-var syntax for the Tavily key in plugin config (provider keys use `"env.NAME"`; confirm plugin `config` values are resolved the same way).
- Content-Length handling after body rewrite (worked in the test; re-check with large bodies).
- Streaming responses (still a stretch goal).
- Claim extraction, volatility classification, Tavily verification and scoring (next milestones).

## Evaluation plan
- Dataset: 50-100 time-sensitive claims with known current truth (date-stamped).
- Metrics: precision/recall of stale detection, verdict accuracy, latency, cost per verified claim.
- Baseline: raw LLM answer with no checking.

## Build plan
Order of work, no dates yet:
1. Read Bifrost plugin docs, run a hello-world plugin.
2. Claim extraction and classification.
3. Tavily verification and scoring.
4. Report output and caching.
5. Eval dataset and numbers.
6. Demo UI.
7. README, tests, pitch deck, submission.

## Risks
- Plugin API may not support response mutation: fall back to a sidecar service behind Bifrost.
- Latency from verification: async mode, caching, verify only volatile claims.
- Verifier errors: show `unverifiable` rather than guess.
