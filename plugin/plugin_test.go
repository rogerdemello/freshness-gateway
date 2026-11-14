package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
)

func TestExtractClaimsSplitsMixedSentence(t *testing.T) {
	cs := extractClaims("The Pro plan costs $20 per month and the API is on version 3.", 8)
	if len(cs) != 2 {
		t.Fatalf("want 2 claims, got %d: %+v", len(cs), cs)
	}
	if cs[0].Category != catPricing || cs[0].Facts[0] != "$20" {
		t.Errorf("bad pricing claim: %+v", cs[0])
	}
	if cs[1].Category != catVersion || cs[1].Facts[0] != "3" {
		t.Errorf("bad version claim: %+v", cs[1])
	}
}

func TestExtractClaimsSkipsStableFacts(t *testing.T) {
	if cs := extractClaims("Paris is the capital of France. Water boils at 100 degrees.", 8); len(cs) != 0 {
		t.Errorf("stable statements should yield no claims, got %+v", cs)
	}
}

func TestExtractClaimsRegulationAndCompany(t *testing.T) {
	cs := extractClaims("The GDPR fine can reach 4% of revenue. The company was founded in 2015.", 8)
	cats := map[string]bool{}
	for _, c := range cs {
		cats[c.Category] = true
	}
	if !cats[catRegulation] || !cats[catCompany] {
		t.Errorf("expected regulation and company claims, got %+v", cs)
	}
}

func TestExtractClaimsRespectsMax(t *testing.T) {
	text := "A costs $1. B costs $2. C costs $3. D costs $4."
	if cs := extractClaims(text, 2); len(cs) != 2 {
		t.Errorf("max not respected: %d", len(cs))
	}
}

func ev(content string) Evidence {
	return Evidence{Source: Source{URL: "https://example.com/" + content[:3]}, Content: content}
}

func TestHeuristicPriceCurrent(t *testing.T) {
	cl := Claim{Text: "The Pro plan costs $20 per month", Category: catPricing, Facts: []string{"$20"}}
	v, score, corr, _ := heuristicJudge(cl, &SearchResult{Evidence: []Evidence{ev("Pro plan: $20/month billed monthly"), ev("Pricing $20 per seat")}})
	if v != verdictCurrent || score < 0.8 || corr != "" {
		t.Errorf("got %s %.2f %q", v, score, corr)
	}
}

func TestHeuristicPriceStaleWithCorrection(t *testing.T) {
	cl := Claim{Text: "The Pro plan costs $20 per month", Category: catPricing, Facts: []string{"$20"}}
	sr := &SearchResult{
		Answer:   "The Pro plan now costs $25 per month.",
		Evidence: []Evidence{ev("Pro plan is $25 per month since January"), ev("Pricing update: Pro $25/mo")},
	}
	v, score, corr, _ := heuristicJudge(cl, sr)
	if v != verdictStale || corr != "$25" || score > 0.2 {
		t.Errorf("got %s %.2f %q", v, score, corr)
	}
}

func TestHeuristicPriceUnverifiableWhenEvidenceWeak(t *testing.T) {
	cl := Claim{Text: "The Pro plan costs $20 per month", Category: catPricing, Facts: []string{"$20"}}
	sr := &SearchResult{Evidence: []Evidence{ev("Team plan is $99, Enterprise is custom")}}
	if v, _, _, _ := heuristicJudge(cl, sr); v != verdictUnverifiable {
		t.Errorf("one stray price should not make a claim stale, got %s", v)
	}
}

func TestHeuristicVersionMajorMatch(t *testing.T) {
	cl := Claim{Text: "the API is on version 3", Category: catVersion, Facts: []string{"3"}}
	if v, _, _, _ := heuristicJudge(cl, &SearchResult{Evidence: []Evidence{ev("Latest release v3.2 is available")}}); v != verdictCurrent {
		t.Errorf("3 should match v3.2, got %s", v)
	}
}

func TestHeuristicVersionStale(t *testing.T) {
	cl := Claim{Text: "the API is on version 3", Category: catVersion, Facts: []string{"3"}}
	sr := &SearchResult{Answer: "The current API version is v4.1.", Evidence: []Evidence{ev("API v4.1 released"), ev("Migrate to v4.1")}}
	v, _, corr, _ := heuristicJudge(cl, sr)
	if v != verdictStale || corr != "v4.1" {
		t.Errorf("got %s %q", v, corr)
	}
}

func TestSummaryOverridesStrayMentionOfOldValue(t *testing.T) {
	price := Claim{Text: "The Pro plan costs $20 per month", Category: catPricing, Facts: []string{"$20"}}
	sr := &SearchResult{
		Answer:   "The Pro plan now costs $25 per month.",
		Evidence: []Evidence{ev("As of September the Pro plan is $25/month, up from $20.")},
	}
	if v, _, corr, _ := heuristicJudge(price, sr); v != verdictStale || corr != "$25" {
		t.Errorf("old price in 'up from' text must not confirm: got %s %q", v, corr)
	}

	ver := Claim{Text: "the API is on version 3", Category: catVersion, Facts: []string{"3"}}
	sr2 := &SearchResult{
		Answer:   "The current API version is v4.2.",
		Evidence: []Evidence{ev("API v4.2 released. v3 is deprecated."), ev("Upgrade from v3 to v4.2")},
	}
	if v, _, corr, _ := heuristicJudge(ver, sr2); v != verdictStale || corr != "v4.2" {
		t.Errorf("deprecated old version must not confirm: got %s %q", v, corr)
	}

	// when the summary agrees with the claim it stays current
	sr3 := &SearchResult{Answer: "Pro costs $20 per month.", Evidence: []Evidence{ev("Pro $20/month")}}
	if v, _, _, _ := heuristicJudge(price, sr3); v != verdictCurrent {
		t.Errorf("agreeing summary should be current, got %s", v)
	}
}

func TestBuildQueryPutsClaimFirst(t *testing.T) {
	q := buildQuery("What does Pro cost and which API version?", Claim{Text: "the API is on version 3"})
	if !strings.HasPrefix(q, "the API is on version 3 current ") || !strings.Contains(q, "(context: What does Pro cost") {
		t.Errorf("query: %q", q)
	}
}

func TestNormPrice(t *testing.T) {
	for in, want := range map[string]string{"$20": "20", "$1,299.00": "1299", "€ 9.50": "9.5", "£7": "7"} {
		if got := normPrice(in); got != want {
			t.Errorf("normPrice(%q)=%q want %q", in, got, want)
		}
	}
}

func fakeSearch(sr *SearchResult, err error, calls *int) func(context.Context, Config, string) (*SearchResult, error) {
	return func(context.Context, Config, string) (*SearchResult, error) {
		if calls != nil {
			*calls++
		}
		return sr, err
	}
}

func TestVerifyClaimCachesAndFailsOpen(t *testing.T) {
	cacheReset()
	orig := searchFunc
	defer func() { searchFunc = orig }()
	c := defaultConfig()
	c.TavilyAPIKey = "k"
	cl := Claim{Text: "Pro costs $20", Category: catPricing, Facts: []string{"$20"}}

	calls := 0
	searchFunc = fakeSearch(&SearchResult{Evidence: []Evidence{ev("Pro is $20 a month")}}, nil, &calls)
	r1 := verifyClaim(context.Background(), c, "q", cl)
	r2 := verifyClaim(context.Background(), c, "q", cl)
	if r1.Verdict != verdictCurrent || !r2.Cached || calls != 1 {
		t.Errorf("cache: r1=%+v r2cached=%v calls=%d", r1, r2.Cached, calls)
	}

	cacheReset()
	searchFunc = fakeSearch(nil, context.DeadlineExceeded, nil)
	r3 := verifyClaim(context.Background(), c, "q", cl)
	if r3.Verdict != verdictUnverifiable || !strings.Contains(r3.Reason, "search failed") {
		t.Errorf("failure should be unverifiable: %+v", r3)
	}

	c.TavilyAPIKey = ""
	if r4 := verifyClaim(context.Background(), c, "q", cl); r4.Verdict != verdictUnverifiable {
		t.Errorf("missing key should be unverifiable: %+v", r4)
	}
}

func TestCacheExpires(t *testing.T) {
	cacheReset()
	cachePut("k", ClaimResult{Claim: "x"}, 10*time.Millisecond)
	if _, ok := cacheGet("k"); !ok {
		t.Fatal("should hit")
	}
	time.Sleep(20 * time.Millisecond)
	if _, ok := cacheGet("k"); ok {
		t.Fatal("should have expired")
	}
}

func TestTavilyClientParsesResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search" || r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(401)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"answer":  "It is $25.",
			"results": []map[string]any{{"title": "Pricing", "url": "https://x.test/p", "content": "Pro $25", "published_date": "2026-10-01"}},
		})
	}))
	defer srv.Close()
	c := defaultConfig()
	c.TavilyBaseURL, c.TavilyAPIKey = srv.URL, "secret"
	sr, err := tavilySearch(context.Background(), c, "pro plan price")
	if err != nil || sr.Answer != "It is $25." || len(sr.Evidence) != 1 || sr.Evidence[0].Published != "2026-10-01" {
		t.Fatalf("bad parse: %+v err=%v", sr, err)
	}
	c.TavilyAPIKey = "wrong"
	if _, err := tavilySearch(context.Background(), c, "x"); err == nil {
		t.Error("expected error on 401")
	}
}

func TestParseJudgeJSON(t *testing.T) {
	v, corr, _, err := parseJudgeJSON("Sure!\n```json\n{\"verdict\":\"stale\",\"correction\":\"$25\",\"reason\":\"price rose\"}\n```")
	if err != nil || v != verdictStale || corr != "$25" {
		t.Errorf("got %s %q %v", v, corr, err)
	}
	if _, _, _, err := parseJudgeJSON(`{"verdict":"maybe"}`); err == nil {
		t.Error("bad verdict should error")
	}
	if _, _, _, err := parseJudgeJSON("no json here"); err == nil {
		t.Error("missing json should error")
	}
}

func TestBuildReportEndToEnd(t *testing.T) {
	cacheReset()
	orig := searchFunc
	defer func() { searchFunc = orig }()
	searchFunc = func(_ context.Context, _ Config, q string) (*SearchResult, error) {
		if strings.Contains(q, "version") {
			return &SearchResult{Answer: "Current API version is v4.2", Evidence: []Evidence{ev("v4.2 is out"), ev("upgrade to v4.2")}}, nil
		}
		return &SearchResult{Answer: "Pro is $25/month", Evidence: []Evidence{ev("Pro plan $25 per month")}}, nil
	}
	c := defaultConfig()
	c.TavilyAPIKey = "k"
	rep := buildReport(context.Background(), c, "What does Pro cost?", "The Pro plan costs $20 per month and the API is on version 3.")
	if rep.Checked != 2 || rep.Stale != 2 || rep.Overall > 0.2 {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if !strings.Contains(rep.Summary, "2 of 2") {
		t.Errorf("summary: %q", rep.Summary)
	}
}

func TestBuildReportTimeoutFailsOpen(t *testing.T) {
	cacheReset()
	orig := searchFunc
	defer func() { searchFunc = orig }()
	searchFunc = func(ctx context.Context, _ Config, _ string) (*SearchResult, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	c := defaultConfig()
	c.TavilyAPIKey, c.VerifyTimeoutMS = "k", 50
	start := time.Now()
	rep := buildReport(context.Background(), c, "q", "It costs $20 per month.")
	if time.Since(start) > time.Second || rep.Claims[0].Verdict != verdictUnverifiable {
		t.Errorf("timeout not enforced: %v %+v", time.Since(start), rep.Claims)
	}
}

func TestBuildReportNoClaims(t *testing.T) {
	rep := buildReport(context.Background(), defaultConfig(), "q", "Paris is in France.")
	if rep.Checked != 0 || rep.Overall != 1.0 || rep.Summary == "" {
		t.Errorf("%+v", rep)
	}
}

func TestPostHookRewritesBodyAndSkipsJudgeCalls(t *testing.T) {
	cacheReset()
	orig := searchFunc
	defer func() { searchFunc = orig }()
	searchFunc = fakeSearch(&SearchResult{Answer: "It is $25", Evidence: []Evidence{ev("Pro $25 per month"), ev("Plan costs $25")}}, nil, nil)
	cfg = defaultConfig()
	cfg.TavilyAPIKey = "k"

	reqBody := []byte(`{"model":"m","messages":[{"role":"user","content":"What does Pro cost?"}]}`)
	respBody := []byte(`{"id":"1","choices":[{"message":{"role":"assistant","content":"Pro costs $20 per month."}}]}`)

	req := &schemas.HTTPRequest{Body: reqBody, Headers: map[string]string{}}
	resp := &schemas.HTTPResponse{StatusCode: 200, Body: append([]byte{}, respBody...), Headers: map[string]string{}}
	if err := HTTPTransportPostHook(nil, req, resp); err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(resp.Body, &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc["freshness"]; !ok || doc["choices"] == nil || doc["id"] == nil {
		t.Fatalf("freshness not added or original fields lost: %s", resp.Body)
	}
	if resp.Headers["x-freshness-stale-claims"] != "1" {
		t.Errorf("headers: %+v", resp.Headers)
	}

	// judge calls carry the skip header and must be left alone
	req2 := &schemas.HTTPRequest{Body: reqBody, Headers: map[string]string{skipHeader: "1"}}
	resp2 := &schemas.HTTPResponse{StatusCode: 200, Body: append([]byte{}, respBody...), Headers: map[string]string{}}
	_ = HTTPTransportPostHook(nil, req2, resp2)
	if string(resp2.Body) != string(respBody) {
		t.Errorf("skip header ignored: %s", resp2.Body)
	}

	// non-chat bodies and errors pass through untouched
	resp3 := &schemas.HTTPResponse{StatusCode: 200, Body: []byte("data: {...}\n\n"), Headers: map[string]string{}}
	_ = HTTPTransportPostHook(nil, req, resp3)
	resp4 := &schemas.HTTPResponse{StatusCode: 500, Body: append([]byte{}, respBody...), Headers: map[string]string{}}
	_ = HTTPTransportPostHook(nil, req, resp4)
	if string(resp3.Body) != "data: {...}\n\n" || string(resp4.Body) != string(respBody) {
		t.Error("passthrough cases were modified")
	}
}

func TestParseConfig(t *testing.T) {
	t.Setenv("MY_TAVILY", "tvly-xyz")
	c := parseConfig(map[string]interface{}{
		"tavily_api_key":          "env.MY_TAVILY",
		"verify_timeout_ms":       float64(1500),
		"max_claims_per_response": float64(3),
		"ttl_seconds":             map[string]interface{}{"pricing": float64(60)},
		"judge_model":             "openai/gpt-4o-mini",
	})
	if c.TavilyAPIKey != "tvly-xyz" || c.VerifyTimeoutMS != 1500 || c.MaxClaims != 3 || c.TTLSeconds[catPricing] != 60 || c.TTLSeconds[catVersion] != 86400 {
		t.Errorf("%+v", c)
	}
	if def := parseConfig(nil); def.TavilyBaseURL != "https://api.tavily.com" || !def.Enabled {
		t.Errorf("defaults: %+v", def)
	}
}
