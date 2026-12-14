package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fusion/internal/findings"
	"fusion/internal/policy"
	"fusion/internal/provider"
	"fusion/internal/testutil"
)

func agent(t *testing.T, vars ...string) *Agent {
	a := New("test")
	a.BinOverride = testutil.FakeAgent(t, "codex", vars...)
	return a
}

func run(t *testing.T, scenario string) (provider.RunResult, string, error) {
	t.Helper()
	rec := filepath.Join(t.TempDir(), "rec.jsonl")
	a := agent(t, "FAKE_SCENARIO="+scenario, "FAKE_RECORD="+rec)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := a.Run(ctx, provider.RunRequest{Prompt: []byte("PROMPT-BYTES"), Schema: json.RawMessage(findings.Schema), Dir: t.TempDir(),
		Env: testutil.Env("OPENAI_API_KEY=sk-nope", "CODEX_API_KEY=sk-nope")}, nil)
	return res, rec, err
}

func TestRunOK(t *testing.T) {
	res, rec, err := run(t, "ok")
	if err != nil {
		t.Fatal(err)
	}
	if res.SessionRef != "thr-fake-1" || res.Usage.InputTokens != 1200 || res.Billing.Route != RouteID {
		t.Fatalf("%+v", res)
	}
	if _, err := findings.Parse(res.Structured); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(rec)
	var r struct {
		Args    []string `json:"args"`
		Stdin   string   `json:"stdin"`
		EnvKeys []string `json:"env_keys"`
	}
	_ = json.Unmarshal([]byte(strings.SplitN(string(b), "\n", 2)[0]), &r)
	args := strings.Join(r.Args, " ")
	for _, want := range []string{"exec --json", "--sandbox read-only", "--ephemeral", "--ignore-user-config", "--ignore-rules", "--output-schema", " -"} {
		if !strings.Contains(args, want) {
			t.Fatalf("missing %q in %s", want, args)
		}
	}
	if strings.Contains(args, "PROMPT-BYTES") || r.Stdin != "PROMPT-BYTES" {
		t.Fatal("prompt must travel via stdin only")
	}
	if strings.Contains(args, "danger") || strings.Contains(args, "workspace-write") {
		t.Fatal("unsafe sandbox flag")
	}
	keys := strings.Join(r.EnvKeys, ",")
	if strings.Contains(keys, "OPENAI_API_KEY") || strings.Contains(keys, "CODEX_API_KEY") {
		t.Fatal("API keys leaked to child")
	}
}

func TestNativeReadOnlyKeepsUserConfig(t *testing.T) {
	args := strings.Join(Args(provider.RunRequest{Profile: provider.NativeReadOnly}, "s.json"), " ")
	if strings.Contains(args, "--ignore-user-config") || !strings.Contains(args, "--sandbox read-only") {
		t.Fatal(args)
	}
}

func TestErrorScenarios(t *testing.T) {
	cases := map[string]provider.Class{
		"quota":            provider.QuotaExhausted,
		"auth":             provider.AuthFailed,
		"malformed":        provider.Protocol,
		"partial":          provider.Protocol,
		"no_final":         provider.Protocol,
		"invalid_findings": provider.Protocol,
	}
	for sc, want := range cases {
		t.Run(sc, func(t *testing.T) {
			_, _, err := run(t, sc)
			if got := provider.ClassOf(err); got != want {
				t.Fatalf("class %s want %s (%v)", got, want, err)
			}
		})
	}
}

func TestCancel(t *testing.T) {
	a := agent(t, "FAKE_SCENARIO=hang")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(600*time.Millisecond, cancel)
	start := time.Now()
	_, err := a.Run(ctx, provider.RunRequest{Prompt: []byte("p"), Dir: t.TempDir(), Env: testutil.Env()}, nil)
	if provider.ClassOf(err) != provider.Cancelled || time.Since(start) > 7*time.Second {
		t.Fatalf("err %v after %s", err, time.Since(start))
	}
}

func pre(t *testing.T, env []string, vars ...string) policy.Verdict {
	return agent(t, vars...).Preflight(context.Background(), provider.PreflightRequest{Env: env, Profile: policy.SubscriptionOnly})
}

func TestPreflight(t *testing.T) {
	if v := pre(t, testutil.Env()); !v.Allowed || !strings.Contains(v.Reason, "plus") {
		t.Fatalf("%+v", v)
	}
	cases := map[string]struct {
		env  []string
		vars []string
		frag string
	}{
		"api key env":     {testutil.Env("CODEX_API_KEY=sk-123"), nil, "CODEX_API_KEY"},
		"logged out":      {testutil.Env(), []string{"FAKE_AUTH=loggedout"}, "not logged in"},
		"api key login":   {testutil.Env(), []string{"FAKE_AUTH=apikey"}, "not logged in with ChatGPT"},
		"api key account": {testutil.Env(), []string{"FAKE_ACCOUNT=apikey"}, "not a ChatGPT plan"},
		"no account":      {testutil.Env(), []string{"FAKE_ACCOUNT=none"}, "no account"},
		"limit reached":   {testutil.Env(), []string{"FAKE_LIMITS=reached"}, "limit reached"},
		"credits":         {testutil.Env(), []string{"FAKE_LIMITS=credits"}, "credits"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			v := pre(t, c.env, c.vars...)
			if v.Allowed || !strings.Contains(v.Reason, c.frag) {
				t.Fatalf("%+v", v)
			}
			if strings.Contains(v.Reason, "sk-") || strings.Contains(v.Reason, "@") || strings.Contains(v.Reason, "secret-id") {
				t.Fatalf("leak: %s", v.Reason)
			}
		})
	}
	// credits allowed only when explicitly enabled
	a := agent(t, "FAKE_LIMITS=credits")
	a.AllowCredits = true
	if v := a.Preflight(context.Background(), provider.PreflightRequest{Env: testutil.Env(), Profile: policy.Metered}); !v.Allowed {
		t.Fatalf("%+v", v)
	}
	// plan change since trust
	if v := agent(t).Preflight(context.Background(), provider.PreflightRequest{Env: testutil.Env(), Profile: policy.SubscriptionOnly, ExpectPlan: "pro"}); v.Allowed {
		t.Fatalf("%+v", v)
	}
}

func TestDiscover(t *testing.T) {
	d := agent(t).Discover(context.Background())
	if !d.Installed || d.LoggedIn != "yes" || d.AuthMethod != "chatgpt" || !strings.Contains(d.Version, "9.9.9") {
		t.Fatalf("%+v", d)
	}
}

func TestClassify(t *testing.T) {
	cases := map[string]provider.Class{
		"You've hit your usage limit":           provider.QuotaExhausted,
		"429 Too Many Requests":                 provider.RateLimited,
		"401 Unauthorized":                      provider.AuthFailed,
		"context window exceeded":               provider.ContextOverflow,
		"stream disconnected before completion": provider.Network,
		"":                                      provider.Unknown,
	}
	for in, want := range cases {
		if got := classify(in); got != want {
			t.Errorf("%q → %s want %s", in, got, want)
		}
	}
}
