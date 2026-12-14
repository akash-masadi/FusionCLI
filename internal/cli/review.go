package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"fusion/internal/config"
	"fusion/internal/controller"
	"fusion/internal/findings"
	"fusion/internal/gitx"
	"fusion/internal/provider"
	"fusion/internal/redact"
	"fusion/internal/task"
)

func newReviewCmd(app *App) *cobra.Command {
	var (
		agent, base, objective string
		files                  []string
		yes                    bool
	)
	cmd := &cobra.Command{
		Use:   "review --agent claude|codex --base main",
		Short: "Have another agent review your changes against a base branch (read-only, structured findings)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root, err := projectRoot(".")
			if err != nil {
				return err
			}
			cfg, err := app.loadConfig()
			if err != nil {
				return err
			}
			eff, err := config.Resolve(cfg, root)
			if err != nil {
				return exitf(ExitUsage, "%v", err)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			diff, err := gitx.DiffBase(ctx, root, base)
			if err != nil {
				return exitf(ExitUsage, "%v", err)
			}
			changed, _ := gitx.ChangedFiles(ctx, root, base)
			if strings.TrimSpace(diff) == "" && len(files) == 0 {
				return exitf(ExitUsage, "no changes between %s and the working tree", base)
			}
			if objective == "" {
				objective = fmt.Sprintf("Review the changes against %s for correctness, regressions, security issues and missing tests. Report only concrete, evidenced problems.", base)
			}
			req := controller.DelegateRequest{To: agent, Root: root, Paths: append(changed, files...), Objective: objective, Kind: "review", Diff: diff,
				Profile: provider.WorkerProfile(eff.WorkerProfile), Deny: eff.Denied, MaxFileBytes: eff.MaxFileBytes, ExpectPlan: expectPlan(eff, agent), Timeout: 10 * time.Minute}
			return runDelegation(ctx, app, cfg, req, yes, cfg.MaxWorkers, nil)
		},
	}
	f := cmd.Flags()
	f.StringVar(&agent, "agent", "", "reviewing agent (claude|codex)")
	f.StringVar(&base, "base", "main", "base branch or commit (merge-base with HEAD is used)")
	f.StringVar(&objective, "objective", "", "custom review objective")
	f.StringArrayVar(&files, "file", nil, "extra file to include (repeatable)")
	f.BoolVar(&yes, "yes", false, "send without the interactive confirmation")
	_ = cmd.MarkFlagRequired("agent")
	return cmd
}

// runDelegation is the shared preview → confirm → submit → wait → report path.
func runDelegation(ctx context.Context, app *App, cfg config.Config, req controller.DelegateRequest, yes bool, maxWorkers int, report func(task.Task) error) error {
	ctl := app.controller(cfg)
	prep, err := ctl.Prepare(ctx, req)
	if ctx.Err() != nil {
		return &ExitError{Code: ExitCancelled, Err: fmt.Errorf("cancelled before anything was sent")}
	}
	if err != nil {
		return exitf(ExitUsage, "%v", err)
	}
	printPreview(app, prep)
	if !prep.Verdict.Allowed {
		return &controller.BlockedError{Verdict: prep.Verdict}
	}
	if len(prep.Packet.Files) == 0 && prep.Packet.Diff == "" && req.Kind != "change" {
		return exitf(ExitUsage, "nothing to send: no file or diff passed policy")
	}
	if !yes {
		ok, err := confirm(app, fmt.Sprintf("Send this packet to %s via %s? [y/N] ", req.To, prep.Verdict.Route))
		if err != nil {
			return err
		}
		if !ok {
			return exitf(ExitCancelled, "not sent")
		}
	}
	svc, closeSvc, err := app.service(ctl, maxWorkers)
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
	fmt.Fprintf(app.Stderr, "task %s submitted\n", res.Task.ID)
	t, err := waitTask(ctx, svc, res.Task.ID, app)
	if err != nil {
		return err
	}
	if report != nil && t.State == task.Completed {
		return report(t)
	}
	return reportTask(app, t, prep)
}

func newDebateCmd(app *App) *cobra.Command {
	var (
		files      []string
		settle     string
		noCritique bool
		yes        bool
	)
	cmd := &cobra.Command{
		Use:   "debate \"question\" [--file F]... [--settle \"test command\"]",
		Short: "Ask Claude and Codex the same question from the same frozen input, then one critique round",
		Long: "Both agents receive an identical packet and answer blind. Then each critiques the other once.\n" +
			"Fusion reports both positions, assumptions, risks, disagreements and the tests that would settle them; it never picks a winner.\n" +
			"--settle runs a reproducible command in the project and reports its result as evidence.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := projectRoot(".")
			if err != nil {
				return err
			}
			cfg, err := app.loadConfig()
			if err != nil {
				return err
			}
			eff, err := config.Resolve(cfg, root)
			if err != nil {
				return exitf(ExitUsage, "%v", err)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			ctl := app.controller(cfg)
			agents := []string{"claude", "codex"}
			// Preview once: both agents get exactly this packet.
			var previewed *controller.Prepared
			for _, a := range agents {
				p, err := ctl.Prepare(ctx, controller.DelegateRequest{To: a, Root: root, Paths: files, Objective: args[0], Kind: "proposal",
					Profile: provider.WorkerProfile(eff.WorkerProfile), Deny: eff.Denied, MaxFileBytes: eff.MaxFileBytes, ExpectPlan: expectPlan(eff, a)})
				if err != nil {
					return exitf(ExitUsage, "%v", err)
				}
				if previewed == nil {
					previewed = p
					printPreview(app, p)
				} else {
					fmt.Fprintf(app.Stderr, "destination: %s   route: %s   billing: %s   (same packet %s)\n", a, p.Verdict.Route, p.Verdict.Billing, short(p.Packet.Digest))
				}
				if !p.Verdict.Allowed {
					return &controller.BlockedError{Verdict: p.Verdict}
				}
			}
			calls := 4
			if noCritique {
				calls = 2
			}
			if !yes {
				ok, err := confirm(app, fmt.Sprintf("Run the debate (%d subscription calls: 2 per agent)? [y/N] ", calls))
				if err != nil {
					return err
				}
				if !ok {
					return exitf(ExitCancelled, "not run")
				}
			}
			workers := cfg.MaxWorkers
			if workers < 2 {
				workers = 2 // ADR-008: CLI debate may run two workers (no lead session is bound)
			}
			svc, closeSvc, err := app.service(ctl, workers)
			if err != nil {
				return err
			}
			defer closeSvc()
			svc.OnEvent = func(id string, e provider.Event) {
				if e.Kind == "start" || e.Kind == "done" {
					fmt.Fprintf(app.Stderr, "  [%s] %s %s\n", e.At.Format("15:04:05"), id, redact.OneLine(e.Text, 120))
				}
			}
			res, err := svc.Debate(context.WithoutCancel(ctx), controller.DebateRequest{Root: root, Paths: files, Question: args[0], Agents: agents,
				Profile: provider.WorkerProfile(eff.WorkerProfile), Deny: eff.Denied, MaxFileBytes: eff.MaxFileBytes, Critique: !noCritique, Timeout: 10 * time.Minute},
				func(p string) { fmt.Fprintln(app.Stderr, "── "+p) })
			if err != nil {
				return err
			}
			var settled map[string]any
			if settle != "" {
				settled = runSettle(ctx, root, settle)
			}
			if app.JSON {
				return writeJSON(app.Stdout, map[string]any{"debate": res, "settle": settled})
			}
			w := app.Stdout
			fmt.Fprintf(w, "debate %s  packet %s (identical for both agents)\nquestion: %s\n\n== Round 1: independent proposals ==\n", res.ID, short(res.PacketDigest), res.Question)
			for _, e := range res.Proposals {
				printEntry(w, e)
			}
			if len(res.Critiques) > 0 {
				fmt.Fprintln(w, "\n== Round 2: critiques ==")
				for _, e := range res.Critiques {
					printEntry(w, e)
				}
			}
			fmt.Fprintln(w, "\n== Unresolved / how to settle ==")
			for _, e := range append(append([]controller.DebateEntry{}, res.Proposals...), res.Critiques...) {
				if e.Opinion != nil && e.Opinion.TestToSettle != "" {
					fmt.Fprintf(w, "  - %s: %s\n", e.Agent, e.Opinion.TestToSettle)
				}
			}
			if settled != nil {
				fmt.Fprintf(w, "\nsettle command %q exited %v in %v\n%s\n", settle, settled["exit"], settled["duration"], settled["output_tail"])
			}
			fmt.Fprintln(w, "\nFusion does not pick a winner; disagreements above are preserved as-is.")
			return nil
		},
	}
	f := cmd.Flags()
	f.StringArrayVar(&files, "file", nil, "file to include in the frozen packet (repeatable)")
	f.StringVar(&settle, "settle", "", "command to run in the project afterwards as evidence (e.g. a benchmark or test)")
	f.BoolVar(&noCritique, "no-critique", false, "skip the critique round")
	f.BoolVar(&yes, "yes", false, "run without the interactive confirmation")
	return cmd
}

func printEntry(w interface{ Write([]byte) (int, error) }, e controller.DebateEntry) {
	if e.Opinion == nil {
		fmt.Fprintf(w, "[%s] task %s %s: %s\n", e.Agent, e.TaskID, e.State, e.Error)
		return
	}
	fmt.Fprintf(w, "%s  (task %s)\n", strings.TrimRight(findings.RenderOpinion(e.Agent, *e.Opinion), "\n"), e.TaskID)
}

func runSettle(ctx context.Context, root, command string) map[string]any {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	start := time.Now()
	c := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	c.Dir = root
	out, err := c.CombinedOutput()
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		code = -1
	}
	tail := string(out)
	if len(tail) > 1500 {
		tail = tail[len(tail)-1500:]
	}
	return map[string]any{"exit": code, "duration": time.Since(start).Round(time.Millisecond).String(), "output_tail": redact.Terminal(tail)}
}
