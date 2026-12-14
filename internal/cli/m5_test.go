package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fusion/internal/testutil"
)

func TestUsageAfterRuns(t *testing.T) {
	isolate(t)
	fx := testutil.Fixture(t)
	h := &harness{}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "delegate", "--to", "claude", "--read-only", "--yes", "--file", "src/paginate.js", "x"); code != 0 {
		t.Fatal(h.err.String())
	}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "usage"); code != 0 {
		t.Fatal(h.err.String())
	}
	out := h.out.String()
	for _, want := range []string{"claude-code/claude.ai-subscription", "in=110", "not billed per token", "claude five_hour", "25% used", "codex"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "--json", "usage", "--offline")
	var u map[string]any
	if err := json.Unmarshal(h.out.Bytes(), &u); err != nil || u["routes"] == nil {
		t.Fatalf("%v %s", err, h.out.String())
	}
}

func TestOptionalProvidersRegisteredOnlyWhenEnabled(t *testing.T) {
	isolate(t)
	h := &harness{}
	h.run(t, context.Background(), t.TempDir(), testutil.Env(), "ok", "--json", "providers")
	if strings.Contains(h.out.String(), `"id": "agy"`) && strings.Contains(h.out.String(), `"route": "agy/`) {
		t.Fatal("agy registered while disabled")
	}
	// enable agy via user config; default adapters (not the harness fakes) are used here
	_ = os.WriteFile(filepath.Join(os.Getenv("FUSION_CONFIG_DIR"), "config.toml"), []byte("[agy]\nenabled = true\n"), 0o600)
	var out, errb strings.Builder
	app := &App{Version: "t", Stdout: &out, Stderr: &errb, Env: testutil.Env()}
	t.Setenv("FUSION_AGY_BIN", testutil.FakeAgent(t, "agy"))
	root := NewRoot(app)
	root.SetArgs([]string{"providers", "--capabilities"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "route=agy/google-account-subscription") || !strings.Contains(out.String(), "billing bound") {
		t.Fatal(out.String())
	}
	// metered base_url must be https (or loopback)
	_ = os.WriteFile(filepath.Join(os.Getenv("FUSION_CONFIG_DIR"), "config.toml"), []byte("[deepseek]\nbase_url = \"http://evil.example\"\n"), 0o600)
	if code := h.run(t, context.Background(), t.TempDir(), testutil.Env(), "ok", "providers"); code != ExitUsage {
		t.Fatalf("insecure base_url accepted: %d", code)
	}
}
