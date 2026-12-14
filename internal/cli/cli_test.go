package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fusion/internal/config"
	"fusion/internal/provider"
	"fusion/internal/provider/claude"
	"fusion/internal/provider/codex"
	"fusion/internal/testutil"
)

type harness struct {
	out, err bytes.Buffer
	rec      string
	// extra FAKE_* vars for the codex persona (e.g. FAKE_LIMITS=credits)
	codexVars []string
}

// isolate points Fusion's state and config at temp dirs for this test.
func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("FUSION_STATE_DIR", t.TempDir())
	t.Setenv("FUSION_CONFIG_DIR", t.TempDir())
}

func (h *harness) run(t *testing.T, ctx context.Context, dir string, env []string, scenario string, args ...string) int {
	t.Helper()
	if os.Getenv("FUSION_STATE_DIR") == "" {
		isolate(t)
	}
	h.out.Reset()
	h.err.Reset()
	h.rec = filepath.Join(t.TempDir(), "rec.jsonl")
	fakeClaude := testutil.FakeAgent(t, "claude", "FAKE_SCENARIO="+scenario, "FAKE_RECORD="+h.rec)
	fakeCodex := testutil.FakeAgent(t, "codex", append([]string{"FAKE_SCENARIO=" + scenario, "FAKE_RECORD=" + h.rec}, h.codexVars...)...)
	app := &App{Version: "test", Stdout: &h.out, Stderr: &h.err, Env: env,
		Agents: func(cfg config.Config) []provider.Agent {
			cx := codex.New("test")
			cx.BinOverride = fakeCodex
			return []provider.Agent{&claude.Agent{BinOverride: fakeClaude}, cx}
		}}
	root := NewRoot(app)
	root.SetArgs(append([]string{}, args...))
	wd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(wd) }()
	err := root.ExecuteContext(ctx)
	return CodeOf(err)
}

func hashFile(t *testing.T, p string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

func TestDelegateEndToEnd(t *testing.T) {
	fx := testutil.Fixture(t)
	notesBefore := hashFile(t, filepath.Join(fx, "docs/notes.md"))
	scratchBefore := hashFile(t, filepath.Join(fx, "scratch.txt"))
	h := &harness{}
	code := h.run(t, context.Background(), fx, testutil.Env(), "ok",
		"delegate", "--to", "claude", "--read-only", "--yes",
		"--file", "src/paginate.js", "--file", "test/paginate.test.js", "--file", ".env", "--file", "src/env-link", "--file", "keys/id_ed25519",
		"Find the failing boundary")
	if code != ExitOK {
		t.Fatalf("exit %d\nstderr:\n%s", code, h.err.String())
	}
	stdout, stderr := h.out.String(), h.err.String()
	for _, want := range []string{"[HIGH] src/paginate.js:14", "paginate", "reference verified", "apiKeySource=none", "files_touched=0"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout missing %q:\n%s", want, stdout)
		}
	}
	for _, want := range []string{"withheld: environment files", "withheld: symlinks", "withheld: path is in a protected directory", "init session on subscription", "progress"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr missing %q:\n%s", want, stderr)
		}
	}
	rec, err := os.ReadFile(h.rec)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(rec, []byte("FUSION-CANARY")) || bytes.Contains(rec, []byte("PRIVATE KEY")) || bytes.Contains(rec, []byte("mongodb://")) {
		t.Fatal("canary or secret reached the worker")
	}
	if !bytes.Contains(rec, []byte("const start = page * pageSize")) {
		t.Fatal("expected source excerpt in worker input")
	}
	var r struct {
		Cwd string `json:"cwd"`
	}
	_ = json.Unmarshal(bytes.SplitN(rec, []byte("\n"), 2)[0], &r)
	if strings.HasPrefix(r.Cwd, fx) {
		t.Fatalf("isolated worker ran inside the repository: %s", r.Cwd)
	}
	if hashFile(t, filepath.Join(fx, "docs/notes.md")) != notesBefore || hashFile(t, filepath.Join(fx, "scratch.txt")) != scratchBefore {
		t.Fatal("unrelated user changes were modified")
	}
}

func TestDelegateJSON(t *testing.T) {
	fx := testutil.Fixture(t)
	h := &harness{}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "--json", "delegate", "--to", "claude", "--read-only", "--yes", "--file", "src/paginate.js", "x"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.err.String())
	}
	var out struct {
		Result struct {
			Findings []struct {
				File              string `json:"file"`
				VerifiedReference bool   `json:"verified_reference"`
			} `json:"findings"`
		} `json:"result"`
		Run struct {
			Billing struct {
				APIKeySource string `json:"api_key_source"`
			} `json:"billing"`
		} `json:"run"`
		Task struct {
			State string `json:"state"`
		} `json:"task"`
	}
	if err := json.Unmarshal(h.out.Bytes(), &out); err != nil {
		t.Fatalf("%v\n%s", err, h.out.String())
	}
	if len(out.Result.Findings) != 1 || !out.Result.Findings[0].VerifiedReference || out.Run.Billing.APIKeySource != "none" || out.Task.State != "completed" {
		t.Fatalf("%+v", out)
	}
}

func TestDelegateBlockedByAPIKeyEnv(t *testing.T) {
	fx := testutil.Fixture(t)
	h := &harness{}
	code := h.run(t, context.Background(), fx, testutil.Env("ANTHROPIC_API_KEY=sk-ant-supersecretvalue"), "ok",
		"delegate", "--to", "claude", "--read-only", "--yes", "--file", "src/paginate.js", "x")
	if code != ExitBlocked {
		t.Fatalf("exit %d", code)
	}
	if strings.Contains(h.err.String()+h.out.String(), "supersecret") {
		t.Fatal("secret value printed")
	}
	if _, err := os.Stat(h.rec); err == nil {
		t.Fatal("worker was started despite the block")
	}
}

func TestDelegatePreviewRunsNothing(t *testing.T) {
	fx := testutil.Fixture(t)
	h := &harness{}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "delegate", "--to", "claude", "--read-only", "--preview", "--file", "src/paginate.js", "x"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if _, err := os.Stat(h.rec); err == nil {
		t.Fatal("preview started a worker")
	}
	if !strings.Contains(h.err.String(), "src/paginate.js") {
		t.Fatal(h.err.String())
	}
}

func TestDelegateRequiresConfirmationWithoutTTY(t *testing.T) {
	fx := testutil.Fixture(t)
	h := &harness{}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "delegate", "--to", "claude", "--read-only", "--file", "src/paginate.js", "x"); code != ExitBlocked {
		t.Fatalf("exit %d", code)
	}
}

func TestDelegateUsageErrors(t *testing.T) {
	fx := testutil.Fixture(t)
	h := &harness{}
	cases := [][]string{
		{"delegate", "--to", "claude", "--file", "src/paginate.js", "x"},                         // no --read-only
		{"delegate", "--to", "gemini", "--read-only", "--yes", "--file", "src/paginate.js", "x"}, // unknown agent
		{"delegate", "--from", "claude", "--to", "claude", "--read-only", "--yes", "x"},          // self delegation
		{"delegate", "--to", "claude", "--read-only", "--yes", "--file", ".env", "x"},            // nothing passes policy
	}
	for _, c := range cases {
		if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", c...); code != ExitUsage {
			t.Errorf("%v: exit %d (%s)", c, code, h.err.String())
		}
	}
}

func TestDelegateProviderErrorExitCode(t *testing.T) {
	fx := testutil.Fixture(t)
	h := &harness{}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "quota", "delegate", "--to", "claude", "--read-only", "--yes", "--file", "src/paginate.js", "x"); code != ExitProvider {
		t.Fatalf("exit %d", code)
	}
}

func TestDelegateCancel(t *testing.T) {
	fx := testutil.Fixture(t)
	h := &harness{}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(800 * time.Millisecond); cancel() }()
	start := time.Now()
	code := h.run(t, ctx, fx, testutil.Env(), "hang", "delegate", "--to", "claude", "--read-only", "--yes", "--file", "src/paginate.js", "x")
	if code != ExitCancelled {
		t.Fatalf("exit %d: %s", code, h.err.String())
	}
	if el := time.Since(start); el > 7*time.Second {
		t.Fatalf("cancel took %s", el)
	}
}

func TestDoctorOfflineJSON(t *testing.T) {
	h := &harness{}
	if code := h.run(t, context.Background(), t.TempDir(), testutil.Env("OPENAI_API_KEY=sk-hidden-value"), "ok", "--json", "doctor", "--offline"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	s := h.out.String()
	if strings.Contains(s, "sk-hidden-value") || !strings.Contains(s, "OPENAI_API_KEY") || strings.Contains(s, "@") {
		t.Fatal(s)
	}
}
