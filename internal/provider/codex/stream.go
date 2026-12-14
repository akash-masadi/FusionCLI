package codex

import (
	"encoding/json"
	"strings"
	"time"

	"fusion/internal/provider"
	"fusion/internal/redact"
)

// stream holds parser state for `codex exec --json` JSONL output.
type stream struct {
	threadID  string
	final     string
	lastMsg   string
	completed bool
	failed    string
	lastError string
	usage     provider.Usage
}

type execEvent struct {
	Type     string `json:"type"`
	ThreadID string `json:"thread_id"`
	Message  string `json:"message"`
	Item     *struct {
		Type  string `json:"type"`
		Text  string `json:"text"`
		Phase string `json:"phase"`
	} `json:"item"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
	Usage *struct {
		InputTokens       int64 `json:"input_tokens"`
		CachedInputTokens int64 `json:"cached_input_tokens"`
		OutputTokens      int64 `json:"output_tokens"`
		ReasoningTokens   int64 `json:"reasoning_output_tokens"`
	} `json:"usage"`
}

func (s *stream) handle(line []byte, sink provider.EventSink) {
	var ev execEvent
	if err := json.Unmarshal(line, &ev); err != nil {
		return // non-JSON noise is ignored, never treated as output
	}
	now := time.Now()
	switch ev.Type {
	case "thread.started":
		s.threadID = ev.ThreadID
		sink(provider.Event{Kind: "init", Text: "codex thread started (ChatGPT plan verified before launch)", At: now})
	case "item.started", "item.updated":
		if ev.Item != nil && ev.Item.Type != "agent_message" {
			sink(provider.Event{Kind: "progress", Text: ev.Item.Type + ": " + redact.OneLine(ev.Item.Text, 140), At: now})
		}
	case "item.completed":
		if ev.Item == nil {
			return
		}
		if ev.Item.Type == "agent_message" {
			s.lastMsg = ev.Item.Text
			if ev.Item.Phase == "final_answer" || ev.Item.Phase == "" {
				s.final = ev.Item.Text
			}
			sink(provider.Event{Kind: "progress", Text: "message: " + redact.OneLine(ev.Item.Text, 140), At: now})
		} else {
			sink(provider.Event{Kind: "tool", Text: ev.Item.Type, At: now})
		}
	case "turn.completed":
		s.completed = true
		if ev.Usage != nil {
			s.usage = provider.Usage{InputTokens: ev.Usage.InputTokens, CachedInputTokens: ev.Usage.CachedInputTokens,
				OutputTokens: ev.Usage.OutputTokens + ev.Usage.ReasoningTokens, Source: "provider-reported tokens (no cost reported on the ChatGPT plan)"}
		}
	case "turn.failed":
		msg := "turn failed"
		if ev.Error != nil {
			msg = ev.Error.Message
		}
		s.failed = msg
	case "error":
		s.lastError = ev.Message
		sink(provider.Event{Kind: "retry", Text: "codex error event: " + redact.OneLine(ev.Message, 140), At: now})
	}
}

func (s *stream) finish(exitCode int, stderr string) (provider.RunResult, error) {
	if s.failed != "" {
		c := classify(s.failed + " " + s.lastError)
		if c == provider.Unknown {
			c = provider.Protocol
		}
		return provider.RunResult{}, provider.Errorf(c, "codex turn failed: %s", redact.OneLine(s.failed, 200))
	}
	if !s.completed {
		text := s.lastError + " " + stderr
		if c := classify(text); c != provider.Unknown {
			return provider.RunResult{}, provider.Errorf(c, "codex exited %d: %s", exitCode, redact.OneLine(text, 200))
		}
		return provider.RunResult{}, provider.Errorf(provider.Protocol, "codex exited %d without turn.completed: %s", exitCode, redact.OneLine(stderr, 200))
	}
	out := s.final
	if out == "" {
		out = s.lastMsg
	}
	if strings.TrimSpace(out) == "" {
		return provider.RunResult{}, provider.Errorf(provider.Protocol, "codex completed without a final message")
	}
	if exitCode != 0 {
		return provider.RunResult{}, provider.Errorf(provider.Protocol, "codex exited %d despite turn.completed", exitCode)
	}
	if !json.Valid([]byte(out)) {
		return provider.RunResult{}, provider.Errorf(provider.Protocol, "codex final message is not JSON: %s", redact.OneLine(out, 120))
	}
	return provider.RunResult{
		Structured: json.RawMessage(out),
		SessionRef: s.threadID,
		Usage:      s.usage,
		Billing:    provider.ObservedBilling{Route: RouteID},
	}, nil
}

// classify maps Codex error text to a class.
func classify(s string) provider.Class {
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
	case strings.TrimSpace(l) == "":
		return provider.Unknown
	case has("context window", "context length", "context_length", "too long", "contextwindowexceeded"):
		return provider.ContextOverflow
	case has("usage limit", "hit your", "usagelimitexceeded", "credits depleted", "spend limit", "budget exceeded"):
		return provider.QuotaExhausted
	case has("rate limit", "ratelimitexceeded", "too many requests", "429", "overloaded"):
		return provider.RateLimited
	case has("401", "unauthorized", "token revoked", "token expired", "not logged in", "please log in", "login required", "refresh token"):
		return provider.AuthFailed
	case has("sandbox", "permission denied", "not permitted", "denied"):
		return provider.PermissionDenied
	case has("stream disconnected", "connection", "network", "timed out", "dns", "unreachable"):
		return provider.Network
	}
	return provider.Unknown
}
