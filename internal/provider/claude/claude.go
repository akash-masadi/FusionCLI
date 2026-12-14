// Package claude drives the official Claude Code CLI headlessly as a worker
// (`claude -p --output-format stream-json`). It never uses --bare (which would
// bypass the subscription login) and never touches credentials.
package claude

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

// RouteID identifies the subscription route through the official client.
const RouteID = "claude-code/claude.ai-subscription"

// Agent is the Claude Code worker adapter.
type Agent struct {
	// BinOverride, if set, is used instead of PATH lookup (FUSION_CLAUDE_BIN).
	BinOverride string
}

// New returns an adapter honoring FUSION_CLAUDE_BIN.
func New() *Agent { return &Agent{BinOverride: os.Getenv("FUSION_CLAUDE_BIN")} }

func (a *Agent) ID() string    { return "claude" }
func (a *Agent) Route() string { return RouteID }

func (a *Agent) bin() (string, error) { return proc.Resolve("claude", a.BinOverride) }

// authStatus mirrors the non-secret fields of `claude auth status`.
type authStatus struct {
	LoggedIn         bool   `json:"loggedIn"`
	AuthMethod       string `json:"authMethod"`
	APIProvider      string `json:"apiProvider"`
	SubscriptionType string `json:"subscriptionType"`
}

func (a *Agent) authStatus(ctx context.Context, bin string, env []string) (authStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "auth", "status")
	cmd.Env = proc.ChildEnv(env)
	out, err := cmd.Output()
	var st authStatus
	if jerr := json.Unmarshal(out, &st); jerr != nil {
		if err != nil {
			return st, err
		}
		return st, fmt.Errorf("unexpected auth status output")
	}
	return st, nil
}

// Discover reports version and login state without inference.
func (a *Agent) Discover(ctx context.Context) provider.Discovery {
	d := provider.Discovery{ID: a.ID(), LoggedIn: "unknown"}
	bin, err := a.bin()
	if err != nil {
		d.Notes = append(d.Notes, "claude not found on PATH")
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
	st, err := a.authStatus(ctx, bin, os.Environ())
	if err != nil {
		d.Notes = append(d.Notes, "auth status unavailable: "+redact.OneLine(err.Error(), 120))
		return d
	}
	if st.LoggedIn {
		d.LoggedIn = "yes"
	} else {
		d.LoggedIn = "no"
	}
	d.AuthMethod = st.AuthMethod
	if st.APIProvider != "" && st.APIProvider != "firstParty" {
		d.AuthMethod += " via " + st.APIProvider
	}
	d.Plan = st.SubscriptionType
	return d
}

// Preflight verifies (without inference) that a run would use the subscription.
func (a *Agent) Preflight(ctx context.Context, req provider.PreflightRequest) policy.Verdict {
	env, profile := req.Env, req.Profile
	if !policy.ProfileAllows(profile, policy.BillingSubscription) {
		return policy.Block(RouteID, policy.BillingSubscription, "profile "+string(profile)+" does not allow subscription routes", "")
	}
	if names := policy.OverridesFor(policy.DetectOverrides(env), "claude"); len(names) > 0 {
		return policy.Block(RouteID, policy.BillingUnknown,
			"billing override variables are set: "+strings.Join(names, ", ")+" (Claude Code would bill an API key or another provider instead of your subscription)",
			"unset them in the shell that runs Fusion, or use the metered profile deliberately")
	}
	bin, err := a.bin()
	if err != nil {
		return policy.Block(RouteID, policy.BillingUnknown, "claude CLI not found", "install Claude Code and run `claude` once to log in")
	}
	st, err := a.authStatus(ctx, bin, env)
	if err != nil {
		return policy.Block(RouteID, policy.BillingUnknown, "cannot read `claude auth status`: "+redact.OneLine(err.Error(), 120), "run `claude auth status` to check")
	}
	if !st.LoggedIn {
		return policy.Block(RouteID, policy.BillingUnknown, "Claude Code is not logged in", "run `claude` and use /login with your Claude subscription")
	}
	if st.AuthMethod != "claude.ai" || (st.APIProvider != "" && st.APIProvider != "firstParty") {
		return policy.Block(RouteID, policy.BillingUnknown,
			fmt.Sprintf("Claude Code auth is %q via %q, not a claude.ai subscription", st.AuthMethod, st.APIProvider),
			"log in with your Claude subscription, or use the metered profile deliberately")
	}
	if req.ExpectPlan != "" && st.SubscriptionType != req.ExpectPlan {
		return policy.Block(RouteID, policy.BillingUnknown,
			fmt.Sprintf("Claude plan changed from %q (recorded at trust time) to %q", req.ExpectPlan, st.SubscriptionType),
			"re-run `fusion trust` to accept the new plan")
	}
	return policy.Allow(RouteID, policy.BillingSubscription, "claude.ai "+st.SubscriptionType+" login via official CLI")
}

// Args builds the worker argv for a request (exported for tests and dry runs).
func Args(req provider.RunRequest) []string {
	args := []string{"-p", "--output-format", "stream-json", "--verbose",
		"--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`,
		"--no-session-persistence"}
	switch req.Profile {
	case provider.Write:
		// Edit tools only (no shell): the worker cannot run arbitrary commands.
		args = append(args, "--tools", "Read,Edit,Write,Grep,Glob", "--allowedTools", "Read,Edit,Write,Grep,Glob", "--permission-mode", "acceptEdits")
	case provider.NativeReadOnly:
		args = append(args, "--tools", "Read,Grep,Glob", "--allowedTools", "Read,Grep,Glob", "--permission-mode", "dontAsk")
	default: // Isolated: no tools at all, no customizations; only stdin bytes are visible.
		args = append(args, "--safe-mode", "--tools", "", "--permission-mode", "plan")
	}
	if len(req.Schema) > 0 {
		args = append(args, "--json-schema", compact(req.Schema))
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	return args
}

func compact(raw json.RawMessage) string {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return string(raw)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// Run executes one worker turn and returns its structured output.
func (a *Agent) Run(ctx context.Context, req provider.RunRequest, sink provider.EventSink) (provider.RunResult, error) {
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
		return provider.RunResult{}, provider.Errorf(provider.Unavailable, "claude CLI not found")
	}
	p, err := proc.Start(proc.Spec{Path: bin, Args: Args(req), Dir: req.Dir, Env: proc.ChildEnv(req.Env, "FUSION_DEPTH=1"), Stdin: req.Prompt})
	if err != nil {
		return provider.RunResult{}, provider.Errorf(provider.Unavailable, "start claude: %v", err)
	}
	defer p.Cleanup()
	sink(provider.Event{Kind: "start", Text: fmt.Sprintf("claude worker started (pid %d)", p.PID()), At: time.Now()})
	lines := p.Lines(4<<20, 32<<20, 2*time.Second)
	st := &stream{}
	var runErr error
loop:
	for {
		select {
		case <-ctx.Done():
			p.Stop(3*time.Second, 2*time.Second)
			if ctx.Err() == context.DeadlineExceeded {
				runErr = provider.Errorf(provider.Timeout, "deadline exceeded")
			} else {
				runErr = provider.Errorf(provider.Cancelled, "cancelled")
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
			if abort := st.handle(l.Data, sink); abort != nil {
				runErr = abort
				p.Stop(3*time.Second, 2*time.Second)
				break loop
			}
		}
	}
	go func() {
		for range lines { //nolint:revive // drain so the reader goroutine exits
		}
	}()
	code, _ := p.Wait()
	if runErr != nil {
		return provider.RunResult{}, runErr
	}
	res, err := st.finish(code, p.Stderr())
	if err != nil {
		return provider.RunResult{}, err
	}
	res.Duration = time.Since(start)
	sink(provider.Event{Kind: "done", Text: fmt.Sprintf("claude worker finished in %s", res.Duration.Round(time.Millisecond)), At: time.Now()})
	return res, nil
}

// Capabilities reports the capability matrix with evidence status.
func (a *Agent) Capabilities() []provider.Capability {
	return []provider.Capability{
		{Name: "headless run (-p stream-json)", Status: "verified", Note: "live probe 2026-12-14, v2.1.346"},
		{Name: "structured output (--json-schema)", Status: "verified", Note: "result.structured_output"},
		{Name: "subscription billing check", Status: "verified", Note: "system/init.apiKeySource=none; rate_limit_event.isUsingOverage"},
		{Name: "isolation (--safe-mode --tools \"\")", Status: "verified", Note: "no hooks, no tools, OAuth retained"},
		{Name: "quota windows", Status: "verified", Note: "rate_limit_event five_hour/seven_day utilization"},
		{Name: "cancellation", Status: "documented", Note: "SIGINT/SIGTERM to process group"},
		{Name: "resume same provider", Status: "documented", Note: "claude --resume <session>"},
		{Name: "model list", Status: "unknown", Note: "no non-interactive list command"},
	}
}
