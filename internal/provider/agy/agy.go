// Package agy drives Google's Antigravity CLI (`agy`) headlessly as an
// optional, disabled-by-default worker. The prompt is sent on stdin with the
// documented stream-json input protocol, never in argv.
//
// Status: contract-tested against recorded fixtures; live runs are blocked on
// this machine until the user confirms agy login and AI-credit settings
// (feasibility B9).
package agy

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"fusion/internal/policy"
	"fusion/internal/proc"
	"fusion/internal/provider"
	"fusion/internal/redact"
)

// RouteID identifies the consumer Google-account route via the official CLI.
const RouteID = "agy/google-account-subscription"

// Agent is the Antigravity CLI adapter.
type Agent struct {
	BinOverride string
	// OverageDisabledAttested is set only when the user confirmed in config
	// that AI credits are set to "Never" (Fusion cannot read that setting).
	OverageDisabledAttested bool
}

// New returns an adapter honoring FUSION_AGY_BIN.
func New(attested bool) *Agent {
	return &Agent{BinOverride: os.Getenv("FUSION_AGY_BIN"), OverageDisabledAttested: attested}
}

func (a *Agent) ID() string    { return "agy" }
func (a *Agent) Route() string { return RouteID }

func (a *Agent) bin() (string, error) { return proc.Resolve("agy", a.BinOverride) }

// Discover reports version only: agy 1.4.7 has no documented non-billable
// login-status command, so login is reported as unknown.
func (a *Agent) Discover(ctx context.Context) provider.Discovery {
	d := provider.Discovery{ID: a.ID(), LoggedIn: "unknown"}
	bin, err := a.bin()
	if err != nil {
		d.Notes = append(d.Notes, "agy not found on PATH")
		return d
	}
	d.Installed, d.Path = true, bin
	vctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(vctx, bin, "--version")
	cmd.Env = proc.ChildEnv(os.Environ())
	if out, err := cmd.Output(); err == nil {
		d.Version = strings.TrimSpace(string(out))
	}
	d.Notes = append(d.Notes, "login state unknown: no documented non-billable status command in this version")
	return d
}

// Preflight blocks unless billing can be bounded: no API-key override and an
// explicit user attestation that AI-credit overage is disabled.
func (a *Agent) Preflight(ctx context.Context, req provider.PreflightRequest) policy.Verdict {
	if !policy.ProfileAllows(req.Profile, policy.BillingSubscription) {
		return policy.Block(RouteID, policy.BillingSubscription, "profile "+string(req.Profile)+" does not allow subscription routes", "")
	}
	if names := policy.OverridesFor(policy.DetectOverrides(req.Env), "agy"); len(names) > 0 {
		return policy.Block(RouteID, policy.BillingUnknown, "billing override variables are set: "+strings.Join(names, ", ")+" (agy would bill an API key)", "unset them")
	}
	if _, err := a.bin(); err != nil {
		return policy.Block(RouteID, policy.BillingUnknown, "agy CLI not found", "")
	}
	if !a.OverageDisabledAttested {
		return policy.Block(RouteID, policy.BillingUnknown,
			"agy AI-credit overage setting is unknown to Fusion",
			"open agy, set AI credits to \"Never\", then set [agy] overage_disabled_attested = true in Fusion's config")
	}
	return policy.Allow(RouteID, policy.BillingSubscription, "Google account plan via official agy CLI (overage disabled: user-attested, not verified)")
}

// Args builds the worker argv (prompt goes to stdin as stream-json).
func Args(req provider.RunRequest) []string {
	args := []string{"--input-format", "stream-json", "--output-format", "stream-json", "--mode", "plan", "--sandbox"}
	if len(req.Schema) > 0 {
		var v any
		if json.Unmarshal(req.Schema, &v) == nil {
			b, _ := json.Marshal(v)
			args = append(args, "--json-schema", string(b))
		}
	}
	if !req.Deadline.IsZero() {
		if d := time.Until(req.Deadline); d > 0 {
			args = append(args, "--print-timeout", d.Round(time.Second).String())
		}
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	return args
}

type event struct {
	Event          string `json:"event"`
	ConversationID string `json:"conversation_id"`
	StepUpdate     *struct {
		StepType  string `json:"step_type"`
		State     string `json:"state"`
		ToolName  string `json:"tool_name"`
		TextDelta string `json:"text_delta"`
	} `json:"step_update"`
	Result *struct {
		ConversationID   string          `json:"conversation_id"`
		Status           string          `json:"status"`
		Response         string          `json:"response"`
		Error            string          `json:"error"`
		StructuredOutput json.RawMessage `json:"structured_output"`
		Usage            struct {
			InputTokens     int64 `json:"input_tokens"`
			OutputTokens    int64 `json:"output_tokens"`
			ThinkingTokens  int64 `json:"thinking_tokens"`
			CacheReadTokens int64 `json:"cache_read_tokens"`
		} `json:"usage"`
	} `json:"result"`
}

// Run executes one worker turn.
func (a *Agent) Run(ctx context.Context, req provider.RunRequest, sink provider.EventSink) (provider.RunResult, error) {
	if req.Profile == provider.Write {
		return provider.RunResult{}, provider.Errorf(provider.PermissionDenied, "agy adapter is review-only")
	}
	start := time.Now()
	if sink == nil {
		sink = func(provider.Event) {}
	}
	if !req.Deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, req.Deadline)
		defer cancel()
	}
	bin, err := a.bin()
	if err != nil {
		return provider.RunResult{}, provider.Errorf(provider.Unavailable, "agy CLI not found")
	}
	msg, _ := json.Marshal(map[string]any{"event": "user", "message": map[string]any{"content": string(req.Prompt)}})
	p, err := proc.Start(proc.Spec{Path: bin, Args: Args(req), Dir: req.Dir, Env: proc.ChildEnv(req.Env, "FUSION_DEPTH=1"), Stdin: append(msg, '\n')})
	if err != nil {
		return provider.RunResult{}, provider.Errorf(provider.Unavailable, "start agy: %v", err)
	}
	defer p.Cleanup()
	sink(provider.Event{Kind: "start", Text: fmt.Sprintf("agy worker started (pid %d)", p.PID()), At: time.Now()})
	lines := p.Lines(8<<20, 32<<20, 2*time.Second)
	var res *event
	var conv string
	var runErr error
loop:
	for {
		select {
		case <-ctx.Done():
			p.Stop(3*time.Second, 2*time.Second)
			runErr = provider.Errorf(provider.Cancelled, "cancelled")
			if ctx.Err() == context.DeadlineExceeded {
				runErr = provider.Errorf(provider.Timeout, "deadline exceeded")
			}
			break loop
		case l, ok := <-lines:
			if !ok {
				break loop
			}
			if l.Err != nil {
				runErr = provider.Errorf(provider.Protocol, "stdout: %v", l.Err)
				p.Stop(3*time.Second, 2*time.Second)
				break loop
			}
			var ev event
			if json.Unmarshal(l.Data, &ev) != nil {
				continue
			}
			switch ev.Event {
			case "init":
				conv = ev.ConversationID
				sink(provider.Event{Kind: "init", Text: "agy conversation started (plan mode, sandbox)", At: time.Now()})
			case "step_update":
				if su := ev.StepUpdate; su != nil && su.State == "DONE" {
					txt := su.StepType
					if su.ToolName != "" {
						txt += ": " + su.ToolName
					}
					sink(provider.Event{Kind: "progress", Text: redact.OneLine(txt, 120), At: time.Now()})
				}
			case "result":
				e := ev
				res = &e
			}
		}
	}
	go func() {
		for range lines { //nolint:revive // drain
		}
	}()
	code, _ := p.Wait()
	if runErr != nil {
		return provider.RunResult{}, runErr
	}
	stderr := p.Stderr()
	if res == nil || res.Result == nil {
		c := classify(stderr)
		if c == provider.Unknown {
			c = provider.Protocol
		}
		return provider.RunResult{}, provider.Errorf(c, "agy exited %d without a result: %s", code, redact.OneLine(stderr, 200))
	}
	r := res.Result
	switch r.Status {
	case "SUCCESS":
	case "CANCELED", "INTERRUPTED":
		return provider.RunResult{}, provider.Errorf(provider.Cancelled, "agy status %s", r.Status)
	default:
		c := classify(r.Error + " " + stderr)
		if c == provider.Unknown {
			c = provider.Protocol
		}
		return provider.RunResult{}, provider.Errorf(c, "agy status %s: %s", r.Status, redact.OneLine(r.Error, 200))
	}
	if strings.Contains(strings.ToLower(stderr), "denied") || strings.Contains(strings.ToLower(stderr), "not allowed") {
		// headless approvals are soft-denied (exit 0 + stderr notice): surface them
		sink(provider.Event{Kind: "progress", Text: "agy soft-denied a tool: " + redact.OneLine(stderr, 120), At: time.Now()})
	}
	if len(r.StructuredOutput) == 0 || string(r.StructuredOutput) == "null" {
		return provider.RunResult{}, provider.Errorf(provider.Protocol, "agy returned no structured_output")
	}
	if code != 0 {
		return provider.RunResult{}, provider.Errorf(provider.Protocol, "agy exited %d despite SUCCESS", code)
	}
	return provider.RunResult{
		Structured: r.StructuredOutput, SessionRef: firstNonEmpty(r.ConversationID, conv), Duration: time.Since(start),
		Usage: provider.Usage{InputTokens: r.Usage.InputTokens, CachedInputTokens: r.Usage.CacheReadTokens,
			OutputTokens: r.Usage.OutputTokens + r.Usage.ThinkingTokens, Source: "provider-reported tokens"},
		Billing: provider.ObservedBilling{Route: RouteID, Overage: "disabled (user-attested, not verified)"},
	}, nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func classify(s string) provider.Class {
	l := strings.ToLower(s)
	switch {
	case strings.TrimSpace(l) == "":
		return provider.Unknown
	case strings.Contains(l, "authentication required"), strings.Contains(l, "not authenticated"), strings.Contains(l, "login"):
		return provider.AuthFailed
	case strings.Contains(l, "quota"), strings.Contains(l, "usage limit"), strings.Contains(l, "credits"):
		return provider.QuotaExhausted
	case strings.Contains(l, "rate limit"), strings.Contains(l, "429"), strings.Contains(l, "resource exhausted"):
		return provider.RateLimited
	case strings.Contains(l, "context"), strings.Contains(l, "too long"):
		return provider.ContextOverflow
	case strings.Contains(l, "invalid model"):
		return provider.Protocol
	}
	return provider.Unknown
}

// Capabilities reports the evidence-graded matrix.
func (a *Agent) Capabilities() []provider.Capability {
	return []provider.Capability{
		{Name: "headless run (stream-json in/out)", Status: "documented", Note: "docs describe v1.5.x; installed 1.4.7 not verified live"},
		{Name: "structured output (--json-schema)", Status: "documented", Note: "result.structured_output"},
		{Name: "login status", Status: "unknown", Note: "no non-billable status command in 1.4.7"},
		{Name: "billing bound", Status: "blocked", Note: "AI-credit overage setting unreadable; requires user attestation"},
		{Name: "read-only mode", Status: "documented", Note: "--mode plan --sandbox; headless approvals soft-denied"},
		{Name: "cancellation", Status: "documented", Note: "INTERRUPTED/CANCELED status; process-group signal"},
	}
}
