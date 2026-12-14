// Package testutil provides helpers shared by tests: building the fake agent
// binary and generating the synthetic fixture. Never imported by production code.
package testutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

var (
	buildOnce sync.Once
	buildDir  string
	buildErr  error
)

// RepoRoot returns the repository root (directory containing go.mod).
func RepoRoot(t testing.TB) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

// FakeBin builds testdata/fakeagent once per test binary and returns the
// absolute path of the built executable.
func FakeBin(t testing.TB) string {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "fusion-fakebin-")
		if err != nil {
			buildErr = err
			return
		}
		bin := filepath.Join(dir, "fakeagent")
		cmd := exec.Command("go", "build", "-o", bin, "./testdata/fakeagent")
		cmd.Dir = RepoRoot(t)
		if out, err := cmd.CombinedOutput(); err != nil {
			buildErr = &buildError{out: string(out), err: err}
			return
		}
		buildDir = bin
	})
	if buildErr != nil {
		t.Fatalf("build fake agent: %v", buildErr)
	}
	return buildDir
}

// FakeAgent writes an executable wrapper named persona ("claude" or "codex")
// that sets the given FAKE_* variables and execs the fake agent. Production
// code strips unknown env vars from children, so scenario selection must be
// baked into the wrapper. Returns the wrapper's absolute path.
func FakeAgent(t testing.TB, persona string, vars ...string) string {
	t.Helper()
	bin := FakeBin(t)
	dir := t.TempDir()
	script := "#!/bin/sh\nexport FAKE_AGENT=" + persona + "\n"
	for _, kv := range vars {
		script += "export " + shellQuoteKV(kv) + "\n"
	}
	script += "exec '" + bin + "' \"$@\"\n"
	path := filepath.Join(dir, persona)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func shellQuoteKV(kv string) string {
	for i := 0; i < len(kv); i++ {
		if kv[i] == '=' {
			return kv[:i] + "='" + strings.ReplaceAll(kv[i+1:], "'", `'\''`) + "'"
		}
	}
	return kv
}

type buildError struct {
	out string
	err error
}

func (e *buildError) Error() string { return e.err.Error() + ": " + e.out }

// Fixture creates a fresh pagination fixture repository and returns its path.
func Fixture(t testing.TB) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "fx")
	cmd := exec.Command("bash", filepath.Join(RepoRoot(t), "fixtures", "make-pagination-fixture.sh"), dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v: %s", err, out)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

// Env returns a minimal environment for running fakes, plus extra pairs.
func Env(extra ...string) []string {
	env := []string{"HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH"), "TMPDIR=" + os.TempDir()}
	return append(env, extra...)
}
