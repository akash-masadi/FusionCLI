package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"fusion/internal/store"
	"fusion/internal/testutil"
)

var ctx = context.Background()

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

func manager(t *testing.T) Manager {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "f.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return Manager{DB: st.DB(), BaseDir: filepath.Join(t.TempDir(), "worktrees")}
}

func replace(t *testing.T, path, old, repl string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), old) {
		t.Fatalf("%s lacks %q", path, old)
	}
	_ = os.WriteFile(path, []byte(strings.Replace(string(b), old, repl, 1)), 0o644)
}

func TestManifestValidation(t *testing.T) {
	root := multirepo(t)
	ws, err := Load(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	order, _ := ws.Order()
	var names []string
	for _, r := range order {
		names = append(names, r.Name)
	}
	if strings.Index(strings.Join(names, ","), "api") > strings.Index(strings.Join(names, ","), "web") {
		t.Fatalf("dependency order %v", names)
	}
	if _, err := ws.Repo("nope"); !errors.Is(err, ErrUnknownRepo) {
		t.Fatal(err)
	}
	bad := map[string]string{
		"cycle":      "[[repos]]\nname=\"a\"\npath=\"api\"\npolicy=\"write\"\ndepends_on=[\"b\"]\n[[repos]]\nname=\"b\"\npath=\"web\"\npolicy=\"write\"\ndepends_on=[\"a\"]\n",
		"policy":     "[[repos]]\nname=\"a\"\npath=\"api\"\npolicy=\"rw\"\n",
		"dup":        "[[repos]]\nname=\"a\"\npath=\"api\"\npolicy=\"read\"\n[[repos]]\nname=\"a\"\npath=\"web\"\npolicy=\"read\"\n",
		"missing":    "[[repos]]\nname=\"a\"\npath=\"nope\"\npolicy=\"read\"\n",
		"unknowndep": "[[repos]]\nname=\"a\"\npath=\"api\"\npolicy=\"read\"\ndepends_on=[\"zz\"]\n",
		"badname":    "[[repos]]\nname=\"A B\"\npath=\"api\"\npolicy=\"read\"\n",
	}
	for name, body := range bad {
		_ = os.WriteFile(filepath.Join(root, ManifestName), []byte(body), 0o644)
		if _, err := Load(ctx, root); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if d, ok := Find(filepath.Join(root, "api", "src")); !ok || d != root {
		t.Fatalf("Find %q %v", d, ok)
	}
}

func TestWorktreeLifecycleNeverLosesWork(t *testing.T) {
	root := multirepo(t)
	m := manager(t)
	api := filepath.Join(root, "api")
	w, err := m.Add(ctx, api, "feat", "claude", []string{"src/handler.js"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Add(ctx, api, "feat", "", nil); err == nil {
		t.Fatal("duplicate name accepted")
	}
	if _, err := m.Add(ctx, api, "Bad Name", "", nil); err == nil {
		t.Fatal("bad name accepted")
	}
	replace(t, filepath.Join(w.Path, "src/handler.js"), "page, totalPages };", "page, totalPages, hasNext: page < totalPages };")
	_ = os.WriteFile(filepath.Join(w.Path, "src/extra.js"), []byte("export const x = 1;\n"), 0o644) // untracked, not owned
	patch, files, err := m.Patch(ctx, w)
	if err != nil || !strings.Contains(patch, "hasNext") || strings.Join(files, ",") != "src/extra.js,src/handler.js" {
		t.Fatalf("%v %v\n%s", files, err, patch)
	}
	if v := Violations(w, files); strings.Join(v, ",") != "src/extra.js" {
		t.Fatalf("violations %v", v)
	}
	// the user's checkout is untouched
	if out, _ := exec.Command("git", "-C", api, "status", "--porcelain").Output(); len(out) != 0 {
		t.Fatalf("user checkout modified: %s", out)
	}
	if err := m.Remove(ctx, w, false); !errors.Is(err, ErrUnexported) {
		t.Fatalf("removal must refuse unexported work: %v", err)
	}
	p, err := m.Export(ctx, w, filepath.Join(t.TempDir(), "feat.patch"))
	if err != nil {
		t.Fatal(err)
	}
	// the exported patch is reversible: it applies cleanly to the user's checkout
	if out, err := exec.Command("git", "-C", api, "apply", "--check", p).CombinedOutput(); err != nil {
		t.Fatalf("exported patch does not apply: %v %s", err, out)
	}
	w, _ = m.Get(ctx, api, "feat")
	if err := m.Remove(ctx, w, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(w.Path); !os.IsNotExist(err) {
		t.Fatal("worktree dir not removed")
	}
	if out, _ := exec.Command("git", "-C", api, "branch", "--list", "fusion/feat").Output(); len(out) != 0 {
		t.Fatal("fusion branch not removed")
	}
	if ws, _ := m.List(ctx, ""); len(ws) != 0 {
		t.Fatal("record not removed")
	}
}

func TestConflictsAndIntegration(t *testing.T) {
	root := multirepo(t)
	ws, err := Load(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	m := manager(t)
	api, web := filepath.Join(root, "api"), filepath.Join(root, "web")
	a, _ := m.Add(ctx, api, "api-hasnext", "claude", []string{"src/contract.js", "src/handler.js"})
	wb, _ := m.Add(ctx, web, "web-hasnext", "codex", []string{"src/client.js"})
	replace(t, filepath.Join(a.Path, "src/contract.js"), "'totalPages']", "'totalPages', 'hasNext']")
	replace(t, filepath.Join(a.Path, "src/handler.js"), "page, totalPages };", "page, totalPages, hasNext: page < totalPages };")
	replace(t, filepath.Join(wb.Path, "src/client.js"), "'totalPages'];", "'totalPages', 'hasNext'];")
	replace(t, filepath.Join(wb.Path, "src/client.js"), "return resp.page < resp.totalPages;", "return resp.hasNext;")

	// web alone breaks the contract
	rep, err := m.Integrate(ctx, ws, []*Worktree{wb})
	if err != nil || rep.OK {
		t.Fatalf("web-only change should fail the contract: %+v %v", rep, err)
	}
	// both together pass; legacy untouched; nothing merged
	rep, err = m.Integrate(ctx, ws, []*Worktree{a, wb})
	if err != nil || !rep.OK || !rep.ReadOnlyIntact {
		t.Fatalf("%+v %v", rep, err)
	}
	if out, _ := exec.Command("git", "-C", api, "log", "--oneline").Output(); strings.Count(string(out), "\n") != 1 {
		t.Fatalf("integration changed real history: %s", out)
	}
	// intentional conflict on the same line
	c, _ := m.Add(ctx, api, "api-other", "", nil)
	replace(t, filepath.Join(c.Path, "src/handler.js"), "page, totalPages };", "page, totalPages, nextPage: page + 1 };")
	cr, err := m.Conflicts(ctx, a, c)
	if err != nil || !cr.ApplyConflict || strings.Join(cr.OverlappingFiles, ",") != "src/handler.js" {
		t.Fatalf("%+v %v", cr, err)
	}
	// cross-repo worktrees cannot conflict textually
	cr, _ = m.Conflicts(ctx, a, wb)
	if cr.SameRepo || cr.ApplyConflict {
		t.Fatalf("%+v", cr)
	}
	// read-only repos are refused for integration
	legacy := filepath.Join(root, "legacy-api")
	lw, err := m.Add(ctx, legacy, "x", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Integrate(ctx, ws, []*Worktree{lw}); err == nil {
		t.Fatal("read-only repo integrated")
	}
	// no scratch trees left behind
	if out, _ := exec.Command("git", "-C", api, "worktree", "list").Output(); strings.Contains(string(out), ".scratch-") {
		t.Fatalf("scratch worktree leaked: %s", out)
	}
}
