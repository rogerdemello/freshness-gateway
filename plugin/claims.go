package main

import (
	"regexp"
	"strings"
)

// Claim categories. Only volatile categories are verified against the web.
const (
	catPricing    = "pricing"
	catVersion    = "version"
	catRegulation = "regulation"
	catCompany    = "company"
)

// Claim is one checkable statement pulled out of an LLM answer.
type Claim struct {
	Text     string   `json:"text"`
	Category string   `json:"category"`
	Facts    []string `json:"facts"` // the concrete values to verify, e.g. "$20", "3"
}

var (
	priceRe      = regexp.MustCompile(`[$€£]\s?\d[\d,]*(?:\.\d+)?`)
	// Group 1: prefixed ("v4.2", "version 3", "release 12"). Group 2: bare dotted number ("3.12.4"),
	// which only counts as a version when the sentence has a version-ish keyword (see versionKeywordRe).
	versionRe        = regexp.MustCompile(`(?i)\b(?:v|version\s+|release\s+)(\d+(?:\.\d+){0,2})\b|\b(\d+\.\d+(?:\.\d+)?)\b`)
	versionKeywordRe = regexp.MustCompile(`(?i)\b(version|versions|release[ds]?|latest|stable|upgrade[ds]?|sdk|api|runtime|python|node|nodejs|java|golang|rust|ruby|php|kubernetes|react|linux|ios|android|windows|macos|ubuntu|debian|chrome|firefox)\b`)
	yearRe       = regexp.MustCompile(`\b(?:19|20)\d{2}\b`)
	percentRe    = regexp.MustCompile(`\d+(?:\.\d+)?\s?%`)
	bigNumberRe  = regexp.MustCompile(`\b\d{1,3}(?:,\d{3})+\b|\b\d{4,}\b`)
	regKeywordRe = regexp.MustCompile(`(?i)\b(law|act|regulation|directive|gdpr|hipaa|statute|legislation|compliance|tax rate|banned|illegal|legal|mandatory|fine of)\b`)
	coKeywordRe  = regexp.MustCompile(`(?i)\b(ceo|cto|cfo|founder|founded|headquarter\w*|employees|acquired|acquisition|valuation|revenue|ipo|merged)\b`)

	sentenceRe = regexp.MustCompile(`(?:[.!?]+["')\]]*\s+|\n+)`)
	clauseRe   = regexp.MustCompile(`(?i)\s+(?:and|but|while|whereas)\s+|;\s*`)
)

// extractClaims returns up to max volatile claims found in text. Stable
// statements (no price, version, regulation or company fact) are skipped.
func extractClaims(text string, max int) []Claim {
	if max <= 0 {
		max = 8
	}
	var out []Claim
	seen := map[string]bool{}
	add := func(cs []Claim) {
		for _, c := range cs {
			k := c.Category + "|" + strings.ToLower(c.Text)
			if seen[k] || len(out) >= max {
				continue
			}
			seen[k] = true
			out = append(out, c)
		}
	}
	for _, s := range sentenceRe.Split(text, -1) {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		cs := classifyClause(s)
		if distinctCategories(cs) > 1 {
			if parts := clauseRe.Split(s, -1); len(parts) > 1 {
				cs = nil
				for _, p := range parts {
					if p = strings.TrimSpace(p); p != "" {
						cs = append(cs, classifyClause(p)...)
					}
				}
			}
		}
		add(cs)
	}
	return out
}

func distinctCategories(cs []Claim) int {
	m := map[string]bool{}
	for _, c := range cs {
		m[c.Category] = true
	}
	return len(m)
}

// classifyClause finds the volatile facts in one clause or sentence.
func classifyClause(s string) []Claim {
	var out []Claim
	if f := priceRe.FindAllString(s, -1); len(f) > 0 {
		out = append(out, Claim{Text: s, Category: catPricing, Facts: normalizeAll(f)})
	}
	// Scan for versions with prices and percentages blanked out so "$3.50" or "4.5%" are not read as versions.
	scan := percentRe.ReplaceAllString(priceRe.ReplaceAllString(s, " "), " ")
	var vf []string
	for _, x := range versionRe.FindAllStringSubmatch(scan, -1) {
		if x[1] != "" {
			vf = append(vf, x[1])
		} else if x[2] != "" && versionKeywordRe.MatchString(s) {
			vf = append(vf, x[2])
		}
	}
	if vf = normalizeAll(vf); len(vf) > 0 {
		out = append(out, Claim{Text: s, Category: catVersion, Facts: vf})
	}
	if regKeywordRe.MatchString(s) {
		if f := numericFacts(s); len(f) > 0 {
			out = append(out, Claim{Text: s, Category: catRegulation, Facts: f})
		}
	}
	if coKeywordRe.MatchString(s) {
		if f := numericFacts(s); len(f) > 0 {
			out = append(out, Claim{Text: s, Category: catCompany, Facts: f})
		}
	}
	return out
}

func numericFacts(s string) []string {
	var f []string
	f = append(f, yearRe.FindAllString(s, -1)...)
	f = append(f, percentRe.FindAllString(s, -1)...)
	f = append(f, bigNumberRe.FindAllString(s, -1)...)
	return normalizeAll(f)
}

func normalizeAll(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range in {
		x = strings.TrimSpace(strings.ReplaceAll(x, " ", ""))
		if x != "" && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}
