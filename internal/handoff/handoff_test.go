package handoff

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fusion/internal/checkpoint"
	"fusion/internal/findings"
	"fusion/internal/testutil"
)

var ctx = context.Background()

func fixed(t *testing.T) string {
	t.Helper()
	root := testutil.Fixture(t)
	p := filepath.Join(root, "src/paginate.js")
	b, _ := os.ReadFile(p)
	_ = os.WriteFile(p, []byte(strings.Replace(string(b), "page * pageSize", "(page - 1) * pageSize", 1)), 0o644)
	return root
}

func build(t *testing.T, root string, o checkpoint.Options, mutate func()) (string, Plan) {
	t.Helper()
	cp, err := checkpoint.Capture(ctx, root, o)
	if err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate()
	}
	d, err := checkpoint.Reconcile(ctx, cp)
	if err != nil {
		t.Fatal(err)
	}
	pkt, pl, err := Build(ctx, Input{Checkpoint: cp, Drift: d, To: "codex", TestCommand: "npm test",
		Findings: &findings.Result{Findings: []findings.Finding{{Severity: "high", File: "src/paginate.js", Symbol: "paginate", Fix: "use (page - 1)"}}}})
	if err != nil {
		t.Fatal(err)
	}
	return Prompt(pkt, "codex"), pl
}

func TestCleanHandoffSaysDoNotRepeatAndRunTest(t *testing.T) {
	root := fixed(t)
	prompt, pl := build(t, root, checkpoint.Options{Lead: "claude", Owns: []string{"src/paginate.js"}, NextAction: "run node --test once", Note: "fixed offset"}, nil)
	if !pl.Clean || len(pl.Applied) != 1 || pl.NextAction != "run node --test once" || pl.TestState != "no test has been run on the current content" {
		t.Fatalf("%+v", pl)
	}
	if len(pl.DoNotModify) != 3 { // docs/notes.md, scratch.txt, src/env-link
		t.Fatalf("do-not-modify %v", pl.DoNotModify)
	}
	for _, want := range []string{"do NOT re-apply", "UNRELATED USER CHANGE", "docs/notes.md", "NEXT ACTION: run node --test once",
		"+  const start = (page - 1) * pageSize;", "unverified claim", "OPEN FINDING", "not a transcript"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "FUSION-CANARY") || strings.Contains(prompt, "PRIVATE KEY") || strings.Contains(prompt, "user is still editing") {
		t.Fatal("secret or unrelated user content leaked into the handoff")
	}
}

func TestVerifiedPassingTestIsNotRerun(t *testing.T) {
	root := fixed(t)
	exit := 0
	_, pl := build(t, root, checkpoint.Options{Owns: []string{"src/paginate.js"}, VerifiedTest: "node --test", VerifiedExit: &exit}, nil)
	if !strings.Contains(pl.TestState, "passed on exactly the current content") || !strings.Contains(pl.NextAction, "no re-run needed") {
		t.Fatalf("%+v", pl)
	}
}

func TestDriftInvalidatesTestAndBlocksBlindContinuation(t *testing.T) {
	root := fixed(t)
	exit := 0
	_, pl := build(t, root, checkpoint.Options{Owns: []string{"src/paginate.js"}, VerifiedTest: "node --test", VerifiedExit: &exit, NextAction: "ship it"}, func() {
		p := filepath.Join(root, "src/paginate.js")
		b, _ := os.ReadFile(p)
		_ = os.WriteFile(p, append(b, []byte("// later edit\n")...), 0o644)
	})
	if pl.Clean || !strings.Contains(pl.TestState, "stale") || !strings.Contains(pl.NextAction, "Inspect the drift") || len(pl.Warnings) == 0 {
		t.Fatalf("%+v", pl)
	}
}

func TestRevertedEditIsFlagged(t *testing.T) {
	root := fixed(t)
	_, pl := build(t, root, checkpoint.Options{Owns: []string{"src/paginate.js"}}, func() {
		p := filepath.Join(root, "src/paginate.js")
		b, _ := os.ReadFile(p)
		_ = os.WriteFile(p, []byte(strings.Replace(string(b), "(page - 1) * pageSize", "page * pageSize", 1)), 0o644)
	})
	if pl.Clean || !strings.Contains(strings.Join(pl.Warnings, " "), "may have been undone") {
		t.Fatalf("%+v", pl)
	}
}

func TestNoOwnsWarnsAndUsesManifestTest(t *testing.T) {
	root := fixed(t)
	_, pl := build(t, root, checkpoint.Options{}, nil)
	if len(pl.Warnings) == 0 || !strings.Contains(pl.NextAction, "npm test") || len(pl.DoNotModify) != 0 {
		t.Fatalf("%+v", pl)
	}
}
