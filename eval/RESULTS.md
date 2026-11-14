# Offline evaluation results

Run on 2026-11-12 with `bash scripts/test-plugin.sh` (test `TestEvalSuite` in `plugin/eval_test.go`).

**What this measures:** claim extraction plus the verdict logic, on 23 hand-labelled cases with *frozen* search results (a Tavily-style summary and page snippets). It includes adversarial wording such as "up from $20" and "v3 is deprecated" that a naive string match would mistake for confirmation.

**What this does not measure:** how often live web search returns good evidence, or how well an LLM judge performs. Those need the live run (`scripts/live-test.sh`) with real keys. The cases are written by us, so treat the numbers as a regression baseline for the logic, not as a claim about accuracy on the open web.

| Metric | Result |
|---|---|
| Cases | 23 (9 current, 10 stale, 4 unverifiable) |
| Verdict accuracy | 96% (22/23) |
| Stale detection precision | 100% (9/9) |
| Stale detection recall | 90% (9/10) |
| False alarms (current claim flagged stale) | 0 |

| Case | Human | Plugin |
|---|---|---|
| price/stale/single-source-no-summary | stale | unverifiable (known miss) |
| all other 22 cases | match | match |

The single miss is deliberate: with one source and no search summary, the plugin does not call a claim stale, because a false "stale" flag is worse than saying "unverifiable".

Also covered by unit tests: bare version numbers are read as versions only in a version-like context (ratings, prices and percentages are not), cache expiry and reuse, Tavily client parsing, timeout and fail-open behavior, and the response rewrite itself.

## Next: live evaluation
Run `bash scripts/live-test.sh` against real Tavily and a real model, record wrong verdicts here, and add them as new frozen cases.
