package proc

import (
	"errors"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

func sh(t *testing.T, script string) *Process {
	t.Helper()
	p, err := Start(Spec{Path: "/bin/sh", Args: []string{"-c", script}, Env: []string{"PATH=/usr/bin:/bin"}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func collect(ch <-chan Line) (lines []string, errs []error) {
	for l := range ch {
		if l.Err != nil {
			errs = append(errs, l.Err)
			continue
		}
		lines = append(lines, string(l.Data))
	}
	return
}

func TestLinesAndExitCode(t *testing.T) {
	p := sh(t, `printf 'a\nb\r\n\npartial-no-newline'; echo err >&2; exit 3`)
	lines, errs := collect(p.Lines(1024, 1<<20, time.Second))
	code, err := p.Wait()
	if err != nil || code != 3 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if strings.Join(lines, "|") != "a|b|partial-no-newline" || len(errs) != 0 {
		t.Fatalf("lines=%q errs=%v", lines, errs)
	}
	if !strings.Contains(p.Stderr(), "err") {
		t.Fatalf("stderr=%q", p.Stderr())
	}
}

func TestLineTooLongIsSkipped(t *testing.T) {
	p := sh(t, `head -c 5000 /dev/zero | tr '\0' 'x'; printf '\nok\n'`)
	lines, errs := collect(p.Lines(1024, 1<<20, time.Second))
	_, _ = p.Wait()
	if len(errs) != 1 || !errors.Is(errs[0], ErrLineTooLong) {
		t.Fatalf("errs=%v", errs)
	}
	if len(lines) != 1 || lines[0] != "ok" {
		t.Fatalf("lines=%q", lines)
	}
}

func TestOutputTooLarge(t *testing.T) {
	p := sh(t, `yes line | head -n 100000`)
	_, errs := collect(p.Lines(1024, 4096, time.Second))
	p.Stop(time.Second, time.Second)
	if len(errs) == 0 || !errors.Is(errs[len(errs)-1], ErrOutputTooLarge) {
		t.Fatalf("errs=%v", errs)
	}
}

func TestStopKillsWholeGroup(t *testing.T) {
	// child ignores SIGINT and spawns a grandchild; both must die.
	p := sh(t, `trap '' INT; /bin/sleep 300 & echo started; wait`)
	ch := p.Lines(1024, 1<<20, 500*time.Millisecond)
	if l := <-ch; string(l.Data) != "started" {
		t.Fatalf("got %q %v", l.Data, l.Err)
	}
	pgid := p.PID()
	start := time.Now()
	p.Stop(300*time.Millisecond, 300*time.Millisecond)
	if el := time.Since(start); el > 4*time.Second {
		t.Fatalf("stop took %s", el)
	}
	if err := syscall.Kill(-pgid, 0); err == nil {
		t.Fatalf("process group %d still alive", pgid)
	}
	for range ch {
	}
	p.Stop(time.Second, time.Second) // idempotent
}

func TestLingeringGrandchildDoesNotBlockReader(t *testing.T) {
	// direct child exits while a grandchild keeps stdout open.
	p := sh(t, `/bin/sleep 300 & echo done`)
	done := make(chan struct{})
	go func() {
		collect(p.Lines(1024, 1<<20, 200*time.Millisecond))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("reader blocked by lingering grandchild")
	}
	p.Cleanup()
	if err := syscall.Kill(-p.PID(), 0); err == nil {
		t.Fatal("cleanup left the group alive")
	}
}

func TestStartRequiresAbsolutePath(t *testing.T) {
	if _, err := Start(Spec{Path: "sh"}); err == nil {
		t.Fatal("expected error for relative path")
	}
}

func TestStdinDelivered(t *testing.T) {
	p, err := Start(Spec{Path: "/bin/cat", Stdin: []byte("hello\nworld\n"), Env: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	lines, _ := collect(p.Lines(1024, 1<<20, time.Second))
	_, _ = p.Wait()
	if strings.Join(lines, ",") != "hello,world" {
		t.Fatalf("lines=%q", lines)
	}
}

func TestChildEnvAllowlist(t *testing.T) {
	parent := []string{"HOME=/h", "PATH=/p", "ANTHROPIC_API_KEY=sk-secret", "OPENAI_API_KEY=x", "LC_ALL=C", "XDG_CONFIG_HOME=/x",
		"DYLD_INSERT_LIBRARIES=/evil", "SSH_AUTH_SOCK=/s", "FUSION_DEPTH=0", "AWS_SECRET_ACCESS_KEY=y"}
	env := ChildEnv(parent, "FUSION_DEPTH=1")
	got := strings.Join(env, " ")
	for _, bad := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "DYLD_", "SSH_AUTH_SOCK", "AWS_SECRET", "FUSION_DEPTH=0"} {
		if strings.Contains(got, bad) {
			t.Fatalf("leaked %s: %s", bad, got)
		}
	}
	for _, good := range []string{"HOME=/h", "PATH=/p", "LC_ALL=C", "XDG_CONFIG_HOME=/x", "FUSION_DEPTH=1"} {
		if !strings.Contains(got, good) {
			t.Fatalf("missing %s: %s", good, got)
		}
	}
}

func TestResolve(t *testing.T) {
	p, err := Resolve("sh", "")
	if err != nil || !strings.HasPrefix(p, "/") {
		t.Fatalf("p=%q err=%v", p, err)
	}
	if _, err := Resolve("definitely-not-a-binary-xyz", ""); err == nil {
		t.Fatal("expected error")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip()
	}
}

func FuzzLines(f *testing.F) {
	f.Add([]byte("a\nb\n"), 8)
	f.Add([]byte("\n\n\r\nxxxxxxxxxxxxxxxxxxxxxxxx"), 4)
	f.Fuzz(func(t *testing.T, data []byte, max int) {
		if max < 16 || max > 4096 || len(data) > 1<<16 {
			t.Skip()
		}
		p, err := Start(Spec{Path: "/bin/cat", Stdin: data, Env: []string{}})
		if err != nil {
			t.Fatal(err)
		}
		for l := range p.Lines(max, 1<<20, 100*time.Millisecond) {
			if l.Err == nil && len(l.Data) > max {
				t.Fatalf("line longer than max: %d > %d", len(l.Data), max)
			}
		}
		_, _ = p.Wait()
	})
}
