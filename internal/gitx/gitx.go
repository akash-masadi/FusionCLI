// Package gitx wraps the read-only git commands Fusion needs. External diff
// drivers and text conversion are always disabled so git cannot run
// repository-configured helpers.
package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

func run(ctx context.Context, root string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	full := append([]string{"-C", root, "-c", "core.fsmonitor=false", "-c", "diff.external=", "-c", "core.hooksPath=/dev/null"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = []string{"GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C", "PATH=/usr/bin:/bin:/usr/local/bin:/opt/homebrew/bin", "HOME=/nonexistent"}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// IsRepo reports whether root is inside a git work tree.
func IsRepo(ctx context.Context, root string) bool {
	out, err := run(ctx, root, "rev-parse", "--is-inside-work-tree")
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

// Head returns the HEAD commit ("" for an unborn branch).
func Head(ctx context.Context, root string) string {
	out, err := run(ctx, root, "rev-parse", "--verify", "-q", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Branch returns the current branch ("" when detached).
func Branch(ctx context.Context, root string) string {
	out, err := run(ctx, root, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// StatusEntry is one line of `git status --porcelain=v1 -z`.
type StatusEntry struct {
	X, Y     byte
	Path     string
	OrigPath string // for renames/copies
}

// Staged reports whether the index differs from HEAD for this entry.
func (e StatusEntry) Staged() bool { return e.X != ' ' && e.X != '?' && e.X != '!' }

// Unstaged reports whether the work tree differs from the index.
func (e StatusEntry) Unstaged() bool { return e.Y != ' ' && e.Y != '?' && e.Y != '!' }

// Untracked reports an untracked path.
func (e StatusEntry) Untracked() bool { return e.X == '?' }

// Code returns the two-letter status.
func (e StatusEntry) Code() string { return string([]byte{e.X, e.Y}) }

// Status returns tracked changes and untracked files (not ignored files).
func Status(ctx context.Context, root string) ([]StatusEntry, error) {
	out, err := run(ctx, root, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames")
	if err != nil {
		return nil, err
	}
	return parseStatus(out)
}

func parseStatus(out []byte) ([]StatusEntry, error) {
	var res []StatusEntry
	fields := bytes.Split(out, []byte{0})
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if len(f) == 0 {
			continue
		}
		if len(f) < 4 || f[2] != ' ' {
			return nil, errors.New("unexpected git status output")
		}
		e := StatusEntry{X: f[0], Y: f[1], Path: string(f[3:])}
		if e.X == 'R' || e.X == 'C' {
			if i+1 < len(fields) {
				e.OrigPath = string(fields[i+1])
				i++
			}
		}
		res = append(res, e)
	}
	return res, nil
}

// IgnoredCount counts ignored paths (directories collapsed) without listing them.
func IgnoredCount(ctx context.Context, root string) int {
	out, err := run(ctx, root, "ls-files", "-o", "-i", "--exclude-standard", "--directory", "-z")
	if err != nil {
		return 0
	}
	n := 0
	for _, f := range bytes.Split(out, []byte{0}) {
		if len(f) > 0 {
			n++
		}
	}
	return n
}

// Diff returns `git diff HEAD -- paths` (staged + unstaged) for tracked files,
// with external diff and textconv disabled. Untracked files are not included.
func Diff(ctx context.Context, root string, paths ...string) (string, error) {
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", "HEAD", "--"}
	args = append(args, paths...)
	out, err := run(ctx, root, args...)
	if err != nil && Head(ctx, root) == "" {
		return "", nil
	}
	return string(out), err
}

// DiffBase returns the diff between base and the work tree for review.
func DiffBase(ctx context.Context, root, base string) (string, error) {
	if strings.HasPrefix(base, "-") {
		return "", errors.New("invalid base revision")
	}
	if _, err := run(ctx, root, "rev-parse", "--verify", "-q", base+"^{commit}"); err != nil {
		return "", fmt.Errorf("unknown base %q", base)
	}
	mb, err := run(ctx, root, "merge-base", base, "HEAD")
	if err != nil {
		return "", err
	}
	out, err := run(ctx, root, "diff", "--no-ext-diff", "--no-textconv", "--no-color", strings.TrimSpace(string(mb)), "--")
	return string(out), err
}

// ChangedFiles lists files changed between base's merge-base and the work tree.
func ChangedFiles(ctx context.Context, root, base string) ([]string, error) {
	if strings.HasPrefix(base, "-") {
		return nil, errors.New("invalid base revision")
	}
	mb, err := run(ctx, root, "merge-base", base, "HEAD")
	if err != nil {
		return nil, err
	}
	out, err := run(ctx, root, "diff", "--name-only", "-z", "--no-ext-diff", strings.TrimSpace(string(mb)), "--")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range bytes.Split(out, []byte{0}) {
		if len(f) > 0 {
			files = append(files, string(f))
		}
	}
	return files, nil
}
