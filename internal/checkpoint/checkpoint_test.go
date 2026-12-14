package checkpoint

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"fusion/internal/store"
	"fusion/internal/testutil"
)

var ctx = context.Background()

func edit(t *testing.T, root, rel, from, to string) {
	t.Helper()
	p := filepath.Join(root, rel)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), from, to, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCaptureRecordsHashesNotContents(t *testing.T) {
	root := testutil.Fixture(t)
	_ = os.WriteFile(filepath.Join(root, "server.pem"), []byte("-----BEGIN PRIVATE KEY-----\nFUSION-CANARY\n"), 0o600)
	edit(t, root, "src/paginate.js", "page * pageSize", "(page - 1) * pageSize")
	exit := 0
	cp, err := Capture(ctx, root, Options{Owns: []string{"src/paginate.js"}, NextAction: "run tests", VerifiedTest: "node --test", VerifiedExit: &exit})
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]Entry{}
	for _, e := range cp.Entries {
		paths[e.Path] = e
	}
	if paths["src/paginate.js"].SHA256 == "" || paths["docs/notes.md"].Code != " M" || paths["scratch.txt"].Code != "??" {
		t.Fatalf("%+v", cp.Entries)
	}
	if pem := paths["server.pem"]; !pem.Sensitive || pem.SHA256 != "" {
		t.Fatalf("sensitive file was hashed/read: %+v", pem)
	}
	if _, ok := paths[".env"]; ok {
		t.Fatal("ignored file recorded")
	}
	if cp.IgnoredCount < 1 || cp.Head == "" || cp.Branch != "main" || cp.VerifiedExit != 0 {
		t.Fatalf("%+v", cp)
	}
	// round trip through the store
	st, err := store.Open(filepath.Join(t.TempDir(), "f.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cs := Store{DB: st.DB()}
	if err := cs.Save(ctx, cp); err != nil {
		t.Fatal(err)
	}
	got, err := cs.Latest(ctx, root, "")
	if err != nil || got.ID != cp.ID || len(got.Entries) != len(cp.Entries) || got.Owns[0] != "src/paginate.js" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := cs.Latest(ctx, "/nope", ""); err != ErrNone {
		t.Fatal(err)
	}
}

func TestReconcileDetectsEveryKindOfDrift(t *testing.T) {
	root := testutil.Fixture(t)
	edit(t, root, "src/paginate.js", "page * pageSize", "(page - 1) * pageSize")
	cp, err := Capture(ctx, root, Options{Owns: []string{"src/paginate.js"}})
	if err != nil {
		t.Fatal(err)
	}
	d, _ := Reconcile(ctx, cp)
	if !d.None() || len(d.Unchanged) != len(cp.Entries) {
		t.Fatalf("fresh checkpoint should have no drift: %+v", d)
	}
	edit(t, root, "src/paginate.js", "(page - 1)", "(page-1)") // changed
	_ = os.WriteFile(filepath.Join(root, "new.txt"), []byte("x"), 0o644)
	_ = exec.Command("git", "-C", root, "checkout", "--", "docs/notes.md").Run() // reverted
	d, _ = Reconcile(ctx, cp)
	if d.None() || strings.Join(d.Changed, ",") != "src/paginate.js" || strings.Join(d.New, ",") != "new.txt" || strings.Join(d.Reverted, ",") != "docs/notes.md" {
		t.Fatalf("%+v", d)
	}
	// HEAD moves
	cmd := exec.Command("git", "-C", root, "commit", "-q", "--allow-empty", "-m", "x")
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.invalid", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.invalid")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if d, _ = Reconcile(ctx, cp); !d.HeadChanged {
		t.Fatal("head change not detected")
	}
}

func TestCaptureRejectsOutsidePaths(t *testing.T) {
	root := testutil.Fixture(t)
	if _, err := Capture(ctx, root, Options{Owns: []string{"../x"}}); err == nil {
		t.Fatal("expected error")
	}
	if _, err := Capture(ctx, t.TempDir(), Options{}); err != ErrNotRepo {
		t.Fatalf("got %v", err)
	}
}
