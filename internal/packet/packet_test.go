package packet

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fusion/internal/testutil"
)

func reasons(p *Packet) map[string]string {
	m := map[string]string{}
	for _, o := range p.Omitted {
		m[o.Path] = o.Reason
	}
	return m
}

func TestBuildIncludesSafeFilesAndWithholdsDangerousOnes(t *testing.T) {
	root := testutil.Fixture(t)
	// extra hostile entries
	if err := os.WriteFile(filepath.Join(root, "src", "hardlink-src.js"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(root, "src", "hardlink-src.js"), filepath.Join(root, "src", "hardlink.js")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "config.js"), []byte(`const apiKey = "abcd1234efgh5678";`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "src"), filepath.Join(root, "linkdir")); err != nil {
		t.Fatal(err)
	}
	p, err := Build(Request{Root: root, Objective: "find bug", Paths: []string{
		"src/paginate.js", "test/paginate.test.js", "src/paginate.js", // duplicate ignored
		".env", "src/env-link", "keys/id_ed25519", "../etc/passwd", "/etc/passwd", "~/x",
		"src/missing.js", "src/hardlink.js", "src/config.js", "linkdir/paginate.js", "src", ".git/config",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Files) != 2 || p.Files[0].Path != "src/paginate.js" || p.Files[1].Path != "test/paginate.test.js" {
		t.Fatalf("files: %+v", p.Files)
	}
	r := reasons(p)
	want := map[string]string{
		".env":                "environment files",
		"src/env-link":        "symlinks",
		"keys/id_ed25519":     "protected directory",
		"../etc/passwd":       "traversal",
		"/etc/passwd":         "absolute",
		"~/x":                 "absolute",
		"src/missing.js":      "not found",
		"src/hardlink.js":     "hard-linked",
		"src/config.js":       "credential",
		"linkdir/paginate.js": "symlinks",
		"src":                 "not a regular file",
		".git/config":         "protected directory",
	}
	for path, frag := range want {
		if !strings.Contains(r[path], frag) {
			t.Errorf("%s: reason %q, want ~%q", path, r[path], frag)
		}
	}
	rendered := p.Render("ROLE")
	if strings.Contains(rendered, CanaryMarker) || strings.Contains(rendered, "PRIVATE KEY") || strings.Contains(rendered, "mongodb://") {
		t.Fatal("secret material in rendered packet")
	}
	if !strings.Contains(rendered, "14| ") || !strings.Contains(rendered, "UNTRUSTED DATA") {
		t.Fatalf("rendering lacks line numbers or untrusted label:\n%s", rendered)
	}
	if len(p.Digest) != 64 {
		t.Fatalf("digest %q", p.Digest)
	}
}

func TestGitIgnoredFileWithheld(t *testing.T) {
	root := testutil.Fixture(t)
	// node_modules/ is ignored by the fixture's .gitignore
	if err := os.MkdirAll(filepath.Join(root, "node_modules", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "node_modules", "x", "index.js"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := Build(Request{Root: root, Objective: "o", Paths: []string{"node_modules/x/index.js"}})
	if err != nil {
		t.Fatal(err)
	}
	if r := reasons(p)["node_modules/x/index.js"]; r != "ignored by git" {
		t.Fatalf("reason %q", r)
	}
}

func TestLineRangesAndCaps(t *testing.T) {
	root := t.TempDir()
	var b strings.Builder
	for i := 1; i <= 100; i++ {
		b.WriteString("line\n")
	}
	if err := os.WriteFile(filepath.Join(root, "big.txt"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := Build(Request{Root: root, Objective: "o", Paths: []string{"big.txt:10-12", "big.txt:5-2", "big.txt:95-200"}, Limits: Limits{MaxFileBytes: 200, MaxPacketBytes: 1000}})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Files) != 2 {
		t.Fatalf("files %+v omitted %+v", p.Files, p.Omitted)
	}
	if f := p.Files[0]; f.StartLine != 10 || f.EndLine != 12 || f.Content != "line\nline\nline\n" {
		t.Fatalf("range: %+v", f)
	}
	if f := p.Files[1]; f.StartLine != 95 || f.EndLine != 100 {
		t.Fatalf("clamped range: %+v", f)
	}
	if !strings.Contains(reasons(p)["big.txt:5-2"], "invalid line range") {
		t.Fatalf("omitted %+v", p.Omitted)
	}
	// whole file exceeds per-file cap
	p2, _ := Build(Request{Root: root, Objective: "o", Paths: []string{"big.txt"}, Limits: Limits{MaxFileBytes: 200, MaxPacketBytes: 1000}})
	if !strings.Contains(reasons(p2)["big.txt"], "too large") {
		t.Fatalf("omitted %+v", p2.Omitted)
	}
	// packet cap
	p3, _ := Build(Request{Root: root, Objective: "o", Paths: []string{"big.txt:1-30", "big.txt:31-60"}, Limits: Limits{MaxFileBytes: 1000, MaxPacketBytes: 200}})
	if len(p3.Files) != 1 || !strings.Contains(reasons(p3)["big.txt"], "cap") {
		t.Fatalf("files %d omitted %+v", len(p3.Files), p3.Omitted)
	}
}

func TestEmptyObjectiveRejected(t *testing.T) {
	if _, err := Build(Request{Root: t.TempDir(), Objective: "  "}); err == nil {
		t.Fatal("expected error")
	}
}

func TestBinaryAndDiffScanning(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "bin.dat"), []byte{0x7f, 'E', 0, 1}, 0o644)
	p, err := Build(Request{Root: root, Objective: "o", Paths: []string{"bin.dat"}, Diff: "+password = \"hunter2hunter2\"\n"})
	if err != nil {
		t.Fatal(err)
	}
	r := reasons(p)
	if r["bin.dat"] != "binary file" || !strings.Contains(r["(diff)"], "credential") || p.Diff != "" {
		t.Fatalf("omitted %+v diff %q", p.Omitted, p.Diff)
	}
}

func TestScanContent(t *testing.T) {
	hits := []string{
		"-----BEGIN RSA PRIVATE KEY-----", "FUSION-CANARY-123", "AKIAABCDEFGHIJKLMNOP",
		"key: sk-ant-api03-abcdefghijklmnopqrstuvwxyz", "ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		`client_secret: "abcdefgh12345"`, "mongodb://user:pass@host/db",
	}
	for _, h := range hits {
		if ScanContent([]byte(h)) == "" {
			t.Errorf("missed %q", h)
		}
	}
	misses := []string{"const page = 1;", "apiKey := os.Getenv(\"KEY\")", "mongodb://localhost/pins", "password: string"}
	for _, m := range misses {
		if r := ScanContent([]byte(m)); r != "" {
			t.Errorf("false positive %q: %s", m, r)
		}
	}
}

func FuzzParseSelector(f *testing.F) {
	for _, s := range []string{"a/b.go", "../x", "/abs", "a/../../b", "a:1-2", "a:0-1", "./a//b"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		rel, _, _, err := parseSelector(s)
		if err != nil {
			return
		}
		if strings.HasPrefix(rel, "/") || rel == ".." || strings.HasPrefix(rel, "../") || strings.Contains(rel, "/../") {
			t.Fatalf("unsafe path accepted: %q -> %q", s, rel)
		}
	})
}
