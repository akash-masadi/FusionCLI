package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"fusion/internal/findings"
	"fusion/internal/policy"
	"fusion/internal/provider"
	"fusion/internal/testutil"
)

func run(t *testing.T, scenario string, timeout time.Duration) (provider.RunResult, []provider.Event, error) {
	t.Helper()
	rec := filepath.Join(t.TempDir(), "rec.jsonl")
	a := &Agent{BinOverride: testutil.FakeAgent(t, "claude", "FAKE_SCENARIO="+scenario, "FAKE_RECORD="+rec)}
	var evs []provider.Event
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	res, err := a.Run(ctx, provider.RunRequest{Prompt: []byte("PROMPT"), Schema: json.RawMessage(findings.Schema), Dir: t.TempDir(),
		Env: testutil.Env("ANTHROPIC_API_KEY=sk-should-not-pass")}, func(e provider.Event) { evs = append(evs, e) })
	return res, evs, err
}

func TestRunOK(t *testing.T) {
	res, evs, err := run(t, "ok", 20*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if res.Billing.APIKeySource != "none" || res.Billing.Overage != "rejected" || res.SessionRef != "sess-fake-1" || res.Model != "fake-model" {
		t.Fatalf("billing/session: %+v", res)
	}
	if res.Usage.InputTokens != 110 || res.Usage.OutputTokens != 50 || res.Usage.CachedInputTokens != 5 {
		t.Fatalf("usage %+v", res.Usage)
	}
	if len(res.Billing.Windows) != 1 || res.Billing.Windows[0].UsedPercent != 25 {
		t.Fatalf("windows %+v", res.Billing.Windows)
	}
	if _, err := findings.Parse(res.Structured); err != nil {
		t.Fatal(err)
	}
	var sawProgress bool
	for _, e := range evs {
		if e.Kind == "progress" {
			sawProgress = true
			if strings.ContainsRune(e.Text, 0x1b) {
				t.Fatal("escape sequence reached sink")
			}
		}
	}
	if !sawProgress {
		t.Fatalf("no progress events: %+v", evs)
	}
}

func TestChildEnvAndArgs(t *testing.T) {
	rec := filepath.Join(t.TempDir(), "rec.jsonl")
	a := &Agent{BinOverride: testutil.FakeAgent(t, "claude", "FAKE_RECORD="+rec)}
	_, err := a.Run(context.Background(), provider.RunRequest{Prompt: []byte("SECRET-PROMPT-BYTES"), Schema: json.RawMessage(findings.Schema), Dir: t.TempDir(),
		Env: testutil.Env("ANTHROPIC_API_KEY=sk-should-not-pass", "OPENAI_API_KEY=x")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(rec)
	var r struct {
		Args    []string `json:"args"`
		Stdin   string   `json:"stdin"`
		EnvKeys []string `json:"env_keys"`
	}
	if err := json.Unmarshal([]byte(strings.SplitN(string(b), "\n", 2)[0]), &r); err != nil {
		t.Fatal(err)
	}
	if r.Stdin != "SECRET-PROMPT-BYTES" {
		t.Fatalf("stdin %q", r.Stdin)
	}
	joined := strings.Join(r.Args, " ")
	for _, a := range r.Args {
		if strings.Contains(a, "SECRET-PROMPT") {
			t.Fatal("prompt leaked into argv")
		}
	}
	for _, want := range []string{"-p", "--safe-mode", "--strict-mcp-config", "--no-session-persistence", "--json-schema", "stream-json"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %s in %s", want, joined)
		}
	}
	if strings.Contains(joined, "--bare") {
		t.Fatal("--bare must never be used on subscription routes")
	}
	keys := strings.Join(r.EnvKeys, ",")
	if strings.Contains(keys, "ANTHROPIC_API_KEY") || strings.Contains(keys, "OPENAI_API_KEY") || !strings.Contains(keys, "FUSION_DEPTH") {
		t.Fatalf("child env keys %s", keys)
	}
}

func TestToolsEmptyArgIsSeparate(t *testing.T) {
	args := Args(provider.RunRequest{Profile: provider.Isolated})
	for i, a := range args {
		if a == "--tools" {
			if i+1 >= len(args) || args[i+1] != "" {
				t.Fatalf("--tools must be followed by an empty arg: %q", args)
			}
			return
		}
	}
	t.Fatal("--tools missing")
}

func TestNativeReadOnlyArgs(t *testing.T) {
	joined := strings.Join(Args(provider.RunRequest{Profile: provider.NativeReadOnly}), " ")
	if strings.Contains(joined, "--safe-mode") || !strings.Contains(joined, "Read,Grep,Glob") || !strings.Contains(joined, "dontAsk") {
		t.Fatal(joined)
	}
}

func TestErrorScenarios(t *testing.T) {
	cases := map[string]provider.Class{
		"api_key_source":       provider.BillingMismatch,
		"overage":              provider.BillingMismatch,
		"quota":                provider.QuotaExhausted,
		"auth":                 provider.AuthFailed,
		"context":              provider.ContextOverflow,
		"malformed":            provider.Protocol,
		"partial":              provider.Protocol,
		"no_structured":        provider.Protocol,
		"oversize":             provider.Protocol,
		"exit_nonzero_success": provider.Protocol,
	}
	for sc, want := range cases {
		t.Run(sc, func(t *testing.T) {
			_, _, err := run(t, sc, 20*time.Second)
			if got := provider.ClassOf(err); got != want {
				t.Fatalf("class %s, want %s (err %v)", got, want, err)
			}
		})
	}
}

func TestQuotaCarriesRetryAfter(t *testing.T) {
	_, _, err := run(t, "quota", 20*time.Second)
	pe, ok := err.(*provider.Error)
	if !ok || pe.RetryAfter.IsZero() {
		t.Fatalf("err %#v", err)
	}
}

func TestOutOfOrderStillVerifiesBilling(t *testing.T) {
	if _, _, err := run(t, "out_of_order", 20*time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestCancelStopsGroupPromptly(t *testing.T) {
	rec := filepath.Join(t.TempDir(), "rec.jsonl")
	a := &Agent{BinOverride: testutil.FakeAgent(t, "claude", "FAKE_SCENARIO=hang", "FAKE_RECORD="+rec)}
	ctx, cancel := context.WithCancel(context.Background())
	pids := make(chan int, 1)
	go func() {
		time.Sleep(700 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := a.Run(ctx, provider.RunRequest{Prompt: []byte("p"), Dir: t.TempDir(), Env: testutil.Env()}, func(e provider.Event) {
		if e.Kind == "start" {
			var pid int
			_, _ = fmt.Sscanf(e.Text, "claude worker started (pid %d)", &pid)
			pids <- pid
		}
	})
	if provider.ClassOf(err) != provider.Cancelled {
		t.Fatalf("err %v", err)
	}
	if el := time.Since(start); el > 7*time.Second {
		t.Fatalf("cancel took %s", el)
	}
	pid := <-pids
	if pid > 0 {
		if err := syscall.Kill(-pid, 0); err == nil {
			t.Fatalf("process group %d still alive after cancel", pid)
		}
	}
}

func TestDeadline(t *testing.T) {
	a := &Agent{BinOverride: testutil.FakeAgent(t, "claude", "FAKE_SCENARIO=hang")}
	_, err := a.Run(context.Background(), provider.RunRequest{Prompt: []byte("p"), Dir: t.TempDir(), Env: testutil.Env(), Deadline: time.Now().Add(500 * time.Millisecond)}, nil)
	if provider.ClassOf(err) != provider.Timeout {
		t.Fatalf("err %v", err)
	}
}

func TestUnavailable(t *testing.T) {
	a := &Agent{BinOverride: "/nonexistent/claude"}
	_, err := a.Run(context.Background(), provider.RunRequest{Dir: t.TempDir()}, nil)
	if provider.ClassOf(err) != provider.Unavailable {
		t.Fatalf("err %v", err)
	}
}

func TestPreflight(t *testing.T) {
	ok := &Agent{BinOverride: testutil.FakeAgent(t, "claude")}
	if v := ok.Preflight(context.Background(), provider.PreflightRequest{Env: testutil.Env(), Profile: policy.SubscriptionOnly}); !v.Allowed || v.Billing != policy.BillingSubscription {
		t.Fatalf("%+v", v)
	}
	if v := ok.Preflight(context.Background(), provider.PreflightRequest{Env: testutil.Env("ANTHROPIC_API_KEY=sk-x"), Profile: policy.SubscriptionOnly}); v.Allowed || !strings.Contains(v.Reason, "ANTHROPIC_API_KEY") || strings.Contains(v.Reason, "sk-x") {
		t.Fatalf("%+v", v)
	}
	if v := ok.Preflight(context.Background(), provider.PreflightRequest{Env: testutil.Env(), Profile: policy.LocalOnly}); v.Allowed {
		t.Fatalf("%+v", v)
	}
	apikey := &Agent{BinOverride: testutil.FakeAgent(t, "claude", "FAKE_AUTH=apikey")}
	if v := apikey.Preflight(context.Background(), provider.PreflightRequest{Env: testutil.Env(), Profile: policy.SubscriptionOnly}); v.Allowed {
		t.Fatalf("%+v", v)
	}
	out := &Agent{BinOverride: testutil.FakeAgent(t, "claude", "FAKE_AUTH=loggedout")}
	if v := out.Preflight(context.Background(), provider.PreflightRequest{Env: testutil.Env(), Profile: policy.SubscriptionOnly}); v.Allowed || !strings.Contains(v.Reason, "not logged in") {
		t.Fatalf("%+v", v)
	}
	missing := &Agent{BinOverride: "/nonexistent/claude"}
	if v := missing.Preflight(context.Background(), provider.PreflightRequest{Env: testutil.Env(), Profile: policy.SubscriptionOnly}); v.Allowed {
		t.Fatalf("%+v", v)
	}
}

func TestDiscoverNeverExposesEmail(t *testing.T) {
	a := &Agent{BinOverride: testutil.FakeAgent(t, "claude")}
	d := a.Discover(context.Background())
	b, _ := json.Marshal(d)
	if strings.Contains(string(b), "@") || d.LoggedIn != "yes" || d.Plan != "pro" || !strings.Contains(d.Version, "9.9.9") {
		t.Fatalf("%s", b)
	}
}
