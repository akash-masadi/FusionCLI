package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"fusion/internal/testutil"
)

func multirepo(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "ws")
	out, err := exec.Command("bash", filepath.Join(testutil.RepoRoot(t), "fixtures", "make-multirepo-fixture.sh"), dir).CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	real, _ := filepath.EvalSymlinks(dir)
	return real
}

func TestReviewAgainstBase(t *testing.T) {
	isolate(t)
	fx := testutil.Fixture(t)
	h := &harness{}
	// committed fixture has no diff vs main except the dirty notes file; make a code change
	p := filepath.Join(fx, "src/paginate.js")
	b, _ := os.ReadFile(p)
	_ = os.WriteFile(p, []byte(strings.Replace(string(b), "page * pageSize", "page * pageSize + 0", 1)), 0o644)
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "review", "--agent", "codex", "--base", "main", "--yes"); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.err.String())
	}
	if !strings.Contains(h.out.String(), "reference verified") || !strings.Contains(h.err.String(), "(diff)") {
		t.Fatalf("out:\n%s\nerr:\n%s", h.out.String(), h.err.String())
	}
	rec, _ := os.ReadFile(h.rec)
	if !strings.Contains(string(rec), "page * pageSize + 0") || strings.Contains(string(rec), "FUSION-CANARY") {
		t.Fatal("diff missing or canary leaked")
	}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "review", "--agent", "codex", "--base", "nope", "--yes"); code != ExitUsage {
		t.Fatalf("unknown base: exit %d", code)
	}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "review", "--agent", "codex", "--base", "--upload-pack=x", "--yes"); code != ExitUsage {
		t.Fatalf("option-like base must be rejected: exit %d", code)
	}
}

func TestDebate(t *testing.T) {
	isolate(t)
	fx := testutil.Fixture(t)
	h := &harness{}
	code := h.run(t, context.Background(), fx, testutil.Env(), "opinion", "debate", "Compare cursor pagination and viewport loading",
		"--file", "src/paginate.js", "--yes", "--settle", "echo settled-evidence")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, h.err.String())
	}
	out := h.out.String()
	for _, want := range []string{"Round 1", "Round 2", "[claude]", "[codex]", "cursor pagination", "viewport loading", "identical for both agents",
		"test to settle", "settled-evidence", "exited 0", "does not pick a winner"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	// 4 tasks (2 proposals + 2 critiques) sharing one parent; critiques saw the other proposal
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "--json", "tasks")
	var ts []map[string]any
	_ = json.Unmarshal(h.out.Bytes(), &ts)
	kinds := map[string]int{}
	parents := map[string]bool{}
	for _, x := range ts {
		kinds[x["kind"].(string)]++
		parents[x["parent_id"].(string)] = true
	}
	if kinds["proposal"] != 2 || kinds["critique"] != 2 || len(parents) != 1 {
		t.Fatalf("kinds %v parents %v", kinds, parents)
	}
}

func TestParallelWritesInWorktreesAndConflict(t *testing.T) {
	isolate(t)
	ws := multirepo(t)
	h := &harness{}
	run := func(scenario string, args ...string) int {
		return h.run(t, context.Background(), ws, testutil.Env(), scenario, args...)
	}
	if code := run("ok", "worktree", "add", "api-hasnext", "--repo", "api", "--owner", "claude", "--owns", "src/contract.js", "--owns", "src/handler.js"); code != 0 {
		t.Fatalf("%d %s", code, h.err.String())
	}
	if code := run("ok", "worktree", "add", "web-hasnext", "--repo", "web", "--owner", "codex", "--owns", "src/client.js"); code != 0 {
		t.Fatalf("%d %s", code, h.err.String())
	}
	if code := run("ok", "worktree", "add", "nope", "--repo", "legacy-api"); code != ExitBlocked {
		t.Fatalf("read-only repo worktree: %d", code)
	}

	// Claude (fake) writes the api side.
	h.codexVars = nil
	apiEdits := "src/contract.js|'totalPages']|'totalPages', 'hasNext'];;src/handler.js|page, totalPages };|page, totalPages, hasNext: page < totalPages };"
	h2 := &harness{}
	code := runWithFake(t, h2, ws, "claude", []string{"FAKE_SCENARIO=change", "FAKE_EDIT=" + apiEdits},
		"delegate", "--write", "--worktree", "api-hasnext", "--to", "claude", "--yes", "Add hasNext to the PinPage contract")
	if code != 0 || !strings.Contains(h2.out.String(), "actual changes in api-hasnext (from git): src/contract.js, src/handler.js") {
		t.Fatalf("exit %d\n%s\n%s", code, h2.out.String(), h2.err.String())
	}
	// Codex (fake) writes the web side, and also touches a file it does not own.
	webEdits := "src/client.js|'totalPages']|'totalPages', 'hasNext'];;src/client.js|return resp.page < resp.totalPages|return resp.hasNext;;README.md||sneaky\\n"
	code = runWithFake(t, h2, ws, "codex", []string{"FAKE_SCENARIO=change", "FAKE_EDIT=" + webEdits},
		"delegate", "--write", "--worktree", "web-hasnext", "--to", "codex", "--yes", "Use hasNext in the client")
	if code != 0 || !strings.Contains(h2.out.String(), "OWNERSHIP VIOLATION: README.md") {
		t.Fatalf("exit %d\n%s\n%s", code, h2.out.String(), h2.err.String())
	}
	// wrong owner refused
	if code := runWithFake(t, h2, ws, "claude", []string{"FAKE_SCENARIO=change"}, "delegate", "--write", "--worktree", "web-hasnext", "--to", "claude", "--yes", "x"); code != ExitUsage {
		t.Fatalf("owner mismatch: %d", code)
	}
	// write without worktree refused
	if code := run("ok", "delegate", "--write", "--to", "claude", "--yes", "x"); code != ExitUsage {
		t.Fatalf("write without worktree: %d", code)
	}

	// Integration check with the contract test.
	if code := run("ok", "integrate", "--check", "api-hasnext", "web-hasnext"); code != 0 {
		t.Fatalf("integration should pass: %d\n%s", code, h.out.String())
	}
	if !strings.Contains(h.out.String(), "read-only repo legacy-api: unchanged") || !strings.Contains(h.out.String(), "contract: node contract-test.mjs") {
		t.Fatal(h.out.String())
	}
	if code := run("ok", "integrate", "--check", "web-hasnext"); code != ExitFailure {
		t.Fatalf("contract break not detected: %d\n%s", code, h.out.String())
	}

	// Intentional conflict.
	run("ok", "worktree", "add", "api-other", "--repo", "api", "--owns", "src/handler.js")
	runWithFake(t, h2, ws, "claude", []string{"FAKE_SCENARIO=change", "FAKE_EDIT=src/handler.js|page, totalPages };|page, totalPages, nextPage: page + 1 };"},
		"delegate", "--write", "--worktree", "api-other", "--to", "claude", "--yes", "Add nextPage")
	if code := run("ok", "conflicts", "api-hasnext", "api-other"); code != ExitFailure || !strings.Contains(h.out.String(), "overlapping files: src/handler.js") {
		t.Fatalf("conflict not detected: %d\n%s", code, h.out.String())
	}

	// Removal refuses unexported work; export then remove works.
	if code := run("ok", "worktree", "remove", "api-other"); code != ExitBlocked {
		t.Fatalf("unexported removal: %d", code)
	}
	if code := run("ok", "worktree", "export", "api-other", "--out", filepath.Join(t.TempDir(), "o.patch")); code != 0 {
		t.Fatal(h.err.String())
	}
	if code := run("ok", "worktree", "remove", "api-other"); code != 0 {
		t.Fatal(h.err.String())
	}
	// user checkouts never changed
	for _, r := range []string{"api", "web", "legacy-api"} {
		if out, _ := exec.Command("git", "-C", filepath.Join(ws, r), "status", "--porcelain").Output(); len(out) != 0 {
			t.Fatalf("%s checkout modified: %s", r, out)
		}
	}
}

// runWithFake runs fusion with a fake for one persona configured by vars.
func runWithFake(t *testing.T, h *harness, dir, persona string, vars []string, args ...string) int {
	t.Helper()
	h.out.Reset()
	h.err.Reset()
	fake := testutil.FakeAgent(t, persona, vars...)
	if persona == "claude" {
		t.Setenv("FUSION_CLAUDE_BIN", fake)
	} else {
		t.Setenv("FUSION_CODEX_BIN", fake)
	}
	app := &App{Version: "test", Stdout: &h.out, Stderr: &h.err, Env: testutil.Env()}
	root := NewRoot(app)
	root.SetArgs(args)
	wd, _ := os.Getwd()
	_ = os.Chdir(dir)
	defer func() { _ = os.Chdir(wd) }()
	return CodeOf(root.ExecuteContext(context.Background()))
}
