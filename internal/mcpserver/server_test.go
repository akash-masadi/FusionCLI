package mcpserver

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"fusion/internal/config"
	"fusion/internal/controller"
	"fusion/internal/policy"
	"fusion/internal/provider/claude"
	"fusion/internal/provider/codex"
	"fusion/internal/store"
	"fusion/internal/testutil"
)

type rig struct {
	cs  *mcp.ClientSession
	svc *controller.Service
	fx  string
	cfg *config.Config
}

func newRig(t *testing.T, lead, codexScenario string, depth int, trusted []string) *rig {
	t.Helper()
	fx := testutil.Fixture(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "fusion.db"))
	if err != nil {
		t.Fatal(err)
	}
	cx := codex.New("test")
	cx.BinOverride = testutil.FakeAgent(t, "codex", "FAKE_SCENARIO="+codexScenario)
	ctl := controller.New(testutil.Env(), policy.SubscriptionOnly, &claude.Agent{BinOverride: testutil.FakeAgent(t, "claude")}, cx)
	svc, _, err := controller.NewService(ctl, st, 1)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	if trusted != nil {
		cfg.Trust(config.Project{Root: fx, Allow: trusted})
	}
	r := &rig{svc: svc, fx: fx, cfg: &cfg}
	srv := New(svc, Options{Lead: lead, Root: fx, Version: "test", Depth: depth, LoadConfig: func() (config.Config, error) { return *r.cfg, nil }})
	st1, st2 := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = srv.Run(ctx, st1) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-lead", Version: "0"}, nil)
	cs, err := client.Connect(context.Background(), st2, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.cs = cs
	t.Cleanup(func() { _ = cs.Close(); cancel(); svc.Shutdown(5 * time.Second); _ = st.Close() })
	return r
}

func (r *rig) call(t *testing.T, name string, args map[string]any) (map[string]any, bool) {
	t.Helper()
	res, err := r.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	var m map[string]any
	if json.Unmarshal([]byte(text), &m) != nil {
		m = map[string]any{"text": text}
	}
	return m, res.IsError
}

func TestToolsListed(t *testing.T) {
	r := newRig(t, "claude", "ok", 0, []string{"codex"})
	res, err := r.cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
	}
	if strings.Join(names, ",") != "fusion_cancel,fusion_checkpoint,fusion_delegate,fusion_status,fusion_tasks" {
		t.Fatalf("tools %v", names)
	}
}

func TestDelegateClaudeToCodex(t *testing.T) {
	r := newRig(t, "claude", "ok", 0, []string{"codex"})
	m, isErr := r.call(t, "fusion_delegate", map[string]any{"to": "codex", "objective": "Find the failing boundary",
		"files": []string{"src/paginate.js", "test/paginate.test.js", ".env"}, "wait_seconds": 30})
	if isErr || m["state"] != "completed" {
		t.Fatalf("%v", m)
	}
	res := m["result"].(map[string]any)
	f := res["findings"].([]any)[0].(map[string]any)
	if f["file"] != "src/paginate.js" || f["verified_reference"] != true {
		t.Fatalf("%v", f)
	}
	withheld, _ := json.Marshal(m["packet"].(map[string]any)["withheld"])
	if !strings.Contains(string(withheld), ".env") {
		t.Fatalf("withheld %s", withheld)
	}
	if !strings.Contains(m["guidance"].(string), "untrusted") {
		t.Fatal("missing untrusted guidance")
	}
	// tasks lists it; status returns the same
	id := m["task_id"].(string)
	st, _ := r.call(t, "fusion_status", map[string]any{"task_id": id})
	if st["state"] != "completed" {
		t.Fatalf("%v", st)
	}
	ls, _ := r.call(t, "fusion_tasks", map[string]any{})
	if !strings.Contains(mustJSON(ls), id) {
		t.Fatal("task not listed")
	}
}

func TestUntrustedProjectBlocked(t *testing.T) {
	r := newRig(t, "claude", "ok", 0, nil)
	m, isErr := r.call(t, "fusion_delegate", map[string]any{"to": "codex", "objective": "x", "files": []string{"src/paginate.js"}})
	if !isErr || !strings.Contains(m["text"].(string), "fusion trust") {
		t.Fatalf("%v", m)
	}
}

func TestDestinationNotAllowed(t *testing.T) {
	r := newRig(t, "codex", "ok", 0, []string{"codex"})
	m, isErr := r.call(t, "fusion_delegate", map[string]any{"to": "claude", "objective": "x", "files": []string{"src/paginate.js"}})
	if !isErr || !strings.Contains(m["text"].(string), "not allowed") {
		t.Fatalf("%v", m)
	}
}

func TestSelfDelegationAndRecursionRefused(t *testing.T) {
	r := newRig(t, "claude", "ok", 0, []string{"claude", "codex"})
	if m, isErr := r.call(t, "fusion_delegate", map[string]any{"to": "claude", "objective": "x", "files": []string{"src/paginate.js"}}); !isErr || !strings.Contains(m["text"].(string), "itself") {
		t.Fatalf("%v", m)
	}
	deep := newRig(t, "claude", "ok", 1, []string{"codex"})
	if m, isErr := deep.call(t, "fusion_delegate", map[string]any{"to": "codex", "objective": "x", "files": []string{"src/paginate.js"}}); !isErr || !strings.Contains(m["text"].(string), "recursive") {
		t.Fatalf("%v", m)
	}
}

func TestSlowTaskReturnsHandleThenCancel(t *testing.T) {
	r := newRig(t, "claude", "hang", 0, []string{"codex"})
	start := time.Now()
	m, isErr := r.call(t, "fusion_delegate", map[string]any{"to": "codex", "objective": "x", "files": []string{"src/paginate.js"}, "wait_seconds": 1})
	if isErr || (m["state"] != "running" && m["state"] != "queued") || time.Since(start) > 10*time.Second {
		t.Fatalf("%v after %s", m, time.Since(start))
	}
	id := m["task_id"].(string)
	if !strings.Contains(m["next"].(string), "fusion_status") {
		t.Fatalf("%v", m)
	}
	c, _ := r.call(t, "fusion_cancel", map[string]any{"task_id": id})
	if c["state"] != "cancelled" {
		t.Fatalf("%v", c)
	}
}

func TestStatusIsProjectBound(t *testing.T) {
	r := newRig(t, "claude", "ok", 0, []string{"codex"})
	m, _ := r.call(t, "fusion_delegate", map[string]any{"to": "codex", "objective": "x", "files": []string{"src/paginate.js"}})
	id := m["task_id"].(string)
	other := newRig(t, "claude", "ok", 0, []string{"codex"})
	// different project root, same store is not shared here, but also verify unknown ids
	if res, isErr := other.call(t, "fusion_status", map[string]any{"task_id": id}); !isErr || !strings.Contains(res["text"].(string), "unknown task") {
		t.Fatalf("%v", res)
	}
}

func TestTrustChangeTakesEffectWithoutRestart(t *testing.T) {
	r := newRig(t, "claude", "ok", 0, nil)
	if _, isErr := r.call(t, "fusion_delegate", map[string]any{"to": "codex", "objective": "x", "files": []string{"src/paginate.js"}}); !isErr {
		t.Fatal("expected block")
	}
	r.cfg.Trust(config.Project{Root: r.fx, Allow: []string{"codex"}})
	if m, isErr := r.call(t, "fusion_delegate", map[string]any{"to": "codex", "objective": "x", "files": []string{"src/paginate.js"}}); isErr || m["state"] != "completed" {
		t.Fatalf("%v", m)
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestCheckpointTool(t *testing.T) {
	r := newRig(t, "claude", "ok", 0, []string{"codex"})
	m, isErr := r.call(t, "fusion_checkpoint", map[string]any{"owns": []string{"src/paginate.js"}, "next_action": "run node --test", "note": "fixed"})
	if isErr || !strings.HasPrefix(m["checkpoint_id"].(string), "cp-") || !strings.Contains(mustJSON(m["changed"]), "docs/notes.md") {
		t.Fatalf("%v", m)
	}
	deep := newRig(t, "claude", "ok", 1, []string{"codex"})
	if m, isErr := deep.call(t, "fusion_checkpoint", map[string]any{"owns": []string{"x"}}); !isErr || !strings.Contains(m["text"].(string), "worker") {
		t.Fatalf("%v", m)
	}
}
