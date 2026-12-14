package agy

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

func agent(t *testing.T, attested bool, vars ...string) *Agent {
	return &Agent{BinOverride: testutil.FakeAgent(t, "agy", vars...), OverageDisabledAttested: attested}
}

func run(t *testing.T, scenario string) (provider.RunResult, string, error) {
	rec := filepath.Join(t.TempDir(), "rec.jsonl")
	a := agent(t, true, "FAKE_SCENARIO="+scenario, "FAKE_RECORD="+rec)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := a.Run(ctx, provider.RunRequest{Prompt: []byte("SECRET-PROMPT-BYTES"), Schema: json.RawMessage(findings.Schema), Dir: t.TempDir(),
		Env: testutil.Env("GEMINI_API_KEY=x")}, nil)
	return res, rec, err
}

func TestRunOKUsesStdinProtocol(t *testing.T) {
	res, rec, err := run(t, "ok")
	if err != nil {
		t.Fatal(err)
	}
	if res.SessionRef != "conv-fake-1" || res.Usage.InputTokens != 900 || res.Usage.OutputTokens != 50 {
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
	for _, want := range []string{"--input-format stream-json", "--output-format stream-json", "--mode plan", "--sandbox", "--json-schema"} {
		if !strings.Contains(args, want) {
			t.Fatalf("missing %q in %s", want, args)
		}
	}
	if strings.Contains(args, "SECRET-PROMPT") || strings.Contains(args, "dangerously") {
		t.Fatal("prompt in argv or unsafe flag")
	}
	if !strings.Contains(r.Stdin, `"event":"user"`) || !strings.Contains(r.Stdin, "SECRET-PROMPT-BYTES") {
		t.Fatalf("stdin %q", r.Stdin)
	}
	if strings.Contains(strings.Join(r.EnvKeys, ","), "GEMINI_API_KEY") {
		t.Fatal("API key leaked to child")
	}
}

func TestErrorScenarios(t *testing.T) {
	cases := map[string]provider.Class{
		"auth":          provider.AuthFailed,
		"interrupted":   provider.Cancelled,
		"no_structured": provider.Protocol,
		"malformed":     provider.Protocol,
	}
	for sc, want := range cases {
		t.Run(sc, func(t *testing.T) {
			_, _, err := run(t, sc)
			if got := provider.ClassOf(err); got != want {
				t.Fatalf("class %s want %s (%v)", got, want, err)
			}
		})
	}
	if _, _, err := run(t, "soft_denied"); err != nil {
		t.Fatalf("soft denial should be surfaced, not fatal: %v", err)
	}
}

func TestCancelAndWriteRefused(t *testing.T) {
	a := agent(t, true, "FAKE_SCENARIO=hang")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(500*time.Millisecond, cancel)
	if _, err := a.Run(ctx, provider.RunRequest{Prompt: []byte("p"), Dir: t.TempDir(), Env: testutil.Env()}, nil); provider.ClassOf(err) != provider.Cancelled {
		t.Fatalf("err %v", err)
	}
	if _, err := a.Run(context.Background(), provider.RunRequest{Profile: provider.Write}, nil); provider.ClassOf(err) != provider.PermissionDenied {
		t.Fatalf("err %v", err)
	}
}

func TestPreflightBlocksUnknownBilling(t *testing.T) {
	pre := func(a *Agent, env []string) policy.Verdict {
		return a.Preflight(context.Background(), provider.PreflightRequest{Env: env, Profile: policy.SubscriptionOnly})
	}
	if v := pre(agent(t, false), testutil.Env()); v.Allowed || !strings.Contains(v.Reason, "overage") {
		t.Fatalf("%+v", v)
	}
	if v := pre(agent(t, true), testutil.Env("GEMINI_API_KEY=k")); v.Allowed || !strings.Contains(v.Reason, "GEMINI_API_KEY") {
		t.Fatalf("%+v", v)
	}
	if v := pre(agent(t, true), testutil.Env()); !v.Allowed {
		t.Fatalf("%+v", v)
	}
	d := agent(t, true).Discover(context.Background())
	if !d.Installed || d.LoggedIn != "unknown" {
		t.Fatalf("%+v", d)
	}
}
