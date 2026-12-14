package store

import (
	"context"
	"fmt"
	"time"
)

// Export returns every row Fusion keeps for the selected tasks (all if empty),
// for local export. No credentials exist in the database to export.
func (s *Store) Export(ctx context.Context, taskID string) (map[string]any, error) {
	out := map[string]any{"exported_at": now(), "schema_version": 0}
	if v, err := s.SchemaVersion(); err == nil {
		out["schema_version"] = v
	}
	q := func(name, query string, args ...any) error {
		rows, err := s.db.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		cols, _ := rows.Columns()
		var list []map[string]any
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				return err
			}
			m := map[string]any{}
			for i, c := range cols {
				if b, ok := vals[i].([]byte); ok {
					m[c] = string(b)
				} else {
					m[c] = vals[i]
				}
			}
			list = append(list, m)
		}
		out[name] = list
		return rows.Err()
	}
	where, args := "", []any{}
	if taskID != "" {
		where, args = " WHERE task_id=?", []any{taskID}
	}
	taskWhere := ""
	if taskID != "" {
		taskWhere = " WHERE id=?"
	}
	for _, x := range []struct{ name, query string }{
		{"tasks", "SELECT * FROM tasks" + taskWhere},
		{"task_events", "SELECT * FROM task_events" + where},
		{"checkpoints", "SELECT * FROM checkpoints" + where},
		{"usage", "SELECT * FROM usage" + where},
	} {
		if err := q(x.name, x.query, args...); err != nil {
			return nil, err
		}
	}
	if taskID == "" {
		if err := q("worktrees", "SELECT * FROM worktrees"); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// DeleteResult counts removed rows.
type DeleteResult struct {
	Tasks, Events, Checkpoints, Usage int64
}

// Delete removes terminal tasks (one id, or older than a cutoff, or all) with
// their events, checkpoints and usage, then compacts the database file and
// truncates the WAL so deleted content does not linger on disk. Running and
// queued tasks are never deleted.
func (s *Store) Delete(ctx context.Context, taskID string, olderThan time.Duration, all bool) (DeleteResult, error) {
	var res DeleteResult
	var sel string
	var args []any
	switch {
	case taskID != "":
		sel, args = "SELECT id FROM tasks WHERE id=? AND state IN ('completed','failed','cancelled','interrupted','rate_limited')", []any{taskID}
	case olderThan > 0:
		sel, args = "SELECT id FROM tasks WHERE updated_at < ? AND state IN ('completed','failed','cancelled','interrupted','rate_limited')", []any{time.Now().Add(-olderThan).UTC().Format(time.RFC3339Nano)}
	case all:
		sel = "SELECT id FROM tasks WHERE state IN ('completed','failed','cancelled','interrupted','rate_limited')"
	default:
		return res, fmt.Errorf("choose --task, --older-than or --all")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, x := range []struct {
		table string
		n     *int64
	}{{"task_events", &res.Events}, {"checkpoints", &res.Checkpoints}, {"usage", &res.Usage}} {
		r, err := tx.ExecContext(ctx, "DELETE FROM "+x.table+" WHERE task_id IN ("+sel+")", args...)
		if err != nil {
			return res, err
		}
		*x.n, _ = r.RowsAffected()
	}
	if all {
		r, err := tx.ExecContext(ctx, "DELETE FROM checkpoints")
		if err != nil {
			return res, err
		}
		n, _ := r.RowsAffected()
		res.Checkpoints += n
	}
	r, err := tx.ExecContext(ctx, "DELETE FROM tasks WHERE id IN ("+sel+")", args...)
	if err != nil {
		return res, err
	}
	res.Tasks, _ = r.RowsAffected()
	if err := tx.Commit(); err != nil {
		return res, err
	}
	_, _ = s.db.ExecContext(ctx, "VACUUM")
	_, _ = s.db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	return res, nil
}
