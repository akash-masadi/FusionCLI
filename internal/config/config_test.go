package config

import (
	"os"
	"path/filepath"
	"testing"

	"fusion/internal/policy"
)

func TestLoadDefaultsSaveRoundTrip(t *testing.T) {
	t.Setenv("FUSION_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
	c, err := Load()
	if err != nil || c.Profile != string(policy.SubscriptionOnly) || c.MaxWorkers != 1 {
		t.Fatalf("%+v %v", c, err)
	}
	c.Trust(Project{Root: "/a/b/", Allow: []string{"codex"}})
	c.Trust(Project{Root: "/a/b", Allow: []string{"claude", "codex"}}) // replaces
	if err := Save(c); err != nil {
		t.Fatal(err)
	}
	p, _ := Path()
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("perm %o", fi.Mode().Perm())
	}
	c2, err := Load()
	if err != nil || len(c2.Projects) != 1 || len(c2.Projects[0].Allow) != 2 || c2.Projects[0].TrustedAt == "" {
		t.Fatalf("%+v %v", c2, err)
	}
	if !c2.Untrust("/a/b") || c2.Untrust("/a/b") {
		t.Fatal("untrust")
	}
}

func TestBadProfileRejected(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FUSION_CONFIG_DIR", dir)
	_ = os.WriteFile(filepath.Join(dir, "config.toml"), []byte(`profile = "yolo"`), 0o600)
	if _, err := Load(); err == nil {
		t.Fatal("expected error")
	}
	_ = os.WriteFile(filepath.Join(dir, "config.toml"), []byte(`max_workers = 99`), 0o600)
	c, err := Load()
	if err != nil || c.MaxWorkers != 4 {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestManifestCanOnlyNarrow(t *testing.T) {
	root := t.TempDir()
	c := Default()
	c.Trust(Project{Root: root, Allow: []string{"claude"}})
	_ = os.WriteFile(filepath.Join(root, "fusion.toml"), []byte("allow = [\"claude\", \"codex\"]\ndeny_paths = [\"legacy/**\", \"*.sql\"]\ntest = \"npm test\"\n"), 0o644)
	e, err := Resolve(c, root)
	if err != nil {
		t.Fatal(err)
	}
	if !e.AllowsDestination("claude") || e.AllowsDestination("codex") {
		t.Fatalf("manifest widened trust: %+v", e)
	}
	if len(e.Notes) != 1 {
		t.Fatalf("expected a note about ignored widening: %v", e.Notes)
	}
	for path, want := range map[string]bool{"legacy/a.js": true, "legacy": true, "legacyx/a.js": false, "dump.sql": true, "src/a.sql": false, "src/a.js": false} {
		if got := e.Denied(path); got != want {
			t.Errorf("Denied(%s)=%v", path, got)
		}
	}
	// manifest narrowing
	_ = os.WriteFile(filepath.Join(root, "fusion.toml"), []byte(`allow = ["codex"]`), 0o644)
	e, _ = Resolve(c, root)
	if e.AllowsDestination("claude") {
		t.Fatal("manifest should remove claude")
	}
}

func TestUntrustedProject(t *testing.T) {
	e, err := Resolve(Default(), t.TempDir())
	if err != nil || e.Trusted || e.AllowsDestination("claude") {
		t.Fatalf("%+v %v", e, err)
	}
}

func TestManifestSymlinkRejected(t *testing.T) {
	root := t.TempDir()
	other := filepath.Join(t.TempDir(), "x.toml")
	_ = os.WriteFile(other, []byte(`allow=["claude"]`), 0o644)
	_ = os.Symlink(other, filepath.Join(root, "fusion.toml"))
	if _, err := Resolve(Default(), root); err == nil {
		t.Fatal("symlinked manifest accepted")
	}
}
