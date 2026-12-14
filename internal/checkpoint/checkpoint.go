// Package checkpoint records the working-tree state of a project as content
// hashes (never git objects, never file contents) and reconciles the current
// state against it. A checkpoint detects drift; it is not a backup.
package checkpoint

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"fusion/internal/gitx"
	"fusion/internal/packet"
	"fusion/internal/redact"
)

// Entry is the recorded state of one changed path.
type Entry struct {
	Path      string `json:"path"`
	Code      string `json:"code"` // git porcelain XY
	Kind      string `json:"kind"` // file | symlink | deleted | other
	SHA256    string `json:"sha256,omitempty"`
	Size      int64  `json:"size"`
	MTime     int64  `json:"mtime,omitempty"`
	Sensitive bool   `json:"sensitive,omitempty"` // hashed by size/mtime only
}

// Checkpoint is a recorded project state plus task context.
type Checkpoint struct {
	ID           string    `json:"id"`
	TaskID       string    `json:"task_id,omitempty"`
	ProjectRoot  string    `json:"project_root"`
	CreatedAt    time.Time `json:"created_at"`
	Lead         string    `json:"lead,omitempty"`
	SessionRef   string    `json:"session_ref,omitempty"`
	Head         string    `json:"head"`
	Branch       string    `json:"branch"`
	Objective    string    `json:"objective,omitempty"`
	Note         string    `json:"note,omitempty"`
	NextAction   string    `json:"next_action,omitempty"`
	Owns         []string  `json:"owns,omitempty"`
	VerifiedTest string    `json:"verified_test,omitempty"`
	VerifiedExit int       `json:"verified_exit"`
	StateDigest  string    `json:"state_digest"`
	IgnoredCount int       `json:"ignored_count"`
	Entries      []Entry   `json:"entries"`
}

// Options describe what the caller knows about the task at this point.
type Options struct {
	TaskID       string
	Lead         string
	SessionRef   string
	Objective    string
	Note         string
	NextAction   string
	Owns         []string
	VerifiedTest string
	VerifiedExit *int // nil = no test recorded
}

// ErrNotRepo is returned outside a git work tree.
var ErrNotRepo = errors.New("not a git repository")

// Capture records the current state of root.
func Capture(ctx context.Context, root string, o Options) (*Checkpoint, error) {
	if !gitx.IsRepo(ctx, root) {
		return nil, ErrNotRepo
	}
	entries, err := scan(ctx, root)
	if err != nil {
		return nil, err
	}
	for i, p := range o.Owns {
		o.Owns[i] = filepath.ToSlash(filepath.Clean(p))
		if strings.HasPrefix(o.Owns[i], "../") || filepath.IsAbs(p) {
			return nil, fmt.Errorf("owned path %q must be relative to the project", p)
		}
	}
	cp := &Checkpoint{
		ID: newID(), TaskID: o.TaskID, ProjectRoot: root, CreatedAt: time.Now().UTC(),
		Lead: o.Lead, SessionRef: o.SessionRef, Head: gitx.Head(ctx, root), Branch: gitx.Branch(ctx, root),
		Objective: clip(o.Objective), Note: clip(o.Note), NextAction: clip(o.NextAction), Owns: o.Owns,
		VerifiedTest: clip(o.VerifiedTest), VerifiedExit: -1, IgnoredCount: gitx.IgnoredCount(ctx, root), Entries: entries,
	}
	if o.VerifiedExit != nil {
		cp.VerifiedExit = *o.VerifiedExit
	}
	cp.StateDigest = digest(cp.Head, entries)
	return cp, nil
}

func clip(s string) string { return redact.Truncate(redact.Terminal(s), 2000) }

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "cp-" + hex.EncodeToString(b)
}

func scan(ctx context.Context, root string) ([]Entry, error) {
	st, err := gitx.Status(ctx, root)
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, s := range st {
		out = append(out, describe(root, s.Path, s.Code()))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func describe(root, rel, code string) Entry {
	e := Entry{Path: rel, Code: code}
	full := filepath.Join(root, filepath.FromSlash(rel))
	fi, err := os.Lstat(full)
	if err != nil {
		e.Kind = "deleted"
		return e
	}
	e.Size, e.MTime = fi.Size(), fi.ModTime().UnixNano()
	switch {
	case fi.Mode()&os.ModeSymlink != 0:
		e.Kind = "symlink"
		if target, err := os.Readlink(full); err == nil {
			sum := sha256.Sum256([]byte(target))
			e.SHA256 = hex.EncodeToString(sum[:])
		}
	case fi.Mode().IsRegular():
		e.Kind = "file"
		if packet.DeniedName(rel) != "" {
			e.Sensitive = true // never read likely-secret files, even to hash them
			return e
		}
		if h, err := hashFile(full); err == nil {
			e.SHA256 = h
		}
	default:
		e.Kind = "other"
	}
	return e
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func digest(head string, entries []Entry) string {
	h := sha256.New()
	h.Write([]byte(head + "\n"))
	for _, e := range entries {
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00%d\x00%d\n", e.Path, e.Code, e.SHA256, e.Size, boolInt(e.Sensitive)*e.MTime)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// Drift compares a checkpoint with the current state.
type Drift struct {
	HeadChanged   bool     `json:"head_changed"`
	BranchChanged bool     `json:"branch_changed"`
	Unchanged     []string `json:"unchanged"`
	Changed       []string `json:"changed"`  // dirty at both times, different content
	Reverted      []string `json:"reverted"` // was dirty, now clean (matches HEAD)
	New           []string `json:"new"`      // dirty now, not in the checkpoint
	CurrentDigest string   `json:"current_digest"`
	Current       []Entry  `json:"-"`
}

// None reports whether nothing changed since the checkpoint.
func (d Drift) None() bool {
	return !d.HeadChanged && !d.BranchChanged && len(d.Changed) == 0 && len(d.Reverted) == 0 && len(d.New) == 0
}

// Reconcile compares cp with the current working tree.
func Reconcile(ctx context.Context, cp *Checkpoint) (Drift, error) {
	cur, err := scan(ctx, cp.ProjectRoot)
	if err != nil {
		return Drift{}, err
	}
	d := Drift{Current: cur}
	head := gitx.Head(ctx, cp.ProjectRoot)
	d.HeadChanged = head != cp.Head
	d.BranchChanged = gitx.Branch(ctx, cp.ProjectRoot) != cp.Branch
	d.CurrentDigest = digest(head, cur)
	was := map[string]Entry{}
	for _, e := range cp.Entries {
		was[e.Path] = e
	}
	now := map[string]Entry{}
	for _, e := range cur {
		now[e.Path] = e
	}
	for p, w := range was {
		n, ok := now[p]
		switch {
		case !ok:
			d.Reverted = append(d.Reverted, p)
		case same(w, n):
			d.Unchanged = append(d.Unchanged, p)
		default:
			d.Changed = append(d.Changed, p)
		}
	}
	for p := range now {
		if _, ok := was[p]; !ok {
			d.New = append(d.New, p)
		}
	}
	for _, s := range []*[]string{&d.Unchanged, &d.Changed, &d.Reverted, &d.New} {
		sort.Strings(*s)
	}
	return d, nil
}

func same(a, b Entry) bool {
	if a.Code != b.Code || a.Kind != b.Kind || a.Size != b.Size {
		return false
	}
	if a.Sensitive || b.Sensitive {
		return a.MTime == b.MTime
	}
	return a.SHA256 == b.SHA256
}

// Store persists checkpoints in Fusion's database.
type Store struct{ DB *sql.DB }

// Save inserts a checkpoint.
func (s Store) Save(ctx context.Context, cp *Checkpoint) error {
	owns, _ := json.Marshal(cp.Owns)
	ents, _ := json.Marshal(cp.Entries)
	_, err := s.DB.ExecContext(ctx, `INSERT INTO checkpoints(id,task_id,project_root,created_at,lead,session_ref,head,branch,objective,note,next_action,owns_json,verified_test,verified_exit,state_digest,ignored_count,entries_json)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		cp.ID, cp.TaskID, cp.ProjectRoot, cp.CreatedAt.Format(time.RFC3339Nano), cp.Lead, cp.SessionRef, cp.Head, cp.Branch, cp.Objective, cp.Note, cp.NextAction,
		string(owns), cp.VerifiedTest, cp.VerifiedExit, cp.StateDigest, cp.IgnoredCount, string(ents))
	return err
}

const cols = `id,task_id,project_root,created_at,lead,session_ref,head,branch,objective,note,next_action,owns_json,verified_test,verified_exit,state_digest,ignored_count,entries_json`

func scanRow(r interface{ Scan(...any) error }) (*Checkpoint, error) {
	var cp Checkpoint
	var created, owns, ents string
	if err := r.Scan(&cp.ID, &cp.TaskID, &cp.ProjectRoot, &created, &cp.Lead, &cp.SessionRef, &cp.Head, &cp.Branch, &cp.Objective, &cp.Note, &cp.NextAction,
		&owns, &cp.VerifiedTest, &cp.VerifiedExit, &cp.StateDigest, &cp.IgnoredCount, &ents); err != nil {
		return nil, err
	}
	cp.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	_ = json.Unmarshal([]byte(owns), &cp.Owns)
	_ = json.Unmarshal([]byte(ents), &cp.Entries)
	return &cp, nil
}

// ErrNone is returned when no checkpoint exists.
var ErrNone = errors.New("no checkpoint")

// Latest returns the newest checkpoint for a project (optionally for a task).
func (s Store) Latest(ctx context.Context, root, taskID string) (*Checkpoint, error) {
	q := `SELECT ` + cols + ` FROM checkpoints WHERE project_root=?`
	args := []any{root}
	if taskID != "" {
		q += ` AND task_id=?`
		args = append(args, taskID)
	}
	q += ` ORDER BY created_at DESC LIMIT 1`
	cp, err := scanRow(s.DB.QueryRowContext(ctx, q, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNone
	}
	return cp, err
}

// Get loads one checkpoint by id.
func (s Store) Get(ctx context.Context, id string) (*Checkpoint, error) {
	cp, err := scanRow(s.DB.QueryRowContext(ctx, `SELECT `+cols+` FROM checkpoints WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNone
	}
	return cp, err
}

// List returns recent checkpoints for a project.
func (s Store) List(ctx context.Context, root string, limit int) ([]*Checkpoint, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+cols+` FROM checkpoints WHERE project_root=? ORDER BY created_at DESC LIMIT ?`, root, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Checkpoint
	for rows.Next() {
		cp, err := scanRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, cp)
	}
	return out, rows.Err()
}
