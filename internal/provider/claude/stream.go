package claude

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"fusion/internal/provider"
	"fusion/internal/redact"
)

// stream holds parser state for Claude Code stream-json output.
type stream struct {
	initSeen     bool
	apiKeySource string
	model        string
	sessionID    string
	overage      string
	windows      map[string]provider.QuotaWindow
	lastRetry    string
	result       *resultEvent
}

type event struct {
	Type    string          `json:"type"`
	Subtype string          `json:"subtype"`
	Raw     json.RawMessage `json:"-"`
}

type initEvent struct {
	APIKeySource string `json:"apiKeySource"`
	Model        string `json:"model"`
	SessionID    string `json:"session_id"`
}

type assistantEvent struct {
	Message struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			Name string `json:"name"`
		} `json:"content"`
	} `json:"message"`
}

type rateLimitEvent struct {
	Info struct {
		Status         string `json:"status"`
		ResetsAt       int64  `json:"resetsAt"`
		RateLimitType  string `json:"rateLimitType"`
		OverageStatus  string `json:"overageStatus"`
		IsUsingOverage bool   `json:"isUsingOverage"`
		Windows        map[string]struct {
			Utilization float64 `json:"utilization"`
			ResetsAt    int64   `json:"resetsAt"`
			Status      string  `json:"status"`
		} `json:"unifiedWindows"`
	} `json:"rate_limit_info"`
}

type retryEvent struct {
	Error   string `json:"error"`
	Attempt int    `json:"attempt"`
}

type resultEvent struct {
	Subtype          string          `json:"subtype"`
	IsError          bool            `json:"is_error"`
	Result           string          `json:"result"`
	StructuredOutput json.RawMessage `json:"structured_output"`
	SessionID        string          `json:"session_id"`
	TotalCostUSD     float64         `json:"total_cost_usd"`
	Usage            struct {
		InputTokens              int64 `json:"input_tokens"`
		CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
		OutputTokens             int64 `json:"output_tokens"`
	} `json:"usage"`
}

// handle processes one line. A non-nil return aborts the run.
func (s *stream) handle(line []byte, sink provider.EventSink) *provider.Error {
	var ev event
	if err := json.Unmarshal(line, &ev); err != nil {
		// Unknown non-JSON noise is tolerated; it is never treated as output.
		return nil
	}
	now := time.Now()
	switch ev.Type {
	case "system":
		switch ev.Subtype {
		case "init":
			var in initEvent
			if err := json.Unmarshal(line, &in); err != nil {
				return provider.Errorf(provider.Protocol, "malformed init event")
			}
			s.initSeen = true
			s.apiKeySource, s.model, s.sessionID = in.APIKeySource, in.Model, in.SessionID
			if in.APIKeySource != "none" {
				return provider.Errorf(provider.BillingMismatch,
					"Claude Code reported apiKeySource=%q: this run would not use your subscription; stopped before inference", redact.OneLine(in.APIKeySource, 40))
			}
			sink(provider.Event{Kind: "init", Text: "session on subscription (apiKeySource=none), model " + redact.OneLine(in.Model, 60), At: now})
		case "api_retry":
			var r retryEvent
			_ = json.Unmarshal(line, &r)
			s.lastRetry = r.Error
			sink(provider.Event{Kind: "retry", Text: fmt.Sprintf("provider retry %d: %s", r.Attempt, redact.OneLine(r.Error, 80)), At: now})
		}
	case "assistant":
		var a assistantEvent
		if err := json.Unmarshal(line, &a); err != nil {
			return nil
		}
		for _, c := range a.Message.Content {
			switch c.Type {
			case "text":
				if t := redact.OneLine(c.Text, 160); t != "" {
					sink(provider.Event{Kind: "progress", Text: t, At: now})
				}
			case "tool_use":
				sink(provider.Event{Kind: "tool", Text: "tool: " + redact.OneLine(c.Name, 60), At: now})
			}
		}
	case "rate_limit_event":
		var r rateLimitEvent
		if err := json.Unmarshal(line, &r); err != nil {
			return nil
		}
		s.overage = r.Info.OverageStatus
		if s.windows == nil {
			s.windows = map[string]provider.QuotaWindow{}
		}
		for name, w := range r.Info.Windows {
			s.windows[name] = provider.QuotaWindow{Name: name, UsedPercent: w.Utilization * 100, ResetsAt: unix(w.ResetsAt), Status: w.Status}
		}
		if r.Info.IsUsingOverage {
			return provider.Errorf(provider.BillingMismatch, "Claude reported isUsingOverage=true (paid extra usage); stopped")
		}
		sink(provider.Event{Kind: "rate_limit", Text: fmt.Sprintf("quota %s: %s", r.Info.RateLimitType, r.Info.Status), At: now})
		if r.Info.Status == "rejected" {
			e := provider.Errorf(provider.QuotaExhausted, "Claude %s limit reached", redact.OneLine(r.Info.RateLimitType, 30))
			e.RetryAfter = unix(r.Info.ResetsAt)
			return e
		}
	case "result":
		var r resultEvent
		if err := json.Unmarshal(line, &r); err != nil {
			return provider.Errorf(provider.Protocol, "malformed result event")
		}
		s.result = &r
	}
	return nil
}

func unix(sec int64) time.Time {
	if sec <= 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0).UTC()
}

// finish validates the terminal state into a result or a classified error.
func (s *stream) finish(exitCode int, stderr string) (provider.RunResult, error) {
	if s.result == nil {
		text := stderr
		if c := classifyText(text); c != provider.Unknown {
			return provider.RunResult{}, provider.Errorf(c, "claude exited %d: %s", exitCode, redact.OneLine(text, 200))
		}
		if c := classifyRetry(s.lastRetry); c != provider.Unknown {
			return provider.RunResult{}, provider.Errorf(c, "claude exited %d after retries (%s)", exitCode, s.lastRetry)
		}
		return provider.RunResult{}, provider.Errorf(provider.Protocol, "claude exited %d without a result event: %s", exitCode, redact.OneLine(text, 200))
	}
	r := s.result
	if r.IsError || r.Subtype != "success" {
		c := classifyText(r.Result)
		if c == provider.Unknown {
			c = classifyRetry(s.lastRetry)
		}
		if c == provider.Unknown {
			c = provider.Protocol
		}
		return provider.RunResult{}, provider.Errorf(c, "claude result %s: %s", r.Subtype, redact.OneLine(r.Result, 200))
	}
	if !s.initSeen {
		return provider.RunResult{}, provider.Errorf(provider.BillingMismatch, "no init event: billing route could not be verified; result discarded")
	}
	if len(r.StructuredOutput) == 0 || string(r.StructuredOutput) == "null" {
		return provider.RunResult{}, provider.Errorf(provider.Protocol, "no structured_output (refusal or schema failure): %s", redact.OneLine(r.Result, 160))
	}
	if exitCode != 0 {
		return provider.RunResult{}, provider.Errorf(provider.Protocol, "claude exited %d despite a success result", exitCode)
	}
	res := provider.RunResult{
		Structured: r.StructuredOutput,
		SessionRef: firstNonEmpty(r.SessionID, s.sessionID),
		Model:      s.model,
		Usage: provider.Usage{
			InputTokens:       r.Usage.InputTokens + r.Usage.CacheCreationInputTokens,
			CachedInputTokens: r.Usage.CacheReadInputTokens,
			OutputTokens:      r.Usage.OutputTokens,
			CostUSDEstimate:   r.TotalCostUSD,
			Source:            "provider-reported tokens; cost is a client-side list-price estimate, not a bill",
		},
		Billing: provider.ObservedBilling{Route: RouteID, APIKeySource: s.apiKeySource, Overage: s.overage},
	}
	for _, w := range s.windows {
		res.Billing.Windows = append(res.Billing.Windows, w)
	}
	return res, nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// classifyText maps Claude Code error text to a class (feasibility §4).
func classifyText(s string) provider.Class {
	l := strings.ToLower(s)
	has := func(subs ...string) bool {
		for _, x := range subs {
			if strings.Contains(l, x) {
				return true
			}
		}
		return false
	}
	switch {
	case l == "":
		return provider.Unknown
	case has("prompt is too long", "context window", "context_length", "too many tokens"):
		return provider.ContextOverflow
	case has("hit your", "usage limit", "weekly limit", "session limit", "limit reached", "out of extra usage"):
		return provider.QuotaExhausted
	case has("temporarily limiting", "rate limit", "rate_limit", "overloaded", "too many requests"):
		return provider.RateLimited
	case has("oauth token revoked", "token has expired", "invalid api key", "authentication_failed", "please run /login", "not logged in", "unauthorized", "oauth_org_not_allowed", "account_on_hold"):
		return provider.AuthFailed
	case has("credit balance", "billing_error"):
		return provider.BillingMismatch
	case has("permission denied", "not permitted"):
		return provider.PermissionDenied
	case has("econnrefused", "enotfound", "network error", "connection reset", "connection error", "socket hang up", "etimedout"):
		return provider.Network
	}
	return provider.Unknown
}

func classifyRetry(code string) provider.Class {
	switch code {
	case "authentication_failed", "oauth_org_not_allowed", "account_on_hold":
		return provider.AuthFailed
	case "billing_error":
		return provider.BillingMismatch
	case "rate_limit", "overloaded":
		return provider.RateLimited
	case "server_error":
		return provider.Network
	case "max_output_tokens":
		return provider.ContextOverflow
	case "invalid_request", "model_not_found":
		return provider.Protocol
	}
	return provider.Unknown
}
