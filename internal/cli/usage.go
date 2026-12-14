package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"fusion/internal/provider"
	"fusion/internal/provider/codex"
	"fusion/internal/store"
	"fusion/internal/task"
)

func newUsageCmd(app *App) *cobra.Command {
	var days int
	var offline bool
	cmd := &cobra.Command{
		Use:   "usage [--days N] [--offline]",
		Short: "Show provider-reported usage, quota windows and metered estimates (unknowns are shown as unknown)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := app.loadConfig()
			if err != nil {
				return err
			}
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			since := time.Now().UTC().AddDate(0, 0, -(days - 1)).Format("2006-01-02")
			sums, err := st.Usage(cmd.Context(), since)
			if err != nil {
				return err
			}
			// Claude windows: from the latest completed Claude run (provider-reported at that time).
			var claudeWin []provider.QuotaWindow
			var claudeAt time.Time
			if ts, err := st.List(cmd.Context(), store.ListFilter{States: []task.State{task.Completed}, Limit: 200}); err == nil {
				for _, t := range ts {
					if t.To != "claude" {
						continue
					}
					var run provider.RunResult
					if json.Unmarshal([]byte(t.RunJSON), &run) == nil && len(run.Billing.Windows) > 0 {
						claudeWin, claudeAt = run.Billing.Windows, t.UpdatedAt
						break
					}
				}
			}
			codexInfo := map[string]any{"status": "skipped (--offline)"}
			if !offline {
				if cx, ok := app.controller(cfg).Agents["codex"].(*codex.Agent); ok {
					ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
					pr, err := cx.Account(ctx, app.Env, "")
					cancel()
					if err != nil {
						codexInfo = map[string]any{"status": "unavailable: " + err.Error()}
					} else {
						codexInfo = map[string]any{"status": "provider-reported now", "plan": pr.Account.PlanType, "primary_used_percent": pr.Limits.PrimaryPct,
							"primary_window_mins": pr.Limits.PrimaryMins, "secondary_used_percent": pr.Limits.SecondaryPct, "secondary_window_mins": pr.Limits.SecondaryMins,
							"has_credits": pr.Limits.HasCredits, "limit_reached": pr.Limits.ReachedType}
					}
				}
			}
			if app.JSON {
				return writeJSON(app.Stdout, map[string]any{"since": since, "routes": sums, "claude_windows": claudeWin, "claude_windows_at": claudeAt, "codex": codexInfo,
					"metered_caps": cfg.Metered})
			}
			w := app.Stdout
			fmt.Fprintf(w, "usage since %s (tokens are provider-reported; costs are estimates, never invoices)\n", since)
			if len(sums) == 0 {
				fmt.Fprintln(w, "  no recorded runs")
			}
			for _, s := range sums {
				cost := "n/a (subscription: plan allowance, not billed per token)"
				if s.Billing == "metered" {
					cost = fmt.Sprintf("~$%.4f estimated (+$%.4f reserved)", s.EstimatedUSD, s.Reserved)
				}
				fmt.Fprintf(w, "  %-36s %3d task(s)  in=%d cached=%d out=%d  %s\n", s.Route, s.Tasks, s.Input, s.Cached, s.Output, cost)
			}
			fmt.Fprintln(w, "\nquota windows:")
			if len(claudeWin) == 0 {
				fmt.Fprintln(w, "  claude: unknown (no completed Claude run has reported rate-limit windows yet)")
			}
			for _, q := range claudeWin {
				fmt.Fprintf(w, "  claude %-10s %3.0f%% used (reported %s)\n", q.Name, q.UsedPercent, claudeAt.Local().Format("15:04"))
			}
			if codexInfo["plan"] != nil {
				fmt.Fprintf(w, "  codex  %vm window %v%% used, %vm window %v%% used (plan %v, credits=%v)\n", codexInfo["primary_window_mins"], codexInfo["primary_used_percent"],
					codexInfo["secondary_window_mins"], codexInfo["secondary_used_percent"], codexInfo["plan"], codexInfo["has_credits"])
			} else {
				fmt.Fprintf(w, "  codex: %v\n", codexInfo["status"])
			}
			if cfg.Metered.DailyUSDCap > 0 {
				fmt.Fprintf(w, "\nmetered caps: per task $%.4f, daily $%.4f (Fusion-side estimates; the provider cannot enforce them)\n", cfg.Metered.PerTaskUSDCap, cfg.Metered.DailyUSDCap)
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&days, "days", 7, "number of days to summarize")
	cmd.Flags().BoolVar(&offline, "offline", false, "skip the Codex limit read (network, no inference)")
	return cmd
}
