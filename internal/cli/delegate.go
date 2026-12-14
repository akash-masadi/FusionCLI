package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"fusion/internal/config"
	"fusion/internal/controller"
	"fusion/internal/findings"
	"fusion/internal/policy"
	"fusion/internal/provider"
	"fusion/internal/redact"
	"fusion/internal/task"
)

func newDelegateCmd(app *App) *cobra.Command {
	var (
		from, to, root, model, profile string
		files                          []string
		readOnly, yes, preview, write  bool
		worktreeName                   string
		timeout                        time.Duration
	)
	cmd := &cobra.Command{
		Use:   "delegate [flags] \"objective\"",
		Short: "Ask another agent for a bounded, read-only review and return structured findings",
		Example: `  fusion delegate --to claude --read-only --file src/paginate.js --file test/paginate.test.js "Find the failing boundary"
  fusion delegate --from claude --to codex --read-only --preview --file src/paginate.js "Find the failing boundary"`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if write {
				if readOnly {
					return exitf(ExitUsage, "choose either --read-only or --write")
				}
				return delegateWrite(cmd.Context(), app, to, worktreeName, args[0], model, timeout, yes)
			}
			if !readOnly {
				return exitf(ExitUsage, "pass --read-only for a review, or --write --worktree NAME for a change in a Fusion worktree")
			}
			if root == "" {
				var err error
				if root, err = projectRoot("."); err != nil {
					return exitf(ExitUsage, "cannot determine project root: %v", err)
				}
			}
			cfg, err := app.loadConfig()
			if err != nil {
				return err
			}
			eff, err := config.Resolve(cfg, root)
			if err != nil {
				return exitf(ExitUsage, "%v", err)
			}
			if m, found, _ := config.LoadManifest(root); found && len(m.Allow) > 0 && !containsStr(m.Allow, to) {
				return &controller.BlockedError{Verdict: policy.Block("", policy.BillingUnknown, "project fusion.toml does not allow destination "+to, "")}
			}
			if profile == "" {
				profile = eff.WorkerProfile
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			ctl := app.controller(cfg)
			req := controller.DelegateRequest{
				From: from, To: to, Root: root, Paths: files, Objective: args[0],
				Profile: provider.WorkerProfile(profile), Timeout: timeout, Model: model,
				Deny: eff.Denied, MaxFileBytes: eff.MaxFileBytes, ExpectPlan: expectPlan(eff, to),
			}
			prep, err := ctl.Prepare(ctx, req)
			if ctx.Err() != nil {
				return &ExitError{Code: ExitCancelled, Err: fmt.Errorf("cancelled before anything was sent")}
			}
			if err != nil {
				return exitf(ExitUsage, "%v", err)
			}
			printPreview(app, prep)
			if preview {
				if app.JSON {
					return writeJSON(app.Stdout, map[string]any{"packet": prep.Packet, "verdict": prep.Verdict, "notes": prep.Notes})
				}
				return nil
			}
			if !prep.Verdict.Allowed {
				return &controller.BlockedError{Verdict: prep.Verdict}
			}
			if len(prep.Packet.Files) == 0 && prep.Packet.Diff == "" {
				return exitf(ExitUsage, "nothing to send: no file passed policy (see withheld list above)")
			}
			if !yes {
				ok, err := confirm(app, fmt.Sprintf("Send this packet to %s via %s? [y/N] ", to, prep.Verdict.Route))
				if err != nil {
					return err
				}
				if !ok {
					return exitf(ExitCancelled, "not sent")
				}
			}
			svc, closeSvc, err := app.service(ctl, cfg.MaxWorkers)
			if err != nil {
				return err
			}
			defer closeSvc()
			svc.OnEvent = func(_ string, e provider.Event) {
				fmt.Fprintf(app.Stderr, "  [%s] %s %s\n", e.At.Format("15:04:05"), e.Kind, redact.OneLine(e.Text, 200))
			}
			res, err := svc.Submit(context.WithoutCancel(ctx), req, "")
			if err != nil {
				if errors.Is(err, controller.ErrEmptyPacket) {
					return exitf(ExitUsage, "%v", err)
				}
				return err
			}
			if res.Existed {
				fmt.Fprintf(app.Stderr, "note: identical request already exists as task %s (%s)\n", res.Task.ID, res.Task.State)
			} else {
				fmt.Fprintf(app.Stderr, "task %s submitted\n", res.Task.ID)
			}
			t, err := waitTask(ctx, svc, res.Task.ID, app)
			if err != nil {
				return err
			}
			return reportTask(app, t, prep)
		},
	}
	f := cmd.Flags()
	f.StringVar(&from, "from", "", "lead agent making the request (claude|codex); informational, prevents self-delegation")
	f.StringVar(&to, "to", "", "worker agent (claude|codex)")
	f.StringArrayVar(&files, "file", nil, "file to include, relative to the project root; optional line range path:START-END (repeatable)")
	f.StringVar(&root, "root", "", "project root (default: git top-level of the current directory)")
	f.BoolVar(&readOnly, "read-only", false, "worker may not modify anything (required)")
	f.BoolVar(&yes, "yes", false, "send without the interactive confirmation (the preview is still printed)")
	f.BoolVar(&preview, "preview", false, "show what would be sent and the billing verdict, then exit (no inference)")
	f.DurationVar(&timeout, "timeout", 10*time.Minute, "worker deadline")
	f.StringVar(&model, "model", "", "model override passed to the worker CLI")
	f.StringVar(&profile, "profile", "", "worker profile: isolated | native-readonly (default from trust config, else isolated)")
	f.BoolVar(&write, "write", false, "let the worker edit files, only inside --worktree (never your checkout)")
	f.StringVar(&worktreeName, "worktree", "", "Fusion worktree for --write (see `fusion worktree add`)")
	_ = cmd.MarkFlagRequired("to")
	return cmd
}

func expectPlan(eff config.Effective, to string) string {
	if to == "claude" {
		return eff.ClaudePlan
	}
	return ""
}

func containsStr(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// waitTask waits for a terminal-ish state; Ctrl-C cancels the task.
func waitTask(ctx context.Context, svc *controller.Service, id string, app *App) (task.Task, error) {
	for {
		t, err := svc.Wait(ctx, id, time.Hour)
		if ctx.Err() != nil {
			fmt.Fprintln(app.Stderr, "cancelling…")
			if _, cerr := svc.Cancel(context.Background(), id); cerr != nil {
				return t, cerr
			}
			t, _ = svc.Wait(context.Background(), id, 10*time.Second)
			return t, &ExitError{Code: ExitCancelled, Err: fmt.Errorf("task %s %s; worker stopped", id, t.State)}
		}
		if err != nil {
			return t, err
		}
		if t.State != task.Queued && t.State != task.Running {
			return t, nil
		}
	}
}

func reportTask(app *App, t task.Task, prep *controller.Prepared) error {
	r, run := controller.Decoded(t)
	if app.JSON {
		out := map[string]any{"task": t, "result": r, "run": run}
		if prep != nil {
			out["packet"] = prep.Packet
			out["verdict"] = prep.Verdict
		}
		if err := writeJSON(app.Stdout, out); err != nil {
			return err
		}
	} else if t.State == task.Completed && r != nil {
		fmt.Fprint(app.Stdout, findings.Render(*r))
		if run != nil {
			fmt.Fprintf(app.Stdout, "\nreceipt: task=%s agent=%s route=%s model=%s apiKeySource=%s overage=%s packet=%s duration=%s files_touched=0\n",
				t.ID, t.To, run.Billing.Route, orUnknown(run.Model), orUnknown(run.Billing.APIKeySource), orUnknown(run.Billing.Overage), t.PacketDigest[:12], run.Duration.Round(time.Millisecond))
			for _, w := range run.Billing.Windows {
				fmt.Fprintf(app.Stdout, "quota: %s %.0f%% used (provider-reported)\n", w.Name, w.UsedPercent)
			}
		}
	}
	switch t.State {
	case task.Completed:
		return nil
	case task.Cancelled:
		return &ExitError{Code: ExitCancelled, Err: fmt.Errorf("task %s cancelled", t.ID)}
	case task.Failed:
		if t.ErrorClass == "policy_blocked" {
			return &ExitError{Code: ExitBlocked, Err: fmt.Errorf("task %s blocked: %s", t.ID, t.Reason)}
		}
		return &ExitError{Code: ExitProvider, Err: fmt.Errorf("task %s failed (%s): %s", t.ID, t.ErrorClass, t.Reason)}
	default:
		msg := fmt.Sprintf("task %s %s (%s): %s", t.ID, t.State, t.ErrorClass, t.Reason)
		if !t.RetryAfter.IsZero() {
			msg += "; retry after " + t.RetryAfter.Local().Format(time.RFC3339)
		}
		return &ExitError{Code: ExitProvider, Err: errors.New(msg)}
	}
}

func printPreview(app *App, p *controller.Prepared) {
	w := app.Stderr
	fmt.Fprintf(w, "── fusion preview ──\ndestination: %s   route: %s   billing: %s\n", p.Request.To, p.Verdict.Route, p.Verdict.Billing)
	fmt.Fprint(w, p.Packet.Preview())
	for _, n := range p.Notes {
		fmt.Fprintf(w, "note: %s\n", n)
	}
	if p.Verdict.Allowed {
		fmt.Fprintf(w, "policy: allowed (%s)\n", p.Verdict.Reason)
	} else {
		fmt.Fprintf(w, "policy: BLOCKED: %s\n", p.Verdict.Reason)
		if p.Verdict.Hint != "" {
			fmt.Fprintf(w, "hint: %s\n", p.Verdict.Hint)
		}
	}
	fmt.Fprintln(w, "────────────────────")
}

func confirm(app *App, prompt string) (bool, error) {
	if !isTTY(app.Stdin) {
		return false, exitf(ExitBlocked, "confirmation required: re-run with --yes after reviewing the preview (stdin is not a terminal)")
	}
	fmt.Fprint(app.Stderr, prompt)
	line, err := bufio.NewReader(app.Stdin).ReadString('\n')
	if err != nil {
		return false, nil
	}
	a := strings.ToLower(strings.TrimSpace(line))
	return a == "y" || a == "yes", nil
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

// delegateWrite runs a change task inside a Fusion-owned worktree.
func delegateWrite(ctx context.Context, app *App, to, wtName, objective, model string, timeout time.Duration, yes bool) error {
	if wtName == "" {
		return exitf(ExitUsage, "--write requires --worktree NAME: writers never edit your checkout (create one with `fusion worktree add`)")
	}
	m, st, err := worktreeManager()
	if err != nil {
		return err
	}
	w, err := m.Get(ctx, "", wtName)
	st.Close()
	if err != nil {
		return exitf(ExitUsage, "%v", err)
	}
	if w.Owner != "" && w.Owner != to {
		return exitf(ExitUsage, "worktree %s is owned by %s, not %s", w.Name, w.Owner, to)
	}
	if _, _, r, err := resolveRepo(ctx, w.RepoRoot); err == nil && r != nil && r.Policy == "read" {
		return exitf(ExitBlocked, "repo %s is read-only in the workspace manifest", r.Name)
	}
	cfg, err := app.loadConfig()
	if err != nil {
		return err
	}
	eff, err := config.Resolve(cfg, w.RepoRoot)
	if err != nil {
		return exitf(ExitUsage, "%v", err)
	}
	var cons []string
	if len(w.Owns) > 0 {
		cons = append(cons, "Owned files (the only files you may edit or create): "+strings.Join(w.Owns, ", "))
	}
	var paths []string
	for _, o := range w.Owns {
		if fi, err := os.Lstat(filepath.Join(w.Path, filepath.FromSlash(o))); err == nil && fi.Mode().IsRegular() {
			paths = append(paths, o)
		}
	}
	sctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	req := controller.DelegateRequest{From: "", To: to, Root: w.Path, Paths: paths, Objective: objective, Kind: "change",
		Profile: provider.Write, WorkDir: w.Path, Constraints: cons, Timeout: timeout, Model: model, Deny: eff.Denied, ExpectPlan: expectPlan(eff, to)}
	m2, st2, err := worktreeManager()
	if err != nil {
		return err
	}
	defer st2.Close()
	return runDelegation(sctx, app, cfg, req, yes, cfg.MaxWorkers, func(t task.Task) error { return printChangeTask(app, t, m2, w) })
}
