// Package codex drives the official Codex CLI as a worker (`codex exec --json`)
// and uses `codex app-server` only for non-inference account and limit reads.
// It never reads ~/.codex/auth.json and never manages tokens.
package codex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"fusion/internal/policy"
	"fusion/internal/proc"
	"fusion/internal/provider"
	"fusion/internal/redact"
)

// RouteID identifies the ChatGPT-plan route through the official client.
const RouteID = "codex/chatgpt-subscription"

// AllowedPlans are ChatGPT plans that include Codex CLI use (feasibility §5).
var AllowedPlans = map[string]bool{"plus": true, "pro": true, "prolite": true, "business": true, "team": true, "enterprise": true, "edu": true}

// Agent is the Codex worker adapter.
type Agent struct {
	BinOverride  string
	Version      string // fusion version, sent as clientInfo.version
	AllowCredits bool   // allow runs when purchased credits could be consumed

	mu       sync.Mutex
	cache    probeResult
	cacheAt  time.Time
	cacheErr error
	cacheTTL time.Duration
}

// New returns an adapter honoring FUSION_CODEX_BIN.
func New(version string) *Agent {
	return &Agent{BinOverride: os.Getenv("FUSION_CODEX_BIN"), Version: version, cacheTTL: 60 * time.Second}
}

func (a *Agent) ID() string    { return "codex" }
func (a *Agent) Route() string { return RouteID }

func (a *Agent) bin() (string, error) { return proc.Resolve("codex", a.BinOverride) }

func loginStatus(ctx context.Context, bin string, env []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "login", "status")
	cmd.Env = proc.ChildEnv(env)
	out, err := cmd.CombinedOutput() // status text is printed on stderr
	text := strings.TrimSpace(string(out))
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return text, nil // non-zero = not logged in; text explains
		}
		return text, err
	}
	return text, nil
}

func loginMethod(status string) (logged string, method string) {
	l := strings.ToLower(status)
	switch {
	case strings.Contains(l, "logged in using chatgpt"):
		return "yes", "chatgpt"
	case strings.Contains(l, "api key"):
		return "yes", "api_key"
	case strings.Contains(l, "not logged in"):
		return "no", ""
	}
	return "unknown", ""
}

// Discover reports version and login state without inference or network.
func (a *Agent) Discover(ctx context.Context) provider.Discovery {
	d := provider.Discovery{ID: a.ID(), LoggedIn: "unknown"}
	bin, err := a.bin()
	if err != nil {
		d.Notes = append(d.Notes, "codex not found on PATH")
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
	status, err := loginStatus(ctx, bin, os.Environ())
	if err != nil {
		d.Notes = append(d.Notes, "login status unavailable")
		return d
	}
	d.LoggedIn, d.AuthMethod = loginMethod(status)
	return d
}

// Account performs the app-server account/limits probe (network, no inference).
func (a *Agent) Account(ctx context.Context, env []string, cwd string) (probeResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.cacheAt.IsZero() && time.Since(a.cacheAt) < a.cacheTTL && a.cacheErr == nil {
		return a.cache, nil
	}
	bin, err := a.bin()
	if err != nil {
		return probeResult{}, err
	}
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	pr, err := probe(pctx, bin, proc.ChildEnv(env, "FUSION_DEPTH=1"), a.Version, cwd)
	a.cache, a.cacheErr, a.cacheAt = pr, err, time.Now()
	return pr, err
}

// Preflight verifies the run would use a ChatGPT plan with no paid spillover.
func (a *Agent) Preflight(ctx context.Context, req provider.PreflightRequest) policy.Verdict {
	env, profile := req.Env, req.Profile
	if !policy.ProfileAllows(profile, policy.BillingSubscription) {
		return policy.Block(RouteID, policy.BillingSubscription, "profile "+string(profile)+" does not allow subscription routes", "")
	}
	if names := policy.OverridesFor(policy.DetectOverrides(env), "codex"); len(names) > 0 {
		return policy.Block(RouteID, policy.BillingUnknown,
			"billing override variables are set: "+strings.Join(names, ", ")+" (Codex would bill an API key instead of your ChatGPT plan)",
			"unset them in the shell that runs Fusion, or use the metered profile deliberately")
	}
	bin, err := a.bin()
	if err != nil {
		return policy.Block(RouteID, policy.BillingUnknown, "codex CLI not found", "install the Codex CLI and run `codex login`")
	}
	status, err := loginStatus(ctx, bin, env)
	if err != nil {
		return policy.Block(RouteID, policy.BillingUnknown, "cannot read `codex login status`", "run `codex login status`")
	}
	if logged, method := loginMethod(status); logged != "yes" || method != "chatgpt" {
		return policy.Block(RouteID, policy.BillingUnknown, "Codex is not logged in with ChatGPT (status: "+redact.OneLine(stripSecrets(status), 80)+")", "run `codex login` and choose ChatGPT")
	}
	pr, err := a.Account(ctx, env, "")
	if errors.Is(err, errNoAccount) {
		return policy.Block(RouteID, policy.BillingUnknown, "Codex app-server reports no account", "run `codex login`")
	}
	if err != nil {
		return policy.Block(RouteID, policy.BillingUnknown, "cannot verify Codex plan and limits: "+redact.OneLine(err.Error(), 120), "check network access and `codex login status`")
	}
	if pr.Account.Type != "chatgpt" {
		return policy.Block(RouteID, policy.BillingUnknown, "Codex account type is "+redact.OneLine(pr.Account.Type, 30)+", not a ChatGPT plan", "")
	}
	if !AllowedPlans[pr.Account.PlanType] {
		return policy.Block(RouteID, policy.BillingUnknown, "ChatGPT plan "+redact.OneLine(pr.Account.PlanType, 30)+" is not known to include Codex CLI", "")
	}
	if pr.ModelProvider != "" && pr.ModelProvider != "openai" {
		return policy.Block(RouteID, policy.BillingUnknown, "Codex config selects model_provider="+redact.OneLine(pr.ModelProvider, 40)+", not your ChatGPT plan", "")
	}
	if pr.Limits.ReachedType != "" || pr.Limits.SpendReached {
		v := policy.Block(RouteID, policy.BillingSubscription, "Codex limit reached ("+redact.OneLine(pr.Limits.ReachedType, 40)+")", "wait for the window to reset; Fusion does not fall back to other providers")
		return v
	}
	if pr.Limits.HasCredits && !a.AllowCredits {
		return policy.Block(RouteID, policy.BillingMetered, "your Codex account has purchased credits that could be consumed beyond the plan allowance",
			"Fusion cannot cap credit use; enable allow_codex_credits in the metered profile to proceed deliberately")
	}
	if req.ExpectPlan != "" && pr.Account.PlanType != req.ExpectPlan {
		return policy.Block(RouteID, policy.BillingUnknown, fmt.Sprintf("ChatGPT plan changed from %q to %q", req.ExpectPlan, pr.Account.PlanType), "re-run `fusion trust`")
	}
	return policy.Allow(RouteID, policy.BillingSubscription, fmt.Sprintf("ChatGPT %s plan via official CLI (5h window %.0f%% used)", pr.Account.PlanType, pr.Limits.PrimaryPct))
}

func stripSecrets(s string) string {
	if i := strings.Index(s, "sk-"); i >= 0 {
		return s[:i] + "<redacted>"
	}
	return s
}

// Args builds the worker argv.
func Args(req provider.RunRequest, schemaPath string) []string {
	sandbox := "read-only"
	if req.Profile == provider.Write {
		sandbox = "workspace-write" // writes confined to the worktree cwd by Seatbelt
	}
	args := []string{"exec", "--json", "--sandbox", sandbox, "--ephemeral", "--skip-git-repo-check"}
	if req.Profile != provider.NativeReadOnly {
		args = append(args, "--ignore-user-config", "--ignore-rules")
	}
	if schemaPath != "" {
		args = append(args, "--output-schema", schemaPath)
	}
	if req.Model != "" {
		args = append(args, "-m", req.Model)
	}
	return append(args, "-") // prompt from stdin
}

// Run executes one worker turn.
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
		return provider.RunResult{}, provider.Errorf(provider.Unavailable, "codex CLI not found")
	}
	schemaPath := ""
	if len(req.Schema) > 0 {
		f, err := os.CreateTemp("", "fusion-schema-*.json")
		if err != nil {
			return provider.RunResult{}, err
		}
		schemaPath = f.Name()
		defer os.Remove(schemaPath)
		_, werr := f.Write(req.Schema)
		cerr := f.Close()
		if werr != nil || cerr != nil {
			return provider.RunResult{}, fmt.Errorf("write schema: %v %v", werr, cerr)
		}
	}
	p, err := proc.Start(proc.Spec{Path: bin, Args: Args(req, schemaPath), Dir: req.Dir, Env: proc.ChildEnv(req.Env, "FUSION_DEPTH=1"), Stdin: req.Prompt})
	if err != nil {
		return provider.RunResult{}, provider.Errorf(provider.Unavailable, "start codex: %v", err)
	}
	defer p.Cleanup()
	sink(provider.Event{Kind: "start", Text: fmt.Sprintf("codex worker started (pid %d)", p.PID()), At: time.Now()})
	lines := p.Lines(8<<20, 32<<20, 2*time.Second)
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
			st.handle(l.Data, sink)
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
	res, err := st.finish(code, p.Stderr())
	if err != nil {
		return provider.RunResult{}, err
	}
	res.Duration = time.Since(start)
	a.annotateBilling(&res)
	sink(provider.Event{Kind: "done", Text: fmt.Sprintf("codex worker finished in %s", res.Duration.Round(time.Millisecond)), At: time.Now()})
	return res, nil
}

// annotateBilling adds the plan and limit windows verified by the pre-run
// app-server probe (Codex exec output itself carries no billing fields).
func (a *Agent) annotateBilling(res *provider.RunResult) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cacheAt.IsZero() || a.cacheErr != nil {
		return
	}
	res.Billing.Plan = a.cache.Account.PlanType
	res.Billing.APIKeySource = "none (ChatGPT login verified pre-run)"
	if a.cache.Limits.HasCredits {
		res.Billing.Overage = "credits available"
	} else {
		res.Billing.Overage = "no credits (plan allowance only)"
	}
	l := a.cache.Limits
	if l.PrimaryMins > 0 {
		res.Billing.Windows = append(res.Billing.Windows, provider.QuotaWindow{Name: fmt.Sprintf("%dm (pre-run)", l.PrimaryMins), UsedPercent: l.PrimaryPct, ResetsAt: l.PrimaryReset})
	}
	if l.SecondaryMins > 0 {
		res.Billing.Windows = append(res.Billing.Windows, provider.QuotaWindow{Name: fmt.Sprintf("%dm (pre-run)", l.SecondaryMins), UsedPercent: l.SecondaryPct, ResetsAt: l.SecondaryRst})
	}
}

// Capabilities reports the capability matrix with evidence status.
func (a *Agent) Capabilities() []provider.Capability {
	return []provider.Capability{
		{Name: "headless run (exec --json)", Status: "verified", Note: "live probe 2026-12-14, codex-cli 0.177.3"},
		{Name: "structured output (--output-schema)", Status: "verified", Note: "final agent_message is schema JSON"},
		{Name: "subscription billing check", Status: "verified", Note: "app-server account/read planType + rateLimits credits"},
		{Name: "read-only sandbox", Status: "documented", Note: "Seatbelt blocks writes/network, not reads"},
		{Name: "quota windows", Status: "verified", Note: "account/rateLimits/read primary/secondary usedPercent"},
		{Name: "cancellation", Status: "documented", Note: "process-group signal; app-server turn/interrupt not used"},
		{Name: "resume same provider", Status: "documented", Note: "codex resume <id> (workers are --ephemeral)"},
		{Name: "model list", Status: "verified", Note: "app-server model/list"},
	}
}
