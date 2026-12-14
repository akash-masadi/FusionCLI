package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"fusion/internal/controller"
	"fusion/internal/findings"
	"fusion/internal/policy"
	"fusion/internal/provider"
	"fusion/internal/redact"
)

type delegateOutput struct {
	Packet  any                `json:"packet"`
	Verdict policy.Verdict     `json:"verdict"`
	Result  findings.Result    `json:"result"`
	Run     provider.RunResult `json:"run"`
	Receipt map[string]any     `json:"receipt"`
}

func newDelegateCmd(app *App) *cobra.Command {
	var (
		from, to, root, model, profile string
		files                          []string
		readOnly, yes, preview         bool
		timeout                        time.Duration
	)
	cmd := &cobra.Command{
		Use:   "delegate [flags] \"objective\"",
		Short: "Ask another agent for a bounded, read-only review and return structured findings",
		Example: `  fusion delegate --to claude --read-only --file src/paginate.js --file test/paginate.test.js "Find the failing boundary"
  fusion delegate --from claude --to codex --read-only --preview --file src/paginate.js "Find the failing boundary"`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !readOnly {
				return exitf(ExitUsage, "only read-only delegation is available: pass --read-only (write delegation needs a worktree; see `fusion help delegate`)")
			}
			if root == "" {
				var err error
				if root, err = projectRoot("."); err != nil {
					return exitf(ExitUsage, "cannot determine project root: %v", err)
				}
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			ctl := app.NewController(app.Env, policy.SubscriptionOnly)
			prep, err := ctl.Prepare(ctx, controller.DelegateRequest{
				From: from, To: to, Root: root, Paths: files, Objective: args[0],
				Profile: provider.WorkerProfile(profile), Timeout: timeout, Model: model,
			})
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
			sink := func(e provider.Event) {
				fmt.Fprintf(app.Stderr, "  [%s] %s %s\n", e.At.Format("15:04:05"), e.Kind, redact.OneLine(e.Text, 200))
			}
			out, err := ctl.Execute(ctx, prep, sink)
			if err != nil {
				if errors.Is(ctx.Err(), context.Canceled) {
					return &ExitError{Code: ExitCancelled, Err: fmt.Errorf("cancelled; worker stopped")}
				}
				return err
			}
			receipt := map[string]any{
				"agent": to, "route": out.Run.Billing.Route, "model": out.Run.Model,
				"api_key_source": out.Run.Billing.APIKeySource, "overage": out.Run.Billing.Overage,
				"packet_digest": prep.Packet.Digest, "files_sent": len(prep.Packet.Files),
				"files_touched": 0, "tool_approvals": "none (read-only worker)",
				"duration": out.Run.Duration.Round(time.Millisecond).String(), "usage": out.Run.Usage,
				"quota_windows": out.Run.Billing.Windows,
			}
			if app.JSON {
				return writeJSON(app.Stdout, delegateOutput{Packet: prep.Packet, Verdict: prep.Verdict, Result: out.Result, Run: out.Run, Receipt: receipt})
			}
			fmt.Fprint(app.Stdout, findings.Render(out.Result))
			fmt.Fprintf(app.Stdout, "\nreceipt: agent=%s route=%s model=%s apiKeySource=%s overage=%s packet=%s duration=%s files_touched=0\n",
				to, out.Run.Billing.Route, out.Run.Model, out.Run.Billing.APIKeySource, orUnknown(out.Run.Billing.Overage), prep.Packet.Digest[:12], receipt["duration"])
			for _, w := range out.Run.Billing.Windows {
				fmt.Fprintf(app.Stdout, "quota: %s %.0f%% used (provider-reported)\n", w.Name, w.UsedPercent)
			}
			return nil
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
	f.StringVar(&profile, "profile", string(provider.Isolated), "worker profile: isolated | native-readonly")
	_ = cmd.MarkFlagRequired("to")
	return cmd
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
