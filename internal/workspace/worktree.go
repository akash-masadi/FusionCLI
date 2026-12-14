package workspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"fusion/internal/gitx"
)

// Worktree is a Fusion-owned git worktree.
type Worktree struct {
	ID             string    `json:"id"`
	RepoRoot       string    `json:"repo_root"`
	Name           string    `json:"name"`
	Path           string    `json:"path"`
	Branch         string    `json:"branch"`
	Base           string    `json:"base_commit"`
	Owner          string    `json:"owner_agent,omitempty"`
	Owns           []string  `json:"owns,omitempty"`
	ExportedDigest string    `json:"exported_digest,omitempty"`
	ExportedPath   string    `json:"exported_path,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// Manager stores worktree records and places worktrees under BaseDir.
type Manager struct {
	DB      *sql.DB
	BaseDir string
}

var wtNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	full := append([]string{"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "diff.external=", "-c", "commit.gpgsign=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func repoKey(root string) string {
	h := sha256.Sum256([]byte(root))
	return hex.EncodeToString(h[:4])
}

// Add creates a worktree on a new fusion/<name> branch from the repo's HEAD.
func (m Manager) Add(ctx context.Context, repoRoot, name, owner string, owns []string) (*Worktree, error) {
	if !wtNameRE.MatchString(name) {
		return nil, fmt.Errorf("worktree name %q must match %s", name, wtNameRE)
	}
	head := gitx.Head(ctx, repoRoot)
	if head == "" {
		return nil, errors.New("repository has no commits")
	}
	for i, o := range owns {
		c := filepath.ToSlash(filepath.Clean(o))
		if filepath.IsAbs(o) || c == ".." || strings.HasPrefix(c, "../") {
			return nil, fmt.Errorf("owned path %q must be relative", o)
		}
		owns[i] = c
	}
	path := filepath.Join(m.BaseDir, repoKey(repoRoot), name)
	if _, err := os.Stat(path); err == nil {
		return nil, fmt.Errorf("worktree path %s already exists", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	branch := "fusion/" + name
	if _, err := git(ctx, repoRoot, "worktree", "add", "-b", branch, path, head); err != nil {
		return nil, err
	}
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	wt := &Worktree{ID: "w-" + hex.EncodeToString(b), RepoRoot: repoRoot, Name: name, Path: path, Branch: branch, Base: head, Owner: owner, Owns: owns, CreatedAt: time.Now().UTC()}
	oj, _ := json.Marshal(owns)
	_, err := m.DB.ExecContext(ctx, `INSERT INTO worktrees(id,repo_root,name,path,branch,base_commit,owner_agent,owns_json,created_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		wt.ID, repoRoot, name, path, branch, head, owner, string(oj), wt.CreatedAt.Format(time.RFC3339Nano))
	if err != nil {
		_, _ = git(ctx, repoRoot, "worktree", "remove", "--force", path)
		_, _ = git(ctx, repoRoot, "branch", "-D", branch)
		return nil, err
	}
	return wt, nil
}

const wtCols = `id,repo_root,name,path,branch,base_commit,owner_agent,owns_json,exported_digest,exported_path,created_at`

func scanWT(r interface{ Scan(...any) error }) (*Worktree, error) {
	var w Worktree
	var owns, created string
	if err := r.Scan(&w.ID, &w.RepoRoot, &w.Name, &w.Path, &w.Branch, &w.Base, &w.Owner, &owns, &w.ExportedDigest, &w.ExportedPath, &created); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(owns), &w.Owns)
	w.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	return &w, nil
}

// ErrNoWorktree is returned for unknown names.
var ErrNoWorktree = errors.New("no such worktree")

// Get finds a worktree by name (unique across repos) or by repo+name.
func (m Manager) Get(ctx context.Context, repoRoot, name string) (*Worktree, error) {
	q := `SELECT ` + wtCols + ` FROM worktrees WHERE name=?`
	args := []any{name}
	if repoRoot != "" {
		q += ` AND repo_root=?`
		args = append(args, repoRoot)
	}
	rows, err := m.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var found []*Worktree
	for rows.Next() {
		w, err := scanWT(rows)
		if err != nil {
			return nil, err
		}
		found = append(found, w)
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("%w %q", ErrNoWorktree, name)
	case 1:
		return found[0], nil
	}
	return nil, fmt.Errorf("worktree name %q exists in several repos; run from inside the repo", name)
}

// List returns all Fusion worktrees (optionally for one repo).
func (m Manager) List(ctx context.Context, repoRoot string) ([]*Worktree, error) {
	q := `SELECT ` + wtCols + ` FROM worktrees`
	var args []any
	if repoRoot != "" {
		q += ` WHERE repo_root=?`
		args = append(args, repoRoot)
	}
	rows, err := m.DB.QueryContext(ctx, q+` ORDER BY created_at`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Worktree
	for rows.Next() {
		w, err := scanWT(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// Patch returns the worktree's complete change (tracked and untracked files)
// relative to its base commit as a binary-safe patch. It stages changes in the
// Fusion-owned worktree's index to include new files; the user's checkout is
// never touched.
func (m Manager) Patch(ctx context.Context, w *Worktree) (string, []string, error) {
	if _, err := git(ctx, w.Path, "add", "-A"); err != nil {
		return "", nil, err
	}
	out, err := git(ctx, w.Path, "diff", "--cached", "--binary", "--no-ext-diff", "--no-textconv", "--no-color", w.Base, "--")
	if err != nil {
		return "", nil, err
	}
	names, err := git(ctx, w.Path, "diff", "--cached", "--name-only", "-z", w.Base, "--")
	if err != nil {
		return "", nil, err
	}
	var files []string
	for _, f := range bytes.Split(names, []byte{0}) {
		if len(f) > 0 {
			files = append(files, string(f))
		}
	}
	sort.Strings(files)
	return string(out), files, nil
}

// Violations lists changed files outside the worktree's declared ownership.
func Violations(w *Worktree, changed []string) []string {
	if len(w.Owns) == 0 {
		return nil
	}
	var bad []string
	for _, c := range changed {
		ok := false
		for _, o := range w.Owns {
			if c == o || strings.HasPrefix(c, strings.TrimSuffix(o, "/")+"/") {
				ok = true
			}
		}
		if !ok {
			bad = append(bad, c)
		}
	}
	return bad
}

func digest(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// Export writes the worktree's patch to out (reversible: apply with `git apply`).
func (m Manager) Export(ctx context.Context, w *Worktree, out string) (string, error) {
	patch, _, err := m.Patch(ctx, w)
	if err != nil {
		return "", err
	}
	if out == "" {
		out = filepath.Join(filepath.Dir(w.Path), w.Name+".patch")
	}
	if err := os.WriteFile(out, []byte(patch), 0o600); err != nil {
		return "", err
	}
	_, err = m.DB.ExecContext(ctx, `UPDATE worktrees SET exported_digest=?, exported_path=? WHERE id=?`, digest(patch), out, w.ID)
	return out, err
}

// ErrUnexported is returned when removing a worktree would lose changes.
var ErrUnexported = errors.New("worktree has changes that were not exported")

// Remove deletes the worktree and its fusion/ branch, refusing to lose
// unexported changes unless force is set.
func (m Manager) Remove(ctx context.Context, w *Worktree, force bool) error {
	if _, err := os.Stat(w.Path); err == nil {
		patch, _, err := m.Patch(ctx, w)
		if err != nil && !force {
			return err
		}
		if strings.TrimSpace(patch) != "" && digest(patch) != w.ExportedDigest && !force {
			return fmt.Errorf("%w: run `fusion worktree export %s` first (or --force to discard)", ErrUnexported, w.Name)
		}
		if _, err := git(ctx, w.RepoRoot, "worktree", "remove", "--force", w.Path); err != nil {
			return err
		}
	} else {
		_, _ = git(ctx, w.RepoRoot, "worktree", "prune")
	}
	if strings.HasPrefix(w.Branch, "fusion/") { // never delete a branch Fusion did not create
		_, _ = git(ctx, w.RepoRoot, "branch", "-D", w.Branch)
	}
	_, err := m.DB.ExecContext(ctx, `DELETE FROM worktrees WHERE id=?`, w.ID)
	return err
}
