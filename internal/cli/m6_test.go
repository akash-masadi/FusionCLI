package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fusion/internal/testutil"
)

func TestDataExportAndDelete(t *testing.T) {
	isolate(t)
	fx := testutil.Fixture(t)
	h := &harness{}
	for i := 0; i < 2; i++ {
		obj := []string{"first", "second"}[i]
		if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "delegate", "--to", "claude", "--read-only", "--yes", "--file", "src/paginate.js", obj); code != 0 {
			t.Fatal(h.err.String())
		}
	}
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "checkpoint")
	out := filepath.Join(t.TempDir(), "export.json")
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "data", "export", "--out", out); code != 0 {
		t.Fatal(h.err.String())
	}
	fi, _ := os.Stat(out)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("export perm %o", fi.Mode().Perm())
	}
	var data map[string]any
	b, _ := os.ReadFile(out)
	if err := json.Unmarshal(b, &data); err != nil {
		t.Fatal(err)
	}
	if len(data["tasks"].([]any)) != 2 || len(data["checkpoints"].([]any)) != 1 || len(data["task_events"].([]any)) < 6 {
		t.Fatalf("export: tasks=%d checkpoints=%d", len(data["tasks"].([]any)), len(data["checkpoints"].([]any)))
	}
	if strings.Contains(string(b), "FUSION-CANARY") {
		t.Fatal("canary in export")
	}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "data", "delete", "--all"); code != ExitUsage {
		t.Fatalf("--all without --yes: %d", code)
	}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "data", "delete"); code != ExitUsage {
		t.Fatalf("no selector: %d", code)
	}
	if code := h.run(t, context.Background(), fx, testutil.Env(), "ok", "data", "delete", "--older-than", "bogus"); code != ExitUsage {
		t.Fatalf("bad duration: %d", code)
	}
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "data", "delete", "--older-than", "30d")
	if !strings.Contains(h.out.String(), "deleted 0 task(s)") {
		t.Fatal(h.out.String())
	}
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "data", "delete", "--all", "--yes")
	if !strings.Contains(h.out.String(), "deleted 2 task(s)") || !strings.Contains(h.out.String(), "1 checkpoint(s)") {
		t.Fatal(h.out.String())
	}
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "tasks")
	if !strings.Contains(h.out.String(), "no tasks") {
		t.Fatal(h.out.String())
	}
}

func TestTasksWatchRedrawsOnlyOnChange(t *testing.T) {
	isolate(t)
	fx := testutil.Fixture(t)
	h := &harness{}
	h.run(t, context.Background(), fx, testutil.Env(), "ok", "delegate", "--to", "claude", "--read-only", "--yes", "--file", "src/paginate.js", "x")
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	h.run(t, ctx, fx, testutil.Env(), "ok", "tasks", "--watch", "--interval", "200ms")
	out := h.out.String()
	if strings.Count(out, "OBJECTIVE / REASON") != 1 || strings.Contains(out, "\x1b[2J") {
		t.Fatalf("expected exactly one frame and no screen clearing off-TTY:\n%q", out)
	}
}
