package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Verdicts.
const (
	verdictCurrent      = "current"
	verdictStale        = "stale"
	verdictUnverifiable = "unverifiable"
)

// Source is one web page used as evidence.
type Source struct {
	Title     string `json:"title,omitempty"`
	URL       string `json:"url"`
	Published string `json:"published,omitempty"`
}

// ClaimResult is the freshness verdict for one claim.
type ClaimResult struct {
	Claim      string   `json:"claim"`
	Category   string   `json:"category"`
	Verdict    string   `json:"verdict"`
	Score      float64  `json:"freshness_score"`
	Correction string   `json:"suggested_correction,omitempty"`
	Reason     string   `json:"reason,omitempty"`
	Sources    []Source `json:"sources,omitempty"`
	Cached     bool     `json:"cached,omitempty"`
}

// Evidence is the text of one search hit.
type Evidence struct {
	Source
	Content string
}

// SearchResult is what the search backend returns for a query.
type SearchResult struct {
	Answer   string
	Evidence []Evidence
}

// ---------- Tavily client ----------

func tavilySearch(ctx context.Context, c Config, query string) (*SearchResult, error) {
	body, _ := json.Marshal(map[string]any{
		"query":          query,
		"search_depth":   "basic",
		"max_results":    c.MaxResults,
		"include_answer": true,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.TavilyBaseURL, "/")+"/search", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.TavilyAPIKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tavily http %d", resp.StatusCode)
	}
	var parsed struct {
		Answer  string `json:"answer"`
		Results []struct {
			Title         string `json:"title"`
			URL           string `json:"url"`
			Content       string `json:"content"`
			PublishedDate string `json:"published_date"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	out := &SearchResult{Answer: parsed.Answer}
	for _, r := range parsed.Results {
		out.Evidence = append(out.Evidence, Evidence{
			Source:  Source{Title: r.Title, URL: r.URL, Published: r.PublishedDate},
			Content: r.Content,
		})
	}
	return out, nil
}

// ---------- verification ----------

// searchFunc is swapped out in tests.
var searchFunc = tavilySearch

// buildQuery puts the claim first (search engines weight early terms) and adds the user's
// question as context so a claim like "the API is on version 3" keeps its subject.
func buildQuery(userQuestion string, c Claim) string {
	q := strings.Join(strings.Fields(c.Text), " ")
	if len(q) > 250 {
		q = q[:250]
	}
	q += " current " + strconv.Itoa(time.Now().Year())
	if uq := strings.Join(strings.Fields(userQuestion), " "); uq != "" {
		if len(uq) > 100 {
			uq = uq[:100]
		}
		q += " (context: " + uq + ")"
	}
	return q
}

// verifyClaim checks one claim against the live web. It never returns an error:
// any failure becomes an "unverifiable" result (fail open).
func verifyClaim(ctx context.Context, c Config, userQuestion string, claim Claim) ClaimResult {
	res := ClaimResult{Claim: claim.Text, Category: claim.Category, Verdict: verdictUnverifiable, Score: 0.5}
	if c.TavilyAPIKey == "" {
		res.Reason = "tavily_api_key not configured"
		return res
	}
	key := cacheKey(claim)
	if hit, ok := cacheGet(key); ok {
		hit.Cached = true
		return hit
	}
	sr, err := searchFunc(ctx, c, buildQuery(userQuestion, claim))
	if err != nil {
		res.Reason = "search failed: " + err.Error()
		return res
	}
	if len(sr.Evidence) == 0 && sr.Answer == "" {
		res.Reason = "no web results"
		return res
	}

	verdict, score, correction, reason := "", 0.0, "", ""
	if c.JudgeModel != "" && c.BifrostBaseURL != "" {
		v, corr, why, jerr := llmJudge(ctx, c, claim, sr)
		if jerr == nil {
			verdict, correction, reason = v, corr, why
			score = scoreFor(v, len(sr.Evidence))
		}
	}
	if verdict == "" {
		verdict, score, correction, reason = heuristicJudge(claim, sr)
	}

	res.Verdict, res.Score, res.Correction, res.Reason = verdict, score, correction, reason
	res.Sources = topSources(sr, 3)
	if verdict != verdictUnverifiable {
		cachePut(key, res, c.ttlFor(claim.Category))
	}
	return res
}

func topSources(sr *SearchResult, n int) []Source {
	var out []Source
	for i, e := range sr.Evidence {
		if i >= n {
			break
		}
		out = append(out, e.Source)
	}
	return out
}

func scoreFor(verdict string, evidenceCount int) float64 {
	switch verdict {
	case verdictCurrent:
		return minF(1.0, 0.7+0.1*float64(evidenceCount))
	case verdictStale:
		return 0.15
	}
	return 0.5
}

func minF(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

// ---------- heuristic judge (works without an LLM) ----------

func heuristicJudge(claim Claim, sr *SearchResult) (verdict string, score float64, correction, reason string) {
	docs := make([]string, 0, len(sr.Evidence)+1)
	for _, e := range sr.Evidence {
		docs = append(docs, e.Content)
	}
	answer := sr.Answer

	switch claim.Category {
	case catPricing:
		return judgeValues(claim, docs, answer, priceRe, normPrice, "price")
	case catVersion:
		return judgeValues(claim, withoutPrices(docs), withoutPrices([]string{answer})[0], versionRe, normVersion, "version")
	default:
		// regulation / company: only confirm; we cannot reliably call these stale without an LLM.
		joined := strings.ToLower(strings.Join(append(docs, answer), " "))
		found := 0
		for _, f := range claim.Facts {
			if strings.Contains(joined, strings.ToLower(strings.ReplaceAll(f, ",", ""))) || strings.Contains(joined, strings.ToLower(f)) {
				found++
			}
		}
		if len(claim.Facts) > 0 && found == len(claim.Facts) {
			return verdictCurrent, scoreFor(verdictCurrent, len(sr.Evidence)), "", "all stated facts appear in current web sources"
		}
		return verdictUnverifiable, 0.5, "", "could not confirm these facts from web sources (enable judge_model for deeper checks)"
	}
}

// normPrice turns "$1,299.00" or "$ 20" into "1299.00" / "20" (currency symbol and separators removed).
func normPrice(s string) string {
	s = strings.NewReplacer(",", "", " ", "").Replace(s)
	s = strings.TrimLeft(s, "$€£")
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}

// normVersion extracts the dotted number from "v3.2", "version 3" or a bare "3.2".
func normVersion(s string) string {
	if m := versionRe.FindStringSubmatch(s); m != nil {
		if m[1] != "" {
			return m[1]
		}
		return m[2]
	}
	return s
}

// withoutPrices blanks out currency amounts so "$25.00" is not read as version 25.00.
func withoutPrices(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = priceRe.ReplaceAllString(s, " ")
	}
	return out
}

// versionsEqual treats "3" and "3.2" as the same major line.
func versionsEqual(claimed, seen string) bool {
	return claimed == seen || strings.HasPrefix(seen, claimed+".") || strings.HasPrefix(claimed, seen+".")
}

// judgeValues compares claimed values against the values found in evidence.
func judgeValues(claim Claim, docs []string, answer string, re *regexp.Regexp,
	norm func(string) string, what string) (string, float64, string, string) {

	isVersion := what == "version"
	match := func(claimed, seen string) bool {
		if isVersion {
			return versionsEqual(claimed, seen)
		}
		return claimed == seen
	}
	var claimed []string
	for _, f := range claim.Facts {
		claimed = append(claimed, norm(f))
	}

	allMatched := func(seen []string) bool {
		if len(claimed) == 0 {
			return false
		}
		for _, c := range claimed {
			ok := false
			for _, s := range seen {
				if match(c, s) {
					ok = true
					break
				}
			}
			if !ok {
				return false
			}
		}
		return true
	}

	// The search engine's own summary is the best single signal. If it names a value and
	// that value is not the claimed one, the claim is outdated even when an old page still
	// mentions the claimed value (e.g. "up from $20", "v3 is deprecated").
	if ans := valuesInRaw(answer, re, norm); len(ans) > 0 {
		var ansNorm []string
		for _, a := range ans {
			ansNorm = append(ansNorm, a.norm)
		}
		if !allMatched(ansNorm) {
			return verdictStale, scoreFor(verdictStale, 0), ans[0].raw,
				fmt.Sprintf("current web summary gives %s, not %s", ans[0].raw, strings.Join(claim.Facts, ", "))
		}
	}

	// support: number of documents containing every claimed value
	support := 0
	for _, d := range append(append([]string{}, docs...), answer) {
		if d != "" && allMatched(valuesIn(d, re, norm)) {
			support++
		}
	}
	if support > 0 {
		return verdictCurrent, scoreFor(verdictCurrent, support), "", fmt.Sprintf("%s confirmed by %d web source(s)", what, support)
	}

	// no support: look for a consistent different value
	counts := map[string]int{}
	order := []string{}
	display := map[string]string{}
	for _, d := range docs {
		for _, s := range valuesInRaw(d, re, norm) {
			if counts[s.norm] == 0 {
				order = append(order, s.norm)
				display[s.norm] = s.raw
			}
			counts[s.norm]++
		}
	}
	inAnswer := map[string]bool{}
	for _, s := range valuesInRaw(answer, re, norm) {
		inAnswer[s.norm] = true
		if counts[s.norm] == 0 {
			order = append(order, s.norm)
			display[s.norm] = s.raw
		}
		counts[s.norm] += 2 // the search engine's own summary counts extra
	}
	best, bestN := "", 0
	for _, k := range order {
		if counts[k] > bestN {
			best, bestN = k, counts[k]
		}
	}
	// Only call it stale when the evidence is consistent: the summary names it, or 2+ sources agree.
	if best != "" && (inAnswer[best] || bestN >= 2) {
		return verdictStale, scoreFor(verdictStale, 0), display[best],
			fmt.Sprintf("web sources show %s, not %s", display[best], strings.Join(claim.Facts, ", "))
	}
	return verdictUnverifiable, 0.5, "", "web sources did not clearly confirm or contradict this " + what
}

type valRaw struct{ norm, raw string }

func valuesInRaw(d string, re *regexp.Regexp, norm func(string) string) []valRaw {
	var out []valRaw
	seen := map[string]bool{}
	for _, m := range re.FindAllString(d, -1) {
		n := norm(m)
		if !seen[n] {
			seen[n] = true
			out = append(out, valRaw{n, strings.TrimSpace(m)})
		}
	}
	return out
}

func valuesIn(d string, re *regexp.Regexp, norm func(string) string) []string {
	var out []string
	for _, v := range valuesInRaw(d, re, norm) {
		out = append(out, v.norm)
	}
	return out
}

// ---------- optional LLM judge (through the Bifrost gateway itself) ----------

const skipHeader = "x-freshness-skip"

func llmJudge(ctx context.Context, c Config, claim Claim, sr *SearchResult) (verdict, correction, reason string, err error) {
	var ev strings.Builder
	if sr.Answer != "" {
		ev.WriteString("Search summary: " + sr.Answer + "\n")
	}
	for i, e := range sr.Evidence {
		if i >= 4 {
			break
		}
		content := e.Content
		if len(content) > 600 {
			content = content[:600]
		}
		fmt.Fprintf(&ev, "[%d] %s (%s): %s\n", i+1, e.Title, e.URL, content)
	}
	prompt := "Claim: " + claim.Text + "\n\nEvidence from the live web:\n" + ev.String() +
		"\nDecide if the claim is still true today. Reply with ONLY a JSON object: " +
		`{"verdict":"current|stale|unverifiable","correction":"<corrected statement or empty>","reason":"<one short sentence>"}`
	body, _ := json.Marshal(map[string]any{
		"model": c.JudgeModel,
		"messages": []map[string]string{
			{"role": "system", "content": "You verify whether factual claims are up to date using only the provided evidence."},
			{"role": "user", "content": prompt},
		},
		"temperature": 0,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BifrostBaseURL, "/")+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(skipHeader, "1") // stops this plugin from re-checking its own judge call
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", "", "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", "", "", fmt.Errorf("judge http %d", resp.StatusCode)
	}
	text, err := firstChoiceText(raw)
	if err != nil {
		return "", "", "", err
	}
	return parseJudgeJSON(text)
}

func parseJudgeJSON(text string) (verdict, correction, reason string, err error) {
	start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return "", "", "", fmt.Errorf("no JSON in judge reply")
	}
	var j struct {
		Verdict    string `json:"verdict"`
		Correction string `json:"correction"`
		Reason     string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), &j); err != nil {
		return "", "", "", err
	}
	switch j.Verdict {
	case verdictCurrent, verdictStale, verdictUnverifiable:
		return j.Verdict, j.Correction, j.Reason, nil
	}
	return "", "", "", fmt.Errorf("bad verdict %q", j.Verdict)
}

// ---------- cache (TTL by claim volatility) ----------

type cacheEntry struct {
	res ClaimResult
	exp time.Time
}

var (
	cacheMu sync.Mutex
	cacheM  = map[string]cacheEntry{}
)

func cacheKey(c Claim) string {
	return c.Category + "|" + strings.ToLower(strings.Join(strings.Fields(c.Text), " "))
}

func cacheGet(k string) (ClaimResult, bool) {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	e, ok := cacheM[k]
	if !ok || time.Now().After(e.exp) {
		delete(cacheM, k)
		return ClaimResult{}, false
	}
	return e.res, true
}

func cachePut(k string, r ClaimResult, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if len(cacheM) > 2000 { // simple bound
		cacheM = map[string]cacheEntry{}
	}
	cacheM[k] = cacheEntry{res: r, exp: time.Now().Add(ttl)}
}

func cacheReset() {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	cacheM = map[string]cacheEntry{}
}
