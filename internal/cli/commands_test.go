package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tomlpkg "github.com/BurntSushi/toml"

	"fusion/internal/testutil"
)

func TestTrustListRemove(t *testing.T) {
	isolate(t)
	fx := t.TempDir()
	h := &harness{}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "trust", "--allow", "codex,claude"); code != 0 {
		t.Fatalf("exit %d %s", code, h.err.String())
	}
	if !strings.Contains(h.out.String(), "recorded Claude plan: pro") {
		t.Fatal(h.out.String())
	}
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "--json", "trust", "--list")
	var ps []map[string]any
	if err := json.Unmarshal(h.out.Bytes(), &ps); err != nil || len(ps) != 1 {
		t.Fatalf("%v %s", err, h.out.String())
	}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "trust", "--allow", "gemini"); code != ExitUsage {
		t.Fatalf("unknown agent accepted: %d", code)
	}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "trust"); code != ExitUsage {
		t.Fatalf("missing --allow accepted: %d", code)
	}
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "trust", "--remove")
	if !strings.Contains(h.out.String(), "revoked") {
		t.Fatal(h.out.String())
	}
}

func TestTrustRefusedInsideWorker(t *testing.T) {
	isolate(t)
	t.Setenv("FUSION_DEPTH", "1")
	h := &harness{}
	if code := h.run(t, context.Background(), t.TempDir(), testutil.Env(), "ok", "trust", "--allow", "codex"); code != ExitBlocked {
		t.Fatalf("exit %d", code)
	}
}

func TestSetupWriteIsIdempotentAndPreservesOtherEntries(t *testing.T) {
	isolate(t)
	fx := t.TempDir()
	_ = os.WriteFile(filepath.Join(fx, ".mcp.json"), []byte(`{"mcpServers":{"other":{"command":"x"}},"keep":true}`), 0o644)
	_ = os.MkdirAll(filepath.Join(fx, ".codex"), 0o755)
	_ = os.WriteFile(filepath.Join(fx, ".codex", "config.toml"), []byte("model = \"x\"\n"), 0o644)
	h := &harness{}
	for i := 0; i < 2; i++ {
		if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "setup", "--write"); code != 0 {
			t.Fatalf("exit %d %s", code, h.err.String())
		}
	}
	mcpJSON, _ := os.ReadFile(filepath.Join(fx, ".mcp.json"))
	var m map[string]any
	_ = json.Unmarshal(mcpJSON, &m)
	servers := m["mcpServers"].(map[string]any)
	if servers["other"] == nil || servers["fusion"] == nil || m["keep"] != true {
		t.Fatalf("%s", mcpJSON)
	}
	toml, _ := os.ReadFile(filepath.Join(fx, ".codex", "config.toml"))
	var parsed map[string]any
	if _, err := tomlpkg.Decode(string(toml), &parsed); err != nil {
		t.Fatalf("written codex config is not valid TOML: %v\n%s", err, toml)
	}
	fusionSrv := parsed["mcp_servers"].(map[string]any)["fusion"].(map[string]any)
	tools := fusionSrv["tools"].(map[string]any)
	if _, ok := tools["fusion_delegate"]; ok {
		t.Fatal("fusion_delegate must keep Codex's native approval prompt")
	}
	if tools["fusion_status"].(map[string]any)["approval_mode"] != "approve" {
		t.Fatal("read-only tools should be pre-approved")
	}
	if strings.Count(string(toml), "[mcp_servers.fusion]") != 1 || !strings.Contains(string(toml), `model = "x"`) || !strings.Contains(string(toml), "tool_timeout_sec = 120") {
		t.Fatalf("%s", toml)
	}
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "setup", "--remove")
	mcpJSON, _ = os.ReadFile(filepath.Join(fx, ".mcp.json"))
	toml, _ = os.ReadFile(filepath.Join(fx, ".codex", "config.toml"))
	if strings.Contains(string(mcpJSON), "fusion") || !strings.Contains(string(mcpJSON), "other") || strings.Contains(string(toml), "fusion") || !strings.Contains(string(toml), `model = "x"`) {
		t.Fatalf("remove: %s / %s", mcpJSON, toml)
	}
}

func TestSetupRefusesForeignFusionBlockAndBadJSON(t *testing.T) {
	isolate(t)
	fx := t.TempDir()
	_ = os.MkdirAll(filepath.Join(fx, ".codex"), 0o755)
	_ = os.WriteFile(filepath.Join(fx, ".codex", "config.toml"), []byte("[mcp_servers.fusion]\ncommand=\"/other\"\n"), 0o644)
	h := &harness{}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "setup", "--write"); code == 0 {
		t.Fatal("should refuse to clobber a user-defined fusion block")
	}
	fx2 := t.TempDir()
	_ = os.WriteFile(filepath.Join(fx2, ".mcp.json"), []byte(`{bad`), 0o644)
	if code := h.run(t, context.Background(), fx2, testutil.Env(), "ok", "setup", "--write"); code == 0 {
		t.Fatal("should refuse invalid JSON")
	}
}

func TestSetupPrintWritesNothing(t *testing.T) {
	isolate(t)
	fx := t.TempDir()
	h := &harness{}
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "setup")
	if _, err := os.Stat(filepath.Join(fx, ".mcp.json")); err == nil {
		t.Fatal("print mode wrote a file")
	}
	if !strings.Contains(h.out.String(), "mcp_servers.fusion") {
		t.Fatal(h.out.String())
	}
}

func TestTasksShowAndCancel(t *testing.T) {
	isolate(t)
	fx := testutil.Fixture(t)
	h := &harness{}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "delegate", "--to", "codex", "--read-only", "--yes", "--file", "src/paginate.js", "find it"); code != 0 {
		t.Fatalf("exit %d %s", code, h.err.String())
	}
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "--json", "tasks")
	var ts []map[string]any
	if err := json.Unmarshal(h.out.Bytes(), &ts); err != nil || len(ts) != 1 || ts[0]["state"] != "completed" {
		t.Fatalf("%v %s", err, h.out.String())
	}
	id := ts[0]["id"].(string)
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "tasks", "show", id)
	for _, want := range []string{"state=completed", "queued", "running", "completed", "src/paginate.js", "receipt:", "provider session: thr-fake-1"} {
		if !strings.Contains(h.out.String(), want) {
			t.Fatalf("missing %q:\n%s", want, h.out.String())
		}
	}
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "cancel", id)
	if !strings.Contains(h.out.String(), "completed") {
		t.Fatalf("cancel of a finished task should report its state: %s", h.out.String())
	}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "cancel", "t-nope"); code != ExitUsage {
		t.Fatalf("exit %d", code)
	}
	// other projects don't see it without --all
	other := t.TempDir()
	h.run(t, context.Background(), other, testutil.Env(), "ok", "tasks")
	if !strings.Contains(h.out.String(), "no tasks") {
		t.Fatal(h.out.String())
	}
	h.run(t, context.Background(), other, testutil.Env(), "ok", "tasks", "--all")
	if !strings.Contains(h.out.String(), id) {
		t.Fatal(h.out.String())
	}
}

func TestProvidersCapabilities(t *testing.T) {
	isolate(t)
	h := &harness{}
	if code := h.run(t, context.Background(), t.TempDir(), testutil.Env(), "ok", "providers", "--capabilities"); code != 0 {
		t.Fatal(h.err.String())
	}
	for _, want := range []string{"claude", "codex", "verified", "documented", "descoped", "gemini-cli"} {
		if !strings.Contains(h.out.String(), want) {
			t.Fatalf("missing %q:\n%s", want, h.out.String())
		}
	}
}

func TestPlanDryRun(t *testing.T) {
	isolate(t)
	fx := testutil.Fixture(t)
	h := &harness{}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "plan", "--dry-run", "--from", "claude", "--file", "src/paginate.js", "Review the pagination bug"); code != 0 {
		t.Fatalf("exit %d %s %s", code, h.out.String(), h.err.String())
	}
	out := h.out.String()
	for _, want := range []string{"claude → codex", "only eligible destination", "src/paginate.js", "inference: none"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	// ambiguous without --from/--to
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "plan", "--dry-run", "x"); code != ExitBlocked || !strings.Contains(h.out.String(), "pass --to") {
		t.Fatalf("exit %d %s", code, h.out.String())
	}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "plan", "x"); code != ExitUsage {
		t.Fatalf("plan without --dry-run: %d", code)
	}
	if _, err := os.Stat(h.rec); err == nil {
		t.Fatal("plan ran a worker")
	}
}

func TestManifestDenyAndDestination(t *testing.T) {
	isolate(t)
	fx := testutil.Fixture(t)
	_ = os.WriteFile(filepath.Join(fx, "fusion.toml"), []byte("allow = [\"claude\"]\ndeny_paths = [\"test/**\"]\n"), 0o644)
	h := &harness{}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "delegate", "--to", "codex", "--read-only", "--yes", "--file", "src/paginate.js", "x"); code != ExitBlocked {
		t.Fatalf("manifest destination restriction ignored: %d", code)
	}
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "delegate", "--to", "claude", "--read-only", "--preview", "--file", "src/paginate.js", "--file", "test/paginate.test.js", "x")
	if !strings.Contains(h.err.String(), "denied by project policy") {
		t.Fatal(h.err.String())
	}
}
