// Package deepseek is an optional, disabled-by-default, metered model
// endpoint used for bounded, tool-free structured reviews. It is not a coding
// agent: it receives only the packet bytes and returns JSON. The API key is
// read from a named environment variable at call time and never stored,
// logged or passed on a command line.
package deepseek

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"fusion/internal/policy"
	"fusion/internal/provider"
	"fusion/internal/redact"
)

// RouteID identifies the metered API route.
const RouteID = "deepseek/api-key-metered"

// Config is the user's explicit metered configuration.
type Config struct {
	Enabled         bool
	BaseURL         string
	APIKeyEnv       string
	Model           string
	Models          []string // allowlist
	MaxOutputTokens int
	MaxInputBytes   int
	PriceInPerMTok  float64 // USD, from the provider's pricing page (dated)
	PriceOutPerMTok float64
	PriceDate       string
}

// Endpoint is the DeepSeek review endpoint.
type Endpoint struct {
	Cfg    Config
	Client *http.Client
	Env    func(string) string // replaceable in tests
}

// New builds an endpoint.
func New(cfg Config) *Endpoint {
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.deepseek.com"
	}
	if cfg.APIKeyEnv == "" {
		cfg.APIKeyEnv = "DEEPSEEK_API_KEY"
	}
	return &Endpoint{Cfg: cfg, Client: &http.Client{Timeout: 10 * time.Minute}, Env: os.Getenv}
}

func (e *Endpoint) ID() string    { return "deepseek" }
func (e *Endpoint) Route() string { return RouteID }

// Discover never contacts the network: it reports configuration only.
func (e *Endpoint) Discover(context.Context) provider.Discovery {
	d := provider.Discovery{ID: e.ID(), LoggedIn: "no", AuthMethod: "api key"}
	if e.Env(e.Cfg.APIKeyEnv) != "" {
		d.LoggedIn = "yes"
	}
	d.Installed = e.Cfg.Enabled
	d.Notes = append(d.Notes, fmt.Sprintf("metered endpoint (review-only, no tools); key from $%s (value never shown)", e.Cfg.APIKeyEnv))
	return d
}

// Preflight enforces the metered-route rules (explicit enablement, allowlist,
// caps, prices, key present). Budget caps are enforced by the controller's ledger.
func (e *Endpoint) Preflight(_ context.Context, req provider.PreflightRequest) policy.Verdict {
	switch {
	case !e.Cfg.Enabled:
		return policy.Block(RouteID, policy.BillingMetered, "deepseek is disabled", "enable [deepseek] in Fusion config and use profile = \"metered\"")
	case !policy.ProfileAllows(req.Profile, policy.BillingMetered):
		return policy.Block(RouteID, policy.BillingMetered, "profile "+string(req.Profile)+" does not allow metered routes", "set profile = \"metered\" deliberately")
	case !contains(e.Cfg.Models, e.Cfg.Model):
		return policy.Block(RouteID, policy.BillingMetered, fmt.Sprintf("model %q is not in the deepseek allowlist", e.Cfg.Model), "")
	case e.Cfg.MaxOutputTokens <= 0 || e.Cfg.MaxInputBytes <= 0:
		return policy.Block(RouteID, policy.BillingMetered, "max_output_tokens and max_input_bytes must be set for a metered route", "")
	case e.Cfg.PriceInPerMTok <= 0 || e.Cfg.PriceOutPerMTok <= 0:
		return policy.Block(RouteID, policy.BillingUnknown, "prices are not configured, so a budget cannot be enforced", "set price_in_per_mtok, price_out_per_mtok and price_date from the pricing page")
	case e.Env(e.Cfg.APIKeyEnv) == "":
		return policy.Block(RouteID, policy.BillingMetered, "$"+e.Cfg.APIKeyEnv+" is not set", "")
	}
	return policy.Allow(RouteID, policy.BillingMetered, fmt.Sprintf("metered DeepSeek API (%s, prices as of %s)", e.Cfg.Model, orUnknown(e.Cfg.PriceDate)))
}

// Estimate returns a worst-case cost for a prompt (≈4 bytes per token input,
// full output budget), used to reserve budget before dispatch.
func (e *Endpoint) Estimate(prompt []byte) float64 {
	in := float64(len(prompt)) / 4
	return in/1e6*e.Cfg.PriceInPerMTok + float64(e.Cfg.MaxOutputTokens)/1e6*e.Cfg.PriceOutPerMTok
}

type chatResp struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
		CacheHitTokens   int64 `json:"prompt_cache_hit_tokens"`
	} `json:"usage"`
	Model string `json:"model"`
}

// Run performs one bounded, tool-free review request.
func (e *Endpoint) Run(ctx context.Context, req provider.RunRequest, sink provider.EventSink) (provider.RunResult, error) {
	start := time.Now()
	if sink == nil {
		sink = func(provider.Event) {}
	}
	if req.Profile == provider.Write || req.Profile == provider.NativeReadOnly {
		return provider.RunResult{}, provider.Errorf(provider.PermissionDenied, "deepseek endpoint only supports isolated, tool-free reviews")
	}
	if len(req.Prompt) > e.Cfg.MaxInputBytes {
		return provider.RunResult{}, provider.Errorf(provider.ContextOverflow, "packet is %d bytes, above max_input_bytes %d", len(req.Prompt), e.Cfg.MaxInputBytes)
	}
	key := e.Env(e.Cfg.APIKeyEnv)
	if key == "" {
		return provider.RunResult{}, provider.Errorf(provider.AuthFailed, "$%s is not set", e.Cfg.APIKeyEnv)
	}
	if !req.Deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, req.Deadline)
		defer cancel()
	}
	body, _ := json.Marshal(map[string]any{
		"model": e.Cfg.Model,
		"messages": []map[string]string{
			{"role": "system", "content": "Respond with a single JSON object that matches this JSON Schema exactly, and nothing else:\n" + string(req.Schema)},
			{"role": "user", "content": string(req.Prompt)},
		},
		"response_format": map[string]string{"type": "json_object"},
		"max_tokens":      e.Cfg.MaxOutputTokens,
		"stream":          false,
	})
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(e.Cfg.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return provider.RunResult{}, err
	}
	hreq.Header.Set("Authorization", "Bearer "+key)
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("User-Agent", "fusion-cli")
	sink(provider.Event{Kind: "start", Text: "deepseek request sent (metered)", At: time.Now()})
	resp, err := e.Client.Do(hreq)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return provider.RunResult{}, provider.Errorf(provider.Cancelled, "cancelled")
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return provider.RunResult{}, provider.Errorf(provider.Timeout, "deadline exceeded")
		}
		return provider.RunResult{}, provider.Errorf(provider.Network, "request failed: %v", redact.OneLine(err.Error(), 160))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != http.StatusOK {
		pe := provider.Errorf(classifyStatus(resp.StatusCode), "deepseek HTTP %d: %s", resp.StatusCode, redact.OneLine(string(raw), 160))
		if ra := resp.Header.Get("Retry-After"); ra != "" {
			if secs, err := time.ParseDuration(ra + "s"); err == nil {
				pe.RetryAfter = time.Now().Add(secs)
			}
		}
		return provider.RunResult{}, pe
	}
	var cr chatResp
	if err := json.Unmarshal(raw, &cr); err != nil || len(cr.Choices) == 0 {
		return provider.RunResult{}, provider.Errorf(provider.Protocol, "malformed deepseek response")
	}
	if cr.Choices[0].FinishReason == "length" {
		return provider.RunResult{}, provider.Errorf(provider.ContextOverflow, "output truncated at max_output_tokens")
	}
	content := strings.TrimSpace(cr.Choices[0].Message.Content)
	if !json.Valid([]byte(content)) {
		return provider.RunResult{}, provider.Errorf(provider.Protocol, "deepseek content is not JSON")
	}
	cost := float64(cr.Usage.PromptTokens)/1e6*e.Cfg.PriceInPerMTok + float64(cr.Usage.CompletionTokens)/1e6*e.Cfg.PriceOutPerMTok
	sink(provider.Event{Kind: "done", Text: fmt.Sprintf("deepseek finished (%d in / %d out tokens)", cr.Usage.PromptTokens, cr.Usage.CompletionTokens), At: time.Now()})
	return provider.RunResult{
		Structured: json.RawMessage(content), Model: firstNonEmpty(cr.Model, e.Cfg.Model), Duration: time.Since(start),
		Usage: provider.Usage{InputTokens: cr.Usage.PromptTokens, CachedInputTokens: cr.Usage.CacheHitTokens, OutputTokens: cr.Usage.CompletionTokens,
			CostUSDEstimate: cost, Source: "provider-reported tokens × configured prices (" + orUnknown(e.Cfg.PriceDate) + "); not an invoice"},
		Billing: provider.ObservedBilling{Route: RouteID, APIKeySource: "$" + e.Cfg.APIKeyEnv},
	}, nil
}

func classifyStatus(code int) provider.Class {
	switch {
	case code == 401 || code == 403:
		return provider.AuthFailed
	case code == 402:
		return provider.QuotaExhausted
	case code == 429:
		return provider.RateLimited
	case code == 400 || code == 422:
		return provider.Protocol
	case code >= 500:
		return provider.Network
	}
	return provider.Unknown
}

// Capabilities reports the evidence-graded matrix.
func (e *Endpoint) Capabilities() []provider.Capability {
	return []provider.Capability{
		{Name: "review via chat completions (JSON mode)", Status: "documented", Note: "contract-tested against a local fake server; no key on this machine"},
		{Name: "tools / file access", Status: "unsupported", Note: "by design: packet bytes only"},
		{Name: "budget caps", Status: "verified", Note: "per-task and daily caps enforced by Fusion's ledger before dispatch (estimates)"},
		{Name: "error classes", Status: "documented", Note: "401 auth, 402 balance, 429 throttle"},
	}
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown date"
	}
	return s
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
