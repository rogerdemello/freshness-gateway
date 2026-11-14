package main

import (
	"fmt"
	"strings"
	"testing"
)

// Offline evaluation of claim extraction + the heuristic verdict logic.
//
// Each case is a claim sentence plus FROZEN search results (a Tavily-style summary and page snippets)
// and the verdict a careful human would give. This measures the decision logic on controlled evidence,
// including adversarial wording ("up from $20", "v3 is deprecated"). It does NOT measure how often
// live web search returns good evidence; that needs the live run (scripts/live-test.sh).
//
// Run with output:  go test -run TestEvalSuite -v

type evalCase struct {
	name    string
	text    string // the sentence the model "said"
	wantCat string
	answer  string // frozen search summary ("" = none)
	docs    []string
	want    string // human verdict: current | stale | unverifiable
}

var evalCases = []evalCase{
	// ---- pricing: current ----
	{"price/current/summary+doc", "The Pro plan costs $20 per month.", catPricing, "The Pro plan costs $20 per month.", []string{"Pro: $20/month"}, verdictCurrent},
	{"price/current/decimal", "The Basic plan is $9.50 per month.", catPricing, "", []string{"Basic costs $9.5 monthly", "Plan: $9.50/mo"}, verdictCurrent},
	{"price/current/thousands", "The license costs $1,299.", catPricing, "", []string{"License price $1299.00 one-time", "Buy for $1,299"}, verdictCurrent},
	{"price/current/doc-only", "The Team plan is $60 per seat.", catPricing, "", []string{"Team: $60 per seat per month"}, verdictCurrent},
	// ---- pricing: stale ----
	{"price/stale/summary", "The Pro plan costs $20 per month.", catPricing, "The Pro plan now costs $25 per month.", []string{"Pro $25/mo"}, verdictStale},
	{"price/stale/two-docs", "The Pro plan costs $20 per month.", catPricing, "", []string{"Pro plan is $25 per month", "Pricing: Pro $25/mo"}, verdictStale},
	{"price/stale/adversarial-up-from", "The Pro plan costs $20 per month.", catPricing, "The Pro plan costs $25 per month.", []string{"As of September the Pro plan is $25/month, up from $20."}, verdictStale},
	{"price/stale/small-unit-price", "Storage costs $0.023 per GB.", catPricing, "Storage now costs $0.021 per GB.", []string{"$0.021 per GB-month"}, verdictStale},
	{"price/stale/per-token", "The API costs $10 per million tokens.", catPricing, "The API costs $15 per million tokens.", []string{"Input: $15 per 1M tokens"}, verdictStale},
	// known miss: only one page and no summary, so the heuristic refuses to call it stale
	{"price/stale/single-source-no-summary", "The Pro plan costs $20 per month.", catPricing, "", []string{"Pro: $25 per month"}, verdictStale},
	// ---- pricing: unverifiable ----
	{"price/unverifiable/unrelated-price", "The Pro plan costs $20 per month.", catPricing, "", []string{"Team is $99 per month"}, verdictUnverifiable},
	{"price/unverifiable/no-prices", "The Pro plan costs $20 per month.", catPricing, "", []string{"Welcome to our pricing page"}, verdictUnverifiable},
	// ---- versions: current ----
	{"version/current/major-line", "The API is on version 3.", catVersion, "", []string{"Latest release v3.2 is available"}, verdictCurrent},
	{"version/current/bare-dotted", "The latest stable version of Python is 3.12.4.", catVersion, "Python 3.12.4 is the latest stable release.", []string{"Python 3.12.4 released"}, verdictCurrent},
	{"version/current/prefix-match", "Node.js release 20.11 is the current LTS.", catVersion, "", []string{"Node.js 20.11.1 LTS", "LTS line 20.11.1 maintained"}, verdictCurrent},
	// ---- versions: stale ----
	{"version/stale/summary", "The API is on version 3.", catVersion, "The current API version is v4.2.", []string{"API v4.2 released"}, verdictStale},
	{"version/stale/bare-dotted", "The latest stable version of Python is 3.8.10.", catVersion, "The latest stable Python is 3.13.1.", []string{"Python 3.13.1 is out"}, verdictStale},
	{"version/stale/adversarial-deprecated", "The API is on version 3.", catVersion, "Version 4.2 is current.", []string{"v3 is deprecated", "Upgrade from v3 to v4.2"}, verdictStale},
	{"version/stale/two-docs", "The API is on version 4.", catVersion, "", []string{"Latest: v5.0", "v5.0 changelog"}, verdictStale},
	// ---- versions: unverifiable ----
	{"version/unverifiable/no-versions", "The SDK is on version 2.1.", catVersion, "", []string{"Our SDK helps you build faster"}, verdictUnverifiable},
	// ---- regulation / company: can confirm, cannot call stale without an LLM ----
	{"reg/current/percent", "The GDPR fine can reach 4% of annual turnover.", catRegulation, "", []string{"GDPR fines up to 4% of global annual turnover"}, verdictCurrent},
	{"reg/current/year", "The GDPR came into force in 2018.", catRegulation, "", []string{"GDPR applies since May 2018"}, verdictCurrent},
	{"company/unverifiable/year", "The company was founded in 2015.", catCompany, "", []string{"Founded in 2012 in Austin"}, verdictUnverifiable},
}

func TestEvalSuite(t *testing.T) {
	type row struct{ name, want, got string }
	var rows []row
	var tp, fp, fn, tn, correct int

	for _, c := range evalCases {
		claims := extractClaims(c.text, 8)
		var claim *Claim
		for i := range claims {
			if claims[i].Category == c.wantCat {
				claim = &claims[i]
				break
			}
		}
		if claim == nil {
			t.Errorf("%s: extraction found no %s claim in %q (got %+v)", c.name, c.wantCat, c.text, claims)
			continue
		}
		var ev []Evidence
		for i, d := range c.docs {
			ev = append(ev, Evidence{Source: Source{URL: fmt.Sprintf("https://example.test/%d", i)}, Content: d})
		}
		got, _, _, _ := heuristicJudge(*claim, &SearchResult{Answer: c.answer, Evidence: ev})
		rows = append(rows, row{c.name, c.want, got})
		if got == c.want {
			correct++
		}
		switch {
		case c.want == verdictStale && got == verdictStale:
			tp++
		case c.want != verdictStale && got == verdictStale:
			fp++
			t.Logf("FALSE ALARM: %s (want %s, got stale)", c.name, c.want)
		case c.want == verdictStale && got != verdictStale:
			fn++
			t.Logf("MISSED STALE: %s (got %s)", c.name, got)
		default:
			tn++
		}
	}

	n := len(rows)
	precision := ratio(tp, tp+fp)
	recall := ratio(tp, tp+fn)
	var sb strings.Builder
	fmt.Fprintf(&sb, "\n%-45s %-13s %-13s\n", "case", "human", "plugin")
	for _, r := range rows {
		mark := " "
		if r.want != r.got {
			mark = "x"
		}
		fmt.Fprintf(&sb, "%s %-43s %-13s %-13s\n", mark, r.name, r.want, r.got)
	}
	fmt.Fprintf(&sb, "\ncases: %d | verdict accuracy: %.0f%% (%d/%d)\n", n, 100*ratio(correct, n), correct, n)
	fmt.Fprintf(&sb, "stale detection: precision %.0f%% (%d/%d) | recall %.0f%% (%d/%d) | false alarms: %d\n",
		100*precision, tp, tp+fp, 100*recall, tp, tp+fn, fp)
	t.Log(sb.String())

	if fp != 0 {
		t.Errorf("false alarms must be zero in this suite (a wrong 'stale' flag is worse than a miss), got %d", fp)
	}
	if recall < 0.85 {
		t.Errorf("stale recall %.2f below 0.85", recall)
	}
	if ratio(correct, n) < 0.9 {
		t.Errorf("verdict accuracy %.2f below 0.90", ratio(correct, n))
	}
}

func TestExtractsBareDottedVersionsOnlyWithContext(t *testing.T) {
	if cs := extractClaims("The latest stable version of Python is 3.12.4.", 8); len(cs) != 1 || cs[0].Category != catVersion || cs[0].Facts[0] != "3.12.4" {
		t.Errorf("bare version with context: %+v", cs)
	}
	// ratings, prices and percentages must not be read as versions
	for _, s := range []string{"The movie scored 4.5 out of 5.", "It costs $3.50 today.", "Growth was 4.5% last year."} {
		for _, c := range extractClaims(s, 8) {
			if c.Category == catVersion {
				t.Errorf("%q wrongly produced a version claim: %+v", s, c)
			}
		}
	}
}

func ratio(a, b int) float64 {
	if b == 0 {
		return 1
	}
	return float64(a) / float64(b)
}
