package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrBudget is returned when a reservation would exceed a cap.
var ErrBudget = errors.New("budget cap would be exceeded")

func today() string { return time.Now().UTC().Format("2006-01-02") }

// Reserve records a worst-case cost reservation for a metered task, atomically
// checking the per-task and daily caps (reservations of concurrent tasks count).
func (s *Store) Reserve(ctx context.Context, taskID, route string, estimate, perTaskCap, dailyCap float64) error {
	if perTaskCap > 0 && estimate > perTaskCap {
		return fmt.Errorf("%w: estimated $%.4f exceeds per-task cap $%.4f", ErrBudget, estimate, perTaskCap)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var spent float64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(CASE WHEN settled=1 THEN estimated_usd ELSE reserved_usd END),0) FROM usage WHERE day=? AND billing='metered'`, today()).Scan(&spent); err != nil {
		return err
	}
	if dailyCap > 0 && spent+estimate > dailyCap {
		return fmt.Errorf("%w: today $%.4f + estimated $%.4f exceeds daily cap $%.4f", ErrBudget, spent, estimate, dailyCap)
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO usage(task_id,route,day,billing,reserved_usd,created_at) VALUES(?,?,?,'metered',?,?)`,
		taskID, route, today(), estimate, now()); err != nil {
		return err
	}
	return tx.Commit()
}

// UsageRecord is provider-reported (tokens) and estimated (cost) usage.
type UsageRecord struct {
	TaskID, Route, Billing, Source string
	Input, Cached, Output          int64
	EstimatedUSD                   float64
}

// Settle records actual usage for a task (replacing any reservation).
func (s *Store) Settle(ctx context.Context, u UsageRecord) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO usage(task_id,route,day,billing,estimated_usd,input_tokens,cached_tokens,output_tokens,source,settled,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,1,?)
		ON CONFLICT(task_id) DO UPDATE SET estimated_usd=excluded.estimated_usd, input_tokens=excluded.input_tokens, cached_tokens=excluded.cached_tokens,
		output_tokens=excluded.output_tokens, source=excluded.source, settled=1`,
		u.TaskID, u.Route, today(), u.Billing, u.EstimatedUSD, u.Input, u.Cached, u.Output, u.Source, now())
	return err
}

// ReleaseReservation drops an unsettled reservation (task failed before usage).
func (s *Store) ReleaseReservation(ctx context.Context, taskID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM usage WHERE task_id=? AND settled=0`, taskID)
	return err
}

// UsageSummary aggregates usage per route for a day range.
type UsageSummary struct {
	Route        string  `json:"route"`
	Billing      string  `json:"billing"`
	Tasks        int     `json:"tasks"`
	Input        int64   `json:"input_tokens"`
	Cached       int64   `json:"cached_input_tokens"`
	Output       int64   `json:"output_tokens"`
	EstimatedUSD float64 `json:"estimated_usd"`
	Reserved     float64 `json:"open_reservations_usd"`
}

// Usage summarizes usage since the given day (inclusive, YYYY-MM-DD).
func (s *Store) Usage(ctx context.Context, sinceDay string) ([]UsageSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT route, billing, COUNT(*), SUM(input_tokens), SUM(cached_tokens), SUM(output_tokens), SUM(estimated_usd),
		SUM(CASE WHEN settled=0 THEN reserved_usd ELSE 0 END) FROM usage WHERE day>=? GROUP BY route, billing ORDER BY route`, sinceDay)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UsageSummary
	for rows.Next() {
		var u UsageSummary
		if err := rows.Scan(&u.Route, &u.Billing, &u.Tasks, &u.Input, &u.Cached, &u.Output, &u.EstimatedUSD, &u.Reserved); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
