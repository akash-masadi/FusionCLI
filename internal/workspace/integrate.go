package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"fusion/internal/redact"
)

// ConflictReport compares two worktrees.
type ConflictReport struct {
	A, B             string   `json:"-"`
	SameRepo         bool     `json:"same_repo"`
	OverlappingFiles []string `json:"overlapping_files"`
	ApplyConflict    bool     `json:"apply_conflict"`
	Detail           string   `json:"detail,omitempty"`
}

// Conflicts detects overlapping files and whether both patches apply together
// (checked in a throwaway detached worktree at A's base).
func (m Manager) Conflicts(ctx context.Context, a, b *Worktree) (ConflictReport, error) {
	r := ConflictReport{A: a.Name, B: b.Name, SameRepo: a.RepoRoot == b.RepoRoot}
	pa, fa, err := m.Patch(ctx, a)
	if err != nil {
		return r, err
	}
	pb, fb, err := m.Patch(ctx, b)
	if err != nil {
		return r, err
	}
	set := map[string]bool{}
	for _, f := range fa {
		set[f] = true
	}
	for _, f := range fb {
		if set[f] {
			r.OverlappingFiles = append(r.OverlappingFiles, f)
		}
	}
	if !r.SameRepo || strings.TrimSpace(pa) == "" || strings.TrimSpace(pb) == "" {
		return r, nil
	}
	tmp, cleanup, err := m.scratch(ctx, a.RepoRoot, a.Base)
	if err != nil {
		return r, err
	}
	defer cleanup()
	if err := applyPatch(ctx, tmp, pa, false); err != nil {
		return r, fmt.Errorf("patch %s does not apply to its own base: %w", a.Name, err)
	}
	if err := applyPatch(ctx, tmp, pb, true); err != nil {
		r.ApplyConflict = true
		r.Detail = redact.Truncate(err.Error(), 800)
	}
	return r, nil
}

// scratch creates a detached throwaway worktree at rev and returns a cleanup.
func (m Manager) scratch(ctx context.Context, repoRoot, rev string) (string, func(), error) {
	dir, err := os.MkdirTemp(m.BaseDir, ".scratch-")
	if err != nil {
		if err := os.MkdirAll(m.BaseDir, 0o700); err != nil {
			return "", nil, err
		}
		if dir, err = os.MkdirTemp(m.BaseDir, ".scratch-"); err != nil {
			return "", nil, err
		}
	}
	_ = os.Remove(dir)
	if _, err := git(ctx, repoRoot, "worktree", "add", "--detach", dir, rev); err != nil {
		return "", nil, err
	}
	return dir, func() {
		_, _ = git(context.Background(), repoRoot, "worktree", "remove", "--force", dir)
		_ = os.RemoveAll(dir)
	}, nil
}

func applyPatch(ctx context.Context, dir, patch string, checkOnly bool) error {
	args := []string{"-C", dir, "apply", "--whitespace=nowarn"}
	if checkOnly {
		args = append(args, "--check")
	}
	cmd := exec.CommandContext(ctx, "git", append(args, "-")...)
	cmd.Stdin = strings.NewReader(patch)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// StepResult is one step of an integration check.
type StepResult struct {
	Step     string `json:"step"`
	OK       bool   `json:"ok"`
	Detail   string `json:"detail,omitempty"`
	Duration string `json:"duration,omitempty"`
}

// IntegrationReport is the outcome of an integration check.
type IntegrationReport struct {
	OK               bool         `json:"ok"`
	Steps            []StepResult `json:"steps"`
	ReadOnlyIntact   bool         `json:"read_only_repos_intact"`
	ReadOnlyCheckLog []string     `json:"read_only_checks"`
}

// Integrate applies each worktree's patch onto its base in throwaway
// worktrees (dependency order), runs each repo's test there, then runs the
// workspace contract test with FUSION_REPO_<NAME> pointing at the integrated
// trees. Nothing is merged into any real branch.
func (m Manager) Integrate(ctx context.Context, ws *Workspace, wts []*Worktree) (IntegrationReport, error) {
	rep := IntegrationReport{OK: true, ReadOnlyIntact: true}
	readBefore := map[string]string{}
	for _, r := range ws.Repos {
		if r.Policy == "read" {
			readBefore[r.Name] = repoState(ctx, r.Abs)
		}
	}
	byRepo := map[string][]*Worktree{}
	for _, w := range wts {
		byRepo[w.RepoRoot] = append(byRepo[w.RepoRoot], w)
	}
	for root := range byRepo {
		known := false
		for _, r := range ws.Repos {
			if r.Abs == root {
				known = true
				if r.Policy == "read" {
					return rep, fmt.Errorf("repo %s is read-only in %s", r.Name, ManifestName)
				}
			}
		}
		if !known {
			return rep, fmt.Errorf("worktree repo %s is not in %s", root, ManifestName)
		}
	}
	order, err := ws.Order()
	if err != nil {
		return rep, err
	}
	paths := map[string]string{}
	var cleanups []func()
	defer func() {
		for _, c := range cleanups {
			c()
		}
	}()
	for _, r := range order {
		paths[r.Name] = r.Abs
		group := byRepo[r.Abs]
		if len(group) == 0 {
			continue
		}
		sort.Slice(group, func(i, j int) bool { return group[i].CreatedAt.Before(group[j].CreatedAt) })
		tmp, cleanup, err := m.scratch(ctx, r.Abs, group[0].Base)
		if err != nil {
			return rep, err
		}
		cleanups = append(cleanups, cleanup)
		paths[r.Name] = tmp
		for _, w := range group {
			patch, _, err := m.Patch(ctx, w)
			if err != nil {
				return rep, err
			}
			step := StepResult{Step: fmt.Sprintf("apply %s → %s", w.Name, r.Name), OK: true}
			if strings.TrimSpace(patch) != "" {
				if err := applyPatch(ctx, tmp, patch, false); err != nil {
					step.OK, step.Detail = false, redact.Truncate(err.Error(), 600)
				}
			} else {
				step.Detail = "no changes"
			}
			rep.add(step)
		}
		if r.Test != "" {
			rep.add(runStep(ctx, "test "+r.Name+": "+r.Test, tmp, r.Test, nil))
		}
	}
	if ws.Contract.Test != "" {
		var env []string
		for name, p := range paths {
			env = append(env, "FUSION_REPO_"+strings.ToUpper(strings.ReplaceAll(name, "-", "_"))+"="+p)
		}
		sort.Strings(env)
		rep.add(runStep(ctx, "contract: "+ws.Contract.Test, ws.Root, ws.Contract.Test, env))
	}
	for _, r := range ws.Repos {
		if r.Policy != "read" {
			continue
		}
		after := repoState(ctx, r.Abs)
		ok := after == readBefore[r.Name]
		rep.ReadOnlyCheckLog = append(rep.ReadOnlyCheckLog, fmt.Sprintf("%s: %s", r.Name, map[bool]string{true: "unchanged", false: "CHANGED"}[ok]))
		if !ok {
			rep.ReadOnlyIntact, rep.OK = false, false
		}
	}
	return rep, nil
}

func (r *IntegrationReport) add(s StepResult) {
	r.Steps = append(r.Steps, s)
	if !s.OK {
		r.OK = false
	}
}

func runStep(ctx context.Context, name, dir, command string, env []string) StepResult {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	start := time.Now()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	s := StepResult{Step: name, OK: err == nil, Duration: time.Since(start).Round(time.Millisecond).String()}
	if err != nil {
		tail := string(out)
		if len(tail) > 1200 {
			tail = tail[len(tail)-1200:]
		}
		s.Detail = redact.Terminal(strings.TrimSpace(tail))
	}
	return s
}

// repoState fingerprints HEAD plus porcelain status plus the content of every
// tracked file's index entry, to prove a read-only repo was not touched.
func repoState(ctx context.Context, root string) string {
	h := sha256.New()
	for _, args := range [][]string{{"rev-parse", "HEAD"}, {"status", "--porcelain=v1", "-z", "--untracked-files=all"}, {"ls-files", "-s"}} {
		out, _ := git(ctx, root, args...)
		h.Write(out)
	}
	// also hash work-tree content of tracked files (catches unstaged edits git might miss by mtime)
	files, _ := git(ctx, root, "ls-files", "-z")
	for _, f := range strings.Split(string(files), "\x00") {
		if f == "" {
			continue
		}
		if b, err := os.ReadFile(filepath.Join(root, f)); err == nil {
			h.Write([]byte(f))
			h.Write(b)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ErrReadOnly is returned when a write is attempted on a read-only repo.
var ErrReadOnly = errors.New("repository is read-only in the workspace manifest")
