// Freshness Gateway: a Bifrost plugin that annotates LLM responses with claim freshness.
//
// For every non-streaming chat completion it:
//  1. pulls checkable, time-sensitive claims (prices, versions, regulations, company facts) out of the answer,
//  2. verifies them against live web results (Tavily),
//  3. adds a "freshness" report to the JSON body and summary headers.
//
// It fails open: any error or timeout leaves the original response intact.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
)

const (
	pluginName    = "freshness"
	reportVersion = "0.1"
)

// Config is the plugin configuration from the "config" object in config.json.
type Config struct {
	Enabled         bool
	TavilyAPIKey    string // literal, or "env.NAME" to read an environment variable
	TavilyBaseURL   string
	BifrostBaseURL  string // gateway URL for the optional LLM judge
	JudgeModel      string // e.g. "openai/gpt-4o-mini"; empty = heuristic judge only
	VerifyTimeoutMS int
	MaxClaims       int
	MaxResults      int
	TTLSeconds      map[string]int
}

func defaultConfig() Config {
	return Config{
		Enabled:         true,
		TavilyBaseURL:   "https://api.tavily.com",
		VerifyTimeoutMS: 4000,
		MaxClaims:       6,
		MaxResults:      3,
		TTLSeconds: map[string]int{
			catPricing: 3600, catVersion: 86400, catRegulation: 604800, catCompany: 86400,
		},
	}
}

func (c Config) ttlFor(cat string) time.Duration {
	if s, ok := c.TTLSeconds[cat]; ok {
		return time.Duration(s) * time.Second
	}
	return time.Hour
}

var cfg = defaultConfig()

func resolveEnv(v string) string {
	if strings.HasPrefix(v, "env.") {
		return os.Getenv(strings.TrimPrefix(v, "env."))
	}
	return v
}

func parseConfig(raw any) Config {
	c := defaultConfig()
	m, ok := raw.(map[string]interface{})
	if !ok {
		return c
	}
	str := func(k string) (string, bool) { v, ok := m[k].(string); return v, ok }
	num := func(k string) (int, bool) { v, ok := m[k].(float64); return int(v), ok }
	if v, ok := m["enabled"].(bool); ok {
		c.Enabled = v
	}
	if v, ok := str("tavily_api_key"); ok {
		c.TavilyAPIKey = resolveEnv(v)
	}
	if v, ok := str("tavily_base_url"); ok && v != "" {
		c.TavilyBaseURL = v
	}
	if v, ok := str("bifrost_base_url"); ok {
		c.BifrostBaseURL = v
	}
	if v, ok := str("judge_model"); ok {
		c.JudgeModel = v
	}
	if v, ok := num("verify_timeout_ms"); ok && v > 0 {
		c.VerifyTimeoutMS = v
	}
	if v, ok := num("max_claims_per_response"); ok && v > 0 {
		c.MaxClaims = v
	}
	if v, ok := num("max_results"); ok && v > 0 {
		c.MaxResults = v
	}
	if t, ok := m["ttl_seconds"].(map[string]interface{}); ok {
		for k, v := range t {
			if f, ok := v.(float64); ok {
				c.TTLSeconds[k] = int(f)
			}
		}
	}
	return c
}

// ---------- report ----------

// Report is the "freshness" object added to the response body.
type Report struct {
	Version     string        `json:"version"`
	Summary     string        `json:"summary"`
	Overall     float64       `json:"overall_score"`
	Checked     int           `json:"claims_checked"`
	Stale       int           `json:"stale_claims"`
	LatencyMS   int64         `json:"latency_ms"`
	Claims      []ClaimResult `json:"claims"`
	GeneratedAt string        `json:"generated_at"`
}

// buildReport extracts and verifies claims in parallel under one shared deadline.
func buildReport(parent context.Context, c Config, userQuestion, answer string) *Report {
	start := time.Now()
	claims := extractClaims(answer, c.MaxClaims)
	rep := &Report{Version: reportVersion, GeneratedAt: start.UTC().Format(time.RFC3339), Overall: 1.0}
	if len(claims) == 0 {
		rep.Summary = "no time-sensitive claims found"
		rep.LatencyMS = time.Since(start).Milliseconds()
		return rep
	}

	ctx, cancel := context.WithTimeout(parent, time.Duration(c.VerifyTimeoutMS)*time.Millisecond)
	defer cancel()

	results := make([]ClaimResult, len(claims))
	var wg sync.WaitGroup
	for i, cl := range claims {
		wg.Add(1)
		go func(i int, cl Claim) {
			defer wg.Done()
			results[i] = verifyClaim(ctx, c, userQuestion, cl)
		}(i, cl)
	}
	wg.Wait()

	var sum float64
	for _, r := range results {
		sum += r.Score
		if r.Verdict == verdictStale {
			rep.Stale++
		}
	}
	rep.Claims = results
	rep.Checked = len(results)
	rep.Overall = round2(sum / float64(len(results)))
	rep.LatencyMS = time.Since(start).Milliseconds()
	switch {
	case rep.Stale > 0:
		rep.Summary = fmt.Sprintf("%d of %d claims look outdated", rep.Stale, rep.Checked)
	default:
		rep.Summary = fmt.Sprintf("%d claims checked, none contradicted by current sources", rep.Checked)
	}
	return rep
}

func round2(f float64) float64 { return float64(int(f*100+0.5)) / 100 }

// ---------- body helpers ----------

// firstChoiceText returns choices[0].message.content from a chat completion body.
func firstChoiceText(body []byte) (string, error) {
	var d struct {
		Choices []struct {
			Message struct {
				Content any `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		return "", err
	}
	if len(d.Choices) == 0 {
		return "", fmt.Errorf("no choices")
	}
	return contentToString(d.Choices[0].Message.Content), nil
}

func contentToString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		var sb strings.Builder
		for _, p := range t {
			if m, ok := p.(map[string]any); ok {
				if s, ok := m["text"].(string); ok {
					sb.WriteString(s + " ")
				}
			}
		}
		return strings.TrimSpace(sb.String())
	}
	return ""
}

// lastUserQuestion returns the final user message of a chat request body.
func lastUserQuestion(reqBody []byte) string {
	var d struct {
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(reqBody, &d) != nil {
		return ""
	}
	for i := len(d.Messages) - 1; i >= 0; i-- {
		if d.Messages[i].Role == "user" {
			return contentToString(d.Messages[i].Content)
		}
	}
	return ""
}

// annotate adds the report to a chat completion JSON body.
func annotate(respBody []byte, rep *Report) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(respBody, &doc); err != nil {
		return nil, err
	}
	rb, err := json.Marshal(rep)
	if err != nil {
		return nil, err
	}
	doc["freshness"] = rb
	return json.Marshal(doc)
}

// ---------- plugin hooks (package-level functions, as Bifrost's dynamic loader expects) ----------

func Init(config any) error {
	cfg = parseConfig(config)
	fmt.Printf("[%s] Init: enabled=%v tavily_key_set=%v judge_model=%q timeout_ms=%d max_claims=%d\n",
		pluginName, cfg.Enabled, cfg.TavilyAPIKey != "", cfg.JudgeModel, cfg.VerifyTimeoutMS, cfg.MaxClaims)
	return nil
}

func GetName() string { return pluginName }

func PreRequestHook(_ *schemas.BifrostContext, _ *schemas.BifrostRequest) error { return nil }

func PreLLMHook(_ *schemas.BifrostContext, req *schemas.BifrostRequest) (*schemas.BifrostRequest, *schemas.LLMPluginShortCircuit, error) {
	return req, nil, nil
}

func PostLLMHook(_ *schemas.BifrostContext, resp *schemas.BifrostResponse, bifrostErr *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError, error) {
	return resp, bifrostErr, nil
}

// HTTPTransportPostHook is where the response body is rewritten.
func HTTPTransportPostHook(_ *schemas.BifrostContext, req *schemas.HTTPRequest, resp *schemas.HTTPResponse) error {
	if !cfg.Enabled || req == nil || resp == nil || resp.StatusCode != 200 || len(resp.Body) == 0 {
		return nil
	}
	if req.CaseInsensitiveHeaderLookup(skipHeader) != "" {
		return nil // our own judge call; do not recurse
	}
	answer, err := firstChoiceText(resp.Body)
	if err != nil || strings.TrimSpace(answer) == "" {
		return nil // not a chat completion, or empty
	}
	rep := buildReport(context.Background(), cfg, lastUserQuestion(req.Body), answer)
	out, err := annotate(resp.Body, rep)
	if err != nil {
		return nil // fail open
	}
	resp.Body = out
	if resp.Headers == nil {
		resp.Headers = map[string]string{}
	}
	resp.Headers["x-freshness-score"] = fmt.Sprintf("%.2f", rep.Overall)
	resp.Headers["x-freshness-stale-claims"] = fmt.Sprintf("%d", rep.Stale)
	return nil
}

func HTTPTransportResponseHeadersHook(_ *schemas.BifrostContext, _ *schemas.HTTPRequest, resp *schemas.HTTPResponseMetadata) error {
	resp.SetHeader("x-freshness-version", reportVersion)
	return nil
}

func Cleanup() error { return nil }
