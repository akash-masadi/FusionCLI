package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"fusion/internal/controller"
	"fusion/internal/findings"
	"fusion/internal/packet"
	"fusion/internal/redact"
	"fusion/internal/store"
	"fusion/internal/task"
)

func openStore() (*store.Store, error) {
	path, err := store.DefaultPath()
	if err != nil {
		return nil, err
	}
	return store.Open(path)
}

func newTasksCmd(app *App) *cobra.Command {
	var all, watch bool
	var limit int
	var interval time.Duration
	cmd := &cobra.Command{
		Use:   "tasks",
		Short: "List Fusion tasks for this project (or --all)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			f := store.ListFilter{Limit: limit}
			if !all {
				if f.ProjectRoot, err = projectRoot("."); err != nil {
					return err
				}
			}
			if watch {
				return watchTasks(cmd, app, st, f, interval)
			}
			ts, err := st.List(cmd.Context(), f)
			if err != nil {
				return err
			}
			if app.JSON {
				if ts == nil {
					ts = []task.Task{}
				}
				return writeJSON(app.Stdout, ts)
			}
			fmt.Fprint(app.Stdout, renderTasks(ts))
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "list tasks from every project")
	cmd.Flags().IntVar(&limit, "limit", 20, "maximum tasks")
	cmd.Flags().BoolVar(&watch, "watch", false, "keep refreshing (redraws only when something changes; Ctrl-C to stop)")
	cmd.Flags().DurationVar(&interval, "interval", time.Second, "refresh interval for --watch")
	cmd.AddCommand(&cobra.Command{
		Use:   "show <task-id>",
		Short: "Show a task: packet, events, findings and execution receipt",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			t, err := st.Get(cmd.Context(), args[0])
			if errors.Is(err, store.ErrNotFound) {
				return exitf(ExitUsage, "unknown task %s", args[0])
			}
			if err != nil {
				return err
			}
			evs, _ := st.Events(cmd.Context(), t.ID)
			r, run := controller.Decoded(t)
			var pkt packet.Packet
			_ = json.Unmarshal([]byte(t.PacketJSON), &pkt)
			if app.JSON {
				return writeJSON(app.Stdout, map[string]any{"task": t, "events": evs, "result": r, "run": run, "packet_files": pkt.Files, "withheld": pkt.Omitted})
			}
			w := app.Stdout
			fmt.Fprintf(w, "task %s  %s → %s  state=%s attempt=%d\nproject: %s\nobjective: %s\n", t.ID, orDash(t.From), t.To, t.State, t.Attempt, t.ProjectRoot, t.Objective)
			if t.Reason != "" {
				fmt.Fprintf(w, "reason: %s %s\n", t.ErrorClass, t.Reason)
			}
			fmt.Fprintf(w, "packet %s:\n", short(t.PacketDigest))
			for _, f := range pkt.Files {
				fmt.Fprintf(w, "  + %s lines %d-%d sha256:%s\n", f.Path, f.StartLine, f.EndLine, short(f.SHA256))
			}
			for _, o := range pkt.Omitted {
				fmt.Fprintf(w, "  - %s withheld: %s\n", o.Path, o.Reason)
			}
			fmt.Fprintln(w, "events:")
			for _, e := range evs {
				if e.Kind == "state" {
					fmt.Fprintf(w, "  %s  %s → %s  %s\n", e.At.Local().Format("15:04:05"), orDash(string(e.From)), e.To, redact.OneLine(e.Text, 100))
				} else {
					fmt.Fprintf(w, "  %s  %-10s %s\n", e.At.Local().Format("15:04:05"), e.Kind, redact.OneLine(e.Text, 100))
				}
			}
			if r != nil {
				fmt.Fprintln(w)
				fmt.Fprint(w, findings.Render(*r))
			}
			if run != nil {
				fmt.Fprintf(w, "\nreceipt: route=%s model=%s apiKeySource=%s overage=%s duration=%s files_touched=0 tool_approvals=none\n",
					run.Billing.Route, orUnknown(run.Model), orUnknown(run.Billing.APIKeySource), orUnknown(run.Billing.Overage), run.Duration.Round(time.Millisecond))
				fmt.Fprintf(w, "usage: in=%d cached=%d out=%d (%s)\n", run.Usage.InputTokens, run.Usage.CachedInputTokens, run.Usage.OutputTokens, run.Usage.Source)
				if run.SessionRef != "" {
					fmt.Fprintf(w, "provider session: %s\n", run.SessionRef)
				}
			}
			return nil
		},
	})
	return cmd
}

func newCancelCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "cancel <task-id>",
		Short: "Cancel a task and stop its worker (from any terminal)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := app.loadConfig()
			if err != nil {
				return err
			}
			svc, closeSvc, err := app.service(app.controller(cfg), cfg.MaxWorkers)
			if err != nil {
				return err
			}
			defer closeSvc()
			start := time.Now()
			t, err := svc.Cancel(cmd.Context(), args[0])
			if errors.Is(err, store.ErrNotFound) {
				return exitf(ExitUsage, "unknown task %s", args[0])
			}
			if err != nil {
				return err
			}
			if !t.State.Terminal() {
				t, _ = svc.Wait(context.Background(), t.ID, 15*time.Second)
			}
			if app.JSON {
				return writeJSON(app.Stdout, map[string]any{"task": t, "latency_ms": time.Since(start).Milliseconds()})
			}
			fmt.Fprintf(app.Stdout, "task %s: %s (%s)\n", t.ID, t.State, time.Since(start).Round(time.Millisecond))
			if !t.State.Terminal() {
				return exitf(ExitFailure, "task %s still %s: its owner process will stop it when it next checks; if that process is gone, run `fusion tasks` to reconcile", t.ID, t.State)
			}
			return nil
		},
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

func age(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// watchTasks redraws the task table only when it changes. On a terminal the
// screen is cleared between frames; otherwise each changed frame is appended.
func watchTasks(cmd *cobra.Command, app *App, st *store.Store, f store.ListFilter, every time.Duration) error {
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if every < 200*time.Millisecond {
		every = 200 * time.Millisecond
	}
	tty := isTTY(os.Stdout) && app.Stdout == os.Stdout
	last := "\x00unset" // sentinel: the first frame always draws
	for {
		ts, err := st.List(ctx, f)
		if err != nil && ctx.Err() == nil {
			return err
		}
		frame := renderTasks(ts)
		if app.JSON {
			b, _ := json.Marshal(ts)
			frame = string(b) + "\n"
		}
		// Redraw only when task state changes, not when the AGE column ticks.
		sig := ""
		for _, t := range ts {
			sig += t.ID + string(t.State) + t.Reason + t.UpdatedAt.String() + ";"
		}
		if sig != last {
			if tty && !app.JSON {
				fmt.Fprint(app.Stdout, "\033[H\033[2J")
				fmt.Fprintf(app.Stdout, "fusion tasks — %s (Ctrl-C to stop)\n", time.Now().Format("15:04:05"))
			}
			fmt.Fprint(app.Stdout, frame)
			last = sig
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(every):
		}
	}
}
