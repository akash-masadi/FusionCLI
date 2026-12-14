package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fusion/internal/testutil"
)

// TestInterruptAfterEditThenHandoff is the M3 acceptance scenario with
// deterministic agents: a lead edits and checkpoints, is killed before running
// the test, and a different agent continues from a reconstructed handoff
// without repeating the edit.
func TestInterruptAfterEditThenHandoff(t *testing.T) {
	isolate(t)
	fx := testutil.Fixture(t)
	notes := hashFile(t, filepath.Join(fx, "docs/notes.md"))
	scratch := hashFile(t, filepath.Join(fx, "scratch.txt"))

	// 1. "Claude lead" applies the fix and records a checkpoint (as fusion_checkpoint would).
	p := filepath.Join(fx, "src/paginate.js")
	b, _ := os.ReadFile(p)
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), "page * pageSize", "(page - 1) * pageSize", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	h := &harness{}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "checkpoint", "--lead", "claude", "--owns", "src/paginate.js",
		"--note", "applied offset fix", "--next", "run node --test once and report"); code != 0 {
		t.Fatalf("checkpoint exit %d %s", code, h.err.String())
	}
	edited := hashFile(t, p)
	// 2. The lead is killed here (before running the test): nothing else happens.

	// 3. Handoff to Codex.
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "handoff", "--to", "codex", "--print"); code != 0 {
		t.Fatalf("handoff exit %d %s", code, h.err.String())
	}
	prompt := h.out.String()
	for _, want := range []string{"do NOT re-apply", "src/paginate.js", "NEXT ACTION: run node --test once and report", "docs/notes.md", "drift since checkpoint: none"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("handoff missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "FUSION-CANARY") {
		t.Fatal("canary in handoff")
	}

	// 4. The "Codex lead" receives the prompt (fake records it) and performs the next action: run the test once.
	rec := filepath.Join(t.TempDir(), "codex-lead.jsonl")
	fake := testutil.FakeAgent(t, "codex", "FAKE_RECORD="+rec)
	cmd := exec.Command(fake, "exec", "--json", "-")
	cmd.Dir = fx
	cmd.Stdin = strings.NewReader(prompt)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fake codex lead: %v %s", err, out)
	}
	got, _ := os.ReadFile(rec)
	if !strings.Contains(string(got), "do NOT re-apply") {
		t.Fatal("codex lead did not receive the handoff")
	}
	test := exec.Command("node", "--test")
	test.Dir = fx
	if out, err := test.CombinedOutput(); err != nil {
		t.Fatalf("test should pass with the already-applied fix: %v\n%s", err, out)
	}

	// 5. The edit was not repeated or altered; unrelated user changes are intact.
	if hashFile(t, p) != edited {
		t.Fatal("edit was repeated or changed")
	}
	if hashFile(t, filepath.Join(fx, "docs/notes.md")) != notes || hashFile(t, filepath.Join(fx, "scratch.txt")) != scratch {
		t.Fatal("unrelated user changes modified")
	}
	if strings.Count(readFile(t, p), "(page - 1)") != 1 {
		t.Fatal("fix applied more than once")
	}

	// 6. Record the verified test; a second handoff says no re-run needed.
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "checkpoint", "--lead", "codex", "--owns", "src/paginate.js", "--verified-test", "node --test", "--exit", "0")
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "handoff", "--to", "claude")
	if !strings.Contains(h.out.String(), "passed on exactly the current content") {
		t.Fatal(h.out.String())
	}
}

func readFile(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestHandoffRequiresCheckpointAndDetectsDrift(t *testing.T) {
	isolate(t)
	fx := testutil.Fixture(t)
	h := &harness{}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "handoff", "--to", "codex"); code != ExitUsage || !strings.Contains(h.err.String()+h.out.String(), "") {
		t.Fatalf("exit %d", code)
	}
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "checkpoint", "--owns", "docs/notes.md")
	_ = os.WriteFile(filepath.Join(fx, "docs/notes.md"), []byte("changed after checkpoint\n"), 0o644)
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "--json", "handoff", "--to", "codex")
	var out struct {
		Plan struct {
			Clean    bool     `json:"no_drift"`
			Warnings []string `json:"warnings"`
		} `json:"plan"`
	}
	if err := json.Unmarshal(h.out.Bytes(), &out); err != nil || out.Plan.Clean || len(out.Plan.Warnings) == 0 {
		t.Fatalf("%v %s", err, h.out.String())
	}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "handoff", "--to", "gemini"); code != ExitUsage {
		t.Fatalf("exit %d", code)
	}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "handoff", "--to", "codex", "--exec"); code != ExitUsage {
		t.Fatalf("--exec without a TTY should be refused: %d", code)
	}
}

func TestResumeInterruptedTask(t *testing.T) {
	isolate(t)
	fx := testutil.Fixture(t)
	h := &harness{}
	// a worker that hangs, interrupted by cancelling the CLI context without a cancel request:
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(900 * time.Millisecond); cancel() }()
	h.run(t, ctx, fx, testutil.Env(), "hang", "delegate", "--to", "claude", "--read-only", "--yes", "--file", "src/paginate.js", "find it")
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "--json", "tasks")
	var ts []map[string]any
	_ = json.Unmarshal(h.out.Bytes(), &ts)
	if len(ts) != 1 || ts[0]["state"] != "cancelled" {
		t.Fatalf("%s", h.out.String())
	}
	// cancelled tasks are terminal: resume refuses
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "resume", ts[0]["id"].(string)); code != ExitUsage {
		t.Fatalf("resume of cancelled task: exit %d", code)
	}
	// rate-limited task can be resumed once the provider recovers
	h.run(t, context.Background(), fx, testutil.Env(), "quota", "delegate", "--to", "claude", "--read-only", "--yes", "--file", "src/paginate.js", "quota case")
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "--json", "tasks")
	_ = json.Unmarshal(h.out.Bytes(), &ts)
	var rl string
	for _, x := range ts {
		if x["state"] == "rate_limited" {
			rl = x["id"].(string)
		}
	}
	if rl == "" {
		t.Fatalf("no rate-limited task: %s", h.out.String())
	}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "resume", rl); code != 0 {
		t.Fatalf("resume exit %d %s", code, h.err.String())
	}
	if !strings.Contains(h.out.String(), "reference verified") {
		t.Fatal(h.out.String())
	}
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "tasks", "show", rl)
	if !strings.Contains(h.out.String(), "attempt=2") || !strings.Contains(h.out.String(), "resumed by user") {
		t.Fatal(h.out.String())
	}
	// native session resume prints the command only
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "resume", "--agent", "codex", "thr-1")
	if strings.TrimSpace(h.out.String()) != "codex resume thr-1" {
		t.Fatal(h.out.String())
	}
}

// TestFailureSimulations drives each failure through the CLI and checks the
// exit code, resulting task state and that no other provider was tried.
func TestFailureSimulations(t *testing.T) {
	cases := []struct {
		name, to, scenario string
		env                []string
		codexVars          []string
		code               int
		state, class       string
	}{
		{"quota exhausted", "claude", "quota", nil, nil, ExitProvider, "rate_limited", "quota_exhausted"},
		{"revoked auth", "claude", "auth", nil, nil, ExitProvider, "failed", "auth_failed"},
		{"unknown billing (api key source)", "claude", "api_key_source", nil, nil, ExitProvider, "failed", "billing_mismatch"},
		{"paid overage in use", "claude", "overage", nil, nil, ExitProvider, "failed", "billing_mismatch"},
		{"context overflow", "claude", "context", nil, nil, ExitProvider, "failed", "context_overflow"},
		{"codex quota", "codex", "quota", nil, nil, ExitProvider, "rate_limited", "quota_exhausted"},
		{"codex credits would be consumed", "codex", "ok", nil, []string{"FAKE_LIMITS=credits"}, ExitBlocked, "", ""},
		{"api key in env", "codex", "ok", []string{"OPENAI_API_KEY=sk-test"}, nil, ExitBlocked, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			isolate(t)
			fx := testutil.Fixture(t)
			h := &harness{codexVars: c.codexVars}
			code := h.run(t, context.Background(), fx, testutil.Env(c.env...), c.scenario, "delegate", "--to", c.to, "--read-only", "--yes", "--file", "src/paginate.js", "x")
			if code != c.code {
				t.Fatalf("exit %d want %d\n%s", code, c.code, h.err.String())
			}
			h.run(t, context.Background(), fx, testutil.Env(), "ok", "--json", "tasks")
			var ts []map[string]any
			_ = json.Unmarshal(h.out.Bytes(), &ts)
			if c.state == "" {
				if len(ts) != 0 {
					t.Fatalf("blocked-before-submit should create no task: %v", ts)
				}
				return
			}
			if len(ts) != 1 {
				t.Fatalf("expected exactly one task (no fallback), got %d", len(ts))
			}
			if ts[0]["state"] != c.state || ts[0]["error_class"] != c.class || ts[0]["to"] != c.to {
				t.Fatalf("%v", ts[0])
			}
		})
	}
}

func TestUnavailableProvider(t *testing.T) {
	isolate(t)
	fx := testutil.Fixture(t)
	var out, errb strings.Builder
	app := &App{Version: "t", Stdout: &out, Stderr: &errb, Env: testutil.Env()}
	t.Setenv("FUSION_CLAUDE_BIN", "/nonexistent/claude")
	root := NewRoot(app)
	root.SetArgs([]string{"delegate", "--to", "claude", "--read-only", "--yes", "--file", "src/paginate.js", "x"})
	wd, _ := os.Getwd()
	_ = os.Chdir(fx)
	defer func() { _ = os.Chdir(wd) }()
	err := root.Execute()
	if CodeOf(err) != ExitBlocked || !strings.Contains(errb.String(), "claude CLI not found") {
		t.Fatalf("code %d err %v stderr %s", CodeOf(err), err, errb.String())
	}
}
