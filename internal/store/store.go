// Package store persists tasks, events, worker slots and checkpoints in a
// user-private SQLite database (pure-Go driver, WAL mode). Every state
// transition is committed together with its event before it is acknowledged.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite" // database/sql driver "sqlite"

	"fusion/internal/owner"
	"fusion/internal/redact"
	"fusion/internal/task"
)

//go:embed migrations/*.sql
var migrations embed.FS

// MaxEventsPerTask bounds history growth per task.
const MaxEventsPerTask = 500

// Store wraps the database.
type Store struct {
	db   *sql.DB
	Path string
}

// DefaultPath is $FUSION_STATE_DIR/fusion.db or ~/.local/state/fusion/fusion.db.
func DefaultPath() (string, error) {
	if d := os.Getenv("FUSION_STATE_DIR"); d != "" {
		return filepath.Join(d, "fusion.db"), nil
	}
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "fusion", "fusion.db"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "fusion", "fusion.db"), nil
}

// Open opens (creating if needed) the database and applies migrations.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	_ = os.Chmod(filepath.Dir(path), 0o700)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	_ = os.Chmod(path, 0o600)
	dsn := "file:" + path + "?_txlock=immediate&_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	s := &Store{db: db, Path: path}
	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	for _, side := range []string{path + "-wal", path + "-shm"} {
		_ = os.Chmod(side, 0o600)
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations(version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		return err
	}
	entries, err := migrations.ReadDir("migrations")
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		var v int
		if _, err := fmt.Sscanf(name, "%d_", &v); err != nil {
			return fmt.Errorf("bad migration name %s", name)
		}
		var exists int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version=?`, v).Scan(&exists); err != nil {
			return err
		}
		if exists > 0 {
			continue
		}
		body, err := migrations.ReadFile("migrations/" + name)
		if err != nil {
			return err
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migration %s: %w", name, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at) VALUES(?, ?)`, v, now()); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// SchemaVersion returns the highest applied migration.
func (s *Store) SchemaVersion() (int, error) {
	var v sql.NullInt64
	err := s.db.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&v)
	return int(v.Int64), err
}

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// NewID returns an opaque task id.
func NewID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "t-" + hex.EncodeToString(b)
}

// ErrNotFound is returned for unknown ids.
var ErrNotFound = errors.New("not found")

// CreateOrGet inserts t (state queued) unless a live task with the same
// idempotency key exists, in which case that task is returned with existed=true.
// "Live" means any state except failed, cancelled and interrupted.
func (s *Store) CreateOrGet(ctx context.Context, t task.Task) (task.Task, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return task.Task{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if t.IdemKey != "" {
		row := tx.QueryRowContext(ctx, `SELECT id FROM tasks WHERE idem_key=? AND state NOT IN ('failed','cancelled','interrupted') ORDER BY created_at DESC LIMIT 1`, t.IdemKey)
		var id string
		switch err := row.Scan(&id); {
		case err == nil:
			if err := tx.Commit(); err != nil {
				return task.Task{}, false, err
			}
			existing, err := s.Get(ctx, id)
			return existing, true, err
		case !errors.Is(err, sql.ErrNoRows):
			return task.Task{}, false, err
		}
	}
	if t.ID == "" {
		t.ID = NewID()
	}
	if t.State == "" {
		t.State = task.Queued
	}
	ts := now()
	_, err = tx.ExecContext(ctx, `INSERT INTO tasks(id,parent_id,idem_key,kind,from_agent,to_agent,project_root,objective,state,attempt,reason,error_class,
		packet_digest,packet_json,verdict_json,result_json,run_json,owner_pid,owner_start,owner_nonce,cancel_requested,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'','',?,?,?,0,?,?)`,
		t.ID, t.ParentID, t.IdemKey, t.Kind, t.From, t.To, t.ProjectRoot, t.Objective, string(t.State), t.Attempt, t.Reason, t.ErrorClass,
		t.PacketDigest, t.PacketJSON, t.VerdictJSON, t.OwnerPID, t.OwnerStart, t.OwnerNonce, ts, ts)
	if err != nil {
		return task.Task{}, false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO task_events(task_id,attempt,at,kind,from_state,to_state,text) VALUES(?,?,?,?,?,?,?)`,
		t.ID, t.Attempt, ts, "state", "", string(t.State), "created"); err != nil {
		return task.Task{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return task.Task{}, false, err
	}
	created, err := s.Get(ctx, t.ID)
	return created, false, err
}

const taskCols = `id,parent_id,idem_key,kind,from_agent,to_agent,project_root,objective,state,attempt,reason,error_class,retry_after,
	packet_digest,packet_json,verdict_json,result_json,run_json,owner_pid,owner_start,owner_nonce,cancel_requested,created_at,updated_at`

type scanner interface{ Scan(dest ...any) error }

func scanTask(r scanner) (task.Task, error) {
	var t task.Task
	var state, retry, created, updated string
	var cancel int
	err := r.Scan(&t.ID, &t.ParentID, &t.IdemKey, &t.Kind, &t.From, &t.To, &t.ProjectRoot, &t.Objective, &state, &t.Attempt, &t.Reason, &t.ErrorClass, &retry,
		&t.PacketDigest, &t.PacketJSON, &t.VerdictJSON, &t.ResultJSON, &t.RunJSON, &t.OwnerPID, &t.OwnerStart, &t.OwnerNonce, &cancel, &created, &updated)
	if err != nil {
		return t, err
	}
	t.State = task.State(state)
	t.CancelReq = cancel != 0
	t.RetryAfter = parseTime(retry)
	t.CreatedAt, t.UpdatedAt = parseTime(created), parseTime(updated)
	return t, nil
}

// Get loads one task.
func (s *Store) Get(ctx context.Context, id string) (task.Task, error) {
	t, err := scanTask(s.db.QueryRowContext(ctx, `SELECT `+taskCols+` FROM tasks WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

// ListFilter selects tasks.
type ListFilter struct {
	ProjectRoot string
	States      []task.State
	Limit       int
}

// List returns tasks, newest first.
func (s *Store) List(ctx context.Context, f ListFilter) ([]task.Task, error) {
	q := `SELECT ` + taskCols + ` FROM tasks WHERE 1=1`
	var args []any
	if f.ProjectRoot != "" {
		q += ` AND project_root=?`
		args = append(args, f.ProjectRoot)
	}
	if len(f.States) > 0 {
		q += ` AND state IN (` + strings.TrimSuffix(strings.Repeat("?,", len(f.States)), ",") + `)`
		for _, st := range f.States {
			args = append(args, string(st))
		}
	}
	if f.Limit <= 0 {
		f.Limit = 50
	}
	q += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, f.Limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []task.Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Update describes a state transition plus optional field updates.
type Update struct {
	To          task.State
	Attempt     int // expected attempt (fences late events); 0 = don't check
	Reason      string
	ErrorClass  string
	RetryAfter  time.Time
	ResultJSON  *string
	RunJSON     *string
	NewAttempt  bool         // increment attempt (re-queue)
	ResetCancel bool         // clear a stale cancellation request (explicit resume)
	Owner       *owner.Owner // set owner
	From        []task.State // optional: required current states
}

// ErrStale is returned when an update is fenced out (wrong attempt/state).
var ErrStale = errors.New("stale update")

// Transition applies an update atomically with its event row.
func (s *Store) Transition(ctx context.Context, id string, u Update) (task.Task, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return task.Task{}, err
	}
	defer func() { _ = tx.Rollback() }()
	cur, err := scanTask(tx.QueryRowContext(ctx, `SELECT `+taskCols+` FROM tasks WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return task.Task{}, ErrNotFound
	}
	if err != nil {
		return task.Task{}, err
	}
	if u.Attempt != 0 && cur.Attempt != u.Attempt {
		return cur, fmt.Errorf("%w: attempt %d is current, update was for %d", ErrStale, cur.Attempt, u.Attempt)
	}
	if len(u.From) > 0 {
		ok := false
		for _, f := range u.From {
			if cur.State == f {
				ok = true
			}
		}
		if !ok {
			return cur, fmt.Errorf("%w: task is %s", ErrStale, cur.State)
		}
	}
	if err := task.Check(cur.State, u.To); err != nil {
		return cur, err
	}
	attempt := cur.Attempt
	if u.NewAttempt {
		attempt++
	}
	sets := []string{"state=?", "attempt=?", "reason=?", "error_class=?", "updated_at=?"}
	ts := now()
	args := []any{string(u.To), attempt, redact.Truncate(u.Reason, 2000), u.ErrorClass, ts}
	if !u.RetryAfter.IsZero() {
		sets = append(sets, "retry_after=?")
		args = append(args, u.RetryAfter.UTC().Format(time.RFC3339Nano))
	}
	if u.ResultJSON != nil {
		sets = append(sets, "result_json=?")
		args = append(args, *u.ResultJSON)
	}
	if u.RunJSON != nil {
		sets = append(sets, "run_json=?")
		args = append(args, *u.RunJSON)
	}
	if u.ResetCancel {
		sets = append(sets, "cancel_requested=0")
	}
	if u.Owner != nil {
		sets = append(sets, "owner_pid=?", "owner_start=?", "owner_nonce=?")
		args = append(args, u.Owner.PID, u.Owner.Start, u.Owner.Nonce)
	}
	args = append(args, id)
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET `+strings.Join(sets, ",")+` WHERE id=?`, args...); err != nil {
		return task.Task{}, err
	}
	text := u.Reason
	if u.ErrorClass != "" {
		text = u.ErrorClass + ": " + text
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO task_events(task_id,attempt,at,kind,from_state,to_state,text) VALUES(?,?,?,?,?,?,?)`,
		id, attempt, ts, "state", string(cur.State), string(u.To), redact.Truncate(text, 500)); err != nil {
		return task.Task{}, err
	}
	if err := tx.Commit(); err != nil {
		return task.Task{}, err
	}
	return s.Get(ctx, id)
}

// AppendEvent records a progress event (bounded per task; events from a stale
// attempt are dropped).
func (s *Store) AppendEvent(ctx context.Context, id string, attempt int, kind, text string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var cur, n int
	if err := tx.QueryRowContext(ctx, `SELECT attempt FROM tasks WHERE id=?`, id).Scan(&cur); err != nil {
		return err
	}
	if cur != attempt {
		return ErrStale
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM task_events WHERE task_id=?`, id).Scan(&n); err != nil {
		return err
	}
	if n >= MaxEventsPerTask {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO task_events(task_id,attempt,at,kind,from_state,to_state,text) VALUES(?,?,?,?,'','',?)`,
		id, attempt, now(), kind, redact.Truncate(redact.Terminal(text), 500)); err != nil {
		return err
	}
	return tx.Commit()
}

// Events returns a task's history in order.
func (s *Store) Events(ctx context.Context, id string) ([]task.Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,task_id,attempt,at,kind,from_state,to_state,text FROM task_events WHERE task_id=? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []task.Event
	for rows.Next() {
		var e task.Event
		var at, from, to string
		if err := rows.Scan(&e.ID, &e.TaskID, &e.Attempt, &at, &e.Kind, &from, &to, &e.Text); err != nil {
			return nil, err
		}
		e.At, e.From, e.To = parseTime(at), task.State(from), task.State(to)
		out = append(out, e)
	}
	return out, rows.Err()
}

// RequestCancel sets the cancel flag observed by the owning process.
func (s *Store) RequestCancel(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE tasks SET cancel_requested=1, updated_at=? WHERE id=?`, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ClaimSlot atomically claims one of max worker slots for taskID. Slots held
// by dead owners are reclaimed (and their tasks marked interrupted) first.
func (s *Store) ClaimSlot(ctx context.Context, taskID string, o owner.Owner, max int, alive func(owner.Owner) bool) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `SELECT task_id, owner_pid, owner_start, owner_nonce FROM slots`)
	if err != nil {
		return false, err
	}
	type held struct {
		task string
		o    owner.Owner
	}
	var all []held
	for rows.Next() {
		var h held
		if err := rows.Scan(&h.task, &h.o.PID, &h.o.Start, &h.o.Nonce); err != nil {
			rows.Close()
			return false, err
		}
		all = append(all, h)
	}
	rows.Close()
	live := 0
	for _, h := range all {
		if h.task == taskID {
			return true, tx.Commit() // already ours
		}
		if alive(h.o) {
			live++
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM slots WHERE task_id=?`, h.task); err != nil {
			return false, err
		}
	}
	if live >= max {
		return false, tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO slots(task_id, owner_pid, owner_start, owner_nonce, claimed_at) VALUES(?,?,?,?,?)`,
		taskID, o.PID, o.Start, o.Nonce, now()); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// ReleaseSlot frees the slot held for taskID.
func (s *Store) ReleaseSlot(ctx context.Context, taskID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM slots WHERE task_id=?`, taskID)
	return err
}

// ActiveSlots counts held slots.
func (s *Store) ActiveSlots(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM slots`).Scan(&n)
	return n, err
}

// ReconcileOrphans marks non-terminal tasks whose owner is gone as interrupted
// and frees their slots. Returns the affected task ids.
func (s *Store) ReconcileOrphans(ctx context.Context, alive func(owner.Owner) bool) ([]string, error) {
	ts, err := s.List(ctx, ListFilter{States: []task.State{task.Queued, task.Running, task.WaitingApproval}, Limit: 1000})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, t := range ts {
		o := owner.Owner{PID: t.OwnerPID, Start: t.OwnerStart, Nonce: t.OwnerNonce}
		if alive(o) {
			continue
		}
		if _, err := s.Transition(ctx, t.ID, Update{To: task.Interrupted, Reason: "owning fusion process is gone; nothing is replayed automatically", From: []task.State{t.State}}); err != nil {
			if errors.Is(err, ErrStale) {
				continue
			}
			return out, err
		}
		_ = s.ReleaseSlot(ctx, t.ID)
		out = append(out, t.ID)
	}
	return out, nil
}

// DB exposes the handle for packages that own their own tables (checkpoints).
func (s *Store) DB() *sql.DB { return s.db }
