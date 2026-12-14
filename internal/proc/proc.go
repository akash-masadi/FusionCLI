// Package proc supervises child processes: own process group, allowlisted
// environment, bounded line-oriented stdout, ring-buffered stderr and graceful,
// escalating termination of the whole group.
package proc

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Spec describes a child process. Path must be absolute. Stdin bytes are written
// to the child's stdin and then closed (prompts never travel through argv).
type Spec struct {
	Path  string
	Args  []string
	Dir   string
	Env   []string
	Stdin []byte
	// Interactive keeps stdin open as a pipe (see Process.Stdin) instead of
	// writing Stdin bytes and closing.
	Interactive bool
}

// Process is a running child in its own process group.
type Process struct {
	cmd     *exec.Cmd
	out     *os.File
	stderr  *Ring
	exited  chan struct{}
	waitErr error
	pgid    int
	stopMu  sync.Mutex
	stopped bool
	stdin   io.WriteCloser
}

// ErrLineTooLong is reported when a single stdout line exceeds the limit.
var ErrLineTooLong = errors.New("line exceeds size limit")

// ErrOutputTooLarge is reported when total stdout exceeds the limit.
var ErrOutputTooLarge = errors.New("output exceeds size limit")

// Start launches the child. The caller must eventually call Stop or Wait.
func Start(spec Spec) (*Process, error) {
	if !strings.HasPrefix(spec.Path, "/") {
		return nil, fmt.Errorf("proc: executable path must be absolute: %q", spec.Path)
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(spec.Path, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	if cmd.Env == nil {
		cmd.Env = []string{}
	}
	var stdin io.WriteCloser
	if spec.Interactive {
		stdin, err = cmd.StdinPipe()
		if err != nil {
			_ = r.Close()
			_ = w.Close()
			return nil, err
		}
	} else {
		cmd.Stdin = bytes.NewReader(spec.Stdin)
	}
	cmd.Stdout = w
	ring := NewRing(64 * 1024)
	cmd.Stderr = ring
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Start(); err != nil {
		_ = r.Close()
		_ = w.Close()
		return nil, err
	}
	_ = w.Close() // parent keeps only the read end
	p := &Process{cmd: cmd, out: r, stderr: ring, exited: make(chan struct{}), pgid: cmd.Process.Pid, stdin: stdin}
	go func() {
		p.waitErr = cmd.Wait()
		close(p.exited)
	}()
	return p, nil
}

// Stdin returns the child's stdin pipe (nil unless Spec.Interactive).
func (p *Process) Stdin() io.WriteCloser { return p.stdin }

// PID returns the child's pid (also its process-group id).
func (p *Process) PID() int { return p.pgid }

// Exited is closed when the direct child has exited.
func (p *Process) Exited() <-chan struct{} { return p.exited }

// Stderr returns the last bytes of the child's stderr.
func (p *Process) Stderr() string { return p.stderr.String() }

// Line is one stdout line (without the trailing newline) or a terminal error.
type Line struct {
	Data []byte
	Err  error
}

// Lines streams stdout lines. Lines longer than maxLine are reported as
// ErrLineTooLong (and skipped); reading stops with ErrOutputTooLarge after
// maxTotal bytes. The channel closes at EOF. After the direct child exits,
// stragglers holding the pipe get linger time before the pipe is force-closed.
func (p *Process) Lines(maxLine, maxTotal int, linger time.Duration) <-chan Line {
	ch := make(chan Line, 64)
	go func() {
		<-p.exited
		t := time.NewTimer(linger)
		defer t.Stop()
		<-t.C
		_ = p.out.SetReadDeadline(time.Now())
	}()
	go func() {
		defer close(ch)
		defer p.out.Close()
		br := bufio.NewReaderSize(p.out, maxLine)
		total := 0
		for {
			line, err := br.ReadSlice('\n')
			total += len(line)
			if total > maxTotal {
				ch <- Line{Err: ErrOutputTooLarge}
				return
			}
			if errors.Is(err, bufio.ErrBufferFull) {
				// discard the rest of this oversized line
				for errors.Is(err, bufio.ErrBufferFull) {
					var more []byte
					more, err = br.ReadSlice('\n')
					total += len(more)
				}
				ch <- Line{Err: ErrLineTooLong}
				if err != nil {
					return
				}
				continue
			}
			if len(line) > 0 {
				data := bytes.TrimRight(line, "\r\n")
				if len(data) > 0 {
					cp := make([]byte, len(data))
					copy(cp, data)
					ch <- Line{Data: cp}
				}
			}
			if err != nil {
				if !errors.Is(err, io.EOF) && !errors.Is(err, os.ErrDeadlineExceeded) && !errors.Is(err, os.ErrClosed) {
					ch <- Line{Err: err}
				}
				return
			}
		}
	}()
	return ch
}

// Wait blocks until the child exits and returns its exit code (-1 if killed by a signal).
func (p *Process) Wait() (int, error) {
	<-p.exited
	return exitCode(p.cmd, p.waitErr)
}

func exitCode(cmd *exec.Cmd, err error) (int, error) {
	if cmd.ProcessState == nil {
		return -1, err
	}
	code := cmd.ProcessState.ExitCode()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return code, nil
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		return code, nil
	}
	return code, err
}

// Stop terminates the process group: SIGINT, then SIGTERM after grace1, then
// SIGKILL after grace2. It returns once the direct child has exited and the
// group is gone (or after the final kill). Safe to call more than once.
func (p *Process) Stop(grace1, grace2 time.Duration) {
	p.stopMu.Lock()
	defer p.stopMu.Unlock()
	if p.stopped {
		return
	}
	p.stopped = true
	steps := []struct {
		sig  syscall.Signal
		wait time.Duration
	}{{syscall.SIGINT, grace1}, {syscall.SIGTERM, grace2}, {syscall.SIGKILL, 2 * time.Second}}
	for _, s := range steps {
		if !p.groupAlive() {
			break
		}
		_ = syscall.Kill(-p.pgid, s.sig)
		if p.waitGroupGone(s.wait) {
			break
		}
	}
	<-p.exited
}

// Cleanup kills any stragglers left in the process group after a normal exit.
func (p *Process) Cleanup() {
	select {
	case <-p.exited:
	default:
		return
	}
	if p.groupAlive() {
		_ = syscall.Kill(-p.pgid, syscall.SIGTERM)
		if !p.waitGroupGone(time.Second) {
			_ = syscall.Kill(-p.pgid, syscall.SIGKILL)
			p.waitGroupGone(time.Second)
		}
	}
}

func (p *Process) groupAlive() bool {
	err := syscall.Kill(-p.pgid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func (p *Process) waitGroupGone(d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		select {
		case <-p.exited:
			if !p.groupAlive() {
				return true
			}
		default:
		}
		time.Sleep(25 * time.Millisecond)
	}
	select {
	case <-p.exited:
		return !p.groupAlive()
	default:
		return false
	}
}

// Ring is a fixed-size, concurrency-safe tail buffer.
type Ring struct {
	mu   sync.Mutex
	buf  []byte
	size int
}

// NewRing returns a ring that keeps the last size bytes.
func NewRing(size int) *Ring { return &Ring{size: size} }

func (r *Ring) Write(b []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, b...)
	if len(r.buf) > r.size {
		r.buf = r.buf[len(r.buf)-r.size:]
	}
	return len(b), nil
}

func (r *Ring) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return string(r.buf)
}
