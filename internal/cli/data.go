package cli

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"fusion/internal/redact"
	"fusion/internal/task"
)

func newDataCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "data", Short: "Export or delete Fusion's local records (tasks, events, checkpoints, usage)"}
	var taskID, out string
	export := &cobra.Command{
		Use: "export [--task ID] [--out FILE]", Short: "Export local records as JSON (nothing leaves the machine)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			data, err := st.Export(cmd.Context(), taskID)
			if err != nil {
				return err
			}
			if out == "" {
				return writeJSON(app.Stdout, data)
			}
			f, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				return err
			}
			defer f.Close()
			if err := writeJSON(f, data); err != nil {
				return err
			}
			fmt.Fprintf(app.Stderr, "exported to %s (mode 0600)\n", out)
			return nil
		},
	}
	export.Flags().StringVar(&taskID, "task", "", "only this task")
	export.Flags().StringVar(&out, "out", "", "write to a file instead of stdout")
	var olderThan string
	var all, yes bool
	del := &cobra.Command{
		Use: "delete (--task ID | --older-than 30d | --all) [--yes]", Short: "Delete finished tasks and their events, checkpoints and usage; compacts the database", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var d time.Duration
			if olderThan != "" {
				s := olderThan
				if strings.HasSuffix(s, "d") {
					var n int
					if _, err := fmt.Sscanf(strings.TrimSuffix(s, "d"), "%d", &n); err != nil || n <= 0 {
						return exitf(ExitUsage, "invalid --older-than %q", olderThan)
					}
					d = time.Duration(n) * 24 * time.Hour
				} else if dd, err := time.ParseDuration(s); err == nil && dd > 0 {
					d = dd
				} else {
					return exitf(ExitUsage, "invalid --older-than %q (use e.g. 30d or 12h)", olderThan)
				}
			}
			if all && !yes {
				return exitf(ExitUsage, "--all deletes every finished task: add --yes to confirm")
			}
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			r, err := st.Delete(cmd.Context(), taskID, d, all)
			if err != nil {
				return exitf(ExitUsage, "%v", err)
			}
			if app.JSON {
				return writeJSON(app.Stdout, r)
			}
			fmt.Fprintf(app.Stdout, "deleted %d task(s), %d event(s), %d checkpoint(s), %d usage row(s); database compacted. Running/queued tasks are never deleted.\n", r.Tasks, r.Events, r.Checkpoints, r.Usage)
			return nil
		},
	}
	del.Flags().StringVar(&taskID, "task", "", "delete one finished task")
	del.Flags().StringVar(&olderThan, "older-than", "", "delete finished tasks older than this (e.g. 30d, 12h)")
	del.Flags().BoolVar(&all, "all", false, "delete every finished task and all checkpoints")
	del.Flags().BoolVar(&yes, "yes", false, "confirm --all")
	cmd.AddCommand(export, del)
	return cmd
}

// renderTasks is shared by `tasks` and `tasks --watch`.
func renderTasks(ts []task.Task) string {
	if len(ts) == 0 {
		return "no tasks\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%-16s %-6s→%-8s %-9s %-16s %-6s %s\n", "ID", "FROM", "TO", "KIND", "STATE", "AGE", "OBJECTIVE / REASON")
	for _, t := range ts {
		line := t.Objective
		if t.State != task.Completed && t.Reason != "" {
			line += "  [" + t.Reason + "]"
		}
		fmt.Fprintf(&b, "%-16s %-6s→%-8s %-9s %-16s %-6s %s\n", t.ID, orDash(t.From), t.To, t.Kind, t.State, age(t.CreatedAt), redact.OneLine(line, 80))
	}
	return b.String()
}
