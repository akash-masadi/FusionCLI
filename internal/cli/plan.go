package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"fusion/internal/config"
	"fusion/internal/controller"
	"fusion/internal/provider"
)

func newPlanCmd(app *App) *cobra.Command {
	var (
		from, to string
		files    []string
		dryRun   bool
	)
	cmd := &cobra.Command{
		Use:   "plan --dry-run [--from X] [--to Y] [--file F]... \"objective\"",
		Short: "Show the route Fusion would choose, why, and exactly what would be sent (no inference)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !dryRun {
				return exitf(ExitUsage, "plan only supports --dry-run (use `fusion delegate` to run)")
			}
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
			ctl := app.controller(cfg)
			ctx, cancel := context.WithTimeout(cmd.Context(), 90*time.Second)
			defer cancel()
			chosen, reason, candidates := chooseRoute(ctx, ctl, eff, from, to)
			out := map[string]any{"project": root, "trusted": eff.Trusted, "allowed_destinations": eff.Allowed, "candidates": candidates,
				"chosen": chosen, "reason": reason, "inference": "none"}
			if chosen == "" {
				if app.JSON {
					return writeJSON(app.Stdout, out)
				}
				fmt.Fprintf(app.Stdout, "project: %s (trusted=%v)\nno route: %s\n", root, eff.Trusted, reason)
				return exitf(ExitBlocked, "no eligible route")
			}
			prep, err := ctl.Prepare(ctx, controller.DelegateRequest{From: from, To: chosen, Root: root, Paths: files, Objective: args[0],
				Profile: provider.WorkerProfile(eff.WorkerProfile), Deny: eff.Denied, MaxFileBytes: eff.MaxFileBytes, ExpectPlan: expectPlan(eff, chosen)})
			if err != nil {
				return exitf(ExitUsage, "%v", err)
			}
			if app.JSON {
				out["packet"], out["verdict"], out["notes"] = prep.Packet, prep.Verdict, prep.Notes
				return writeJSON(app.Stdout, out)
			}
			w := app.Stdout
			fmt.Fprintf(w, "project: %s (trusted for MCP delegation: %v, allowed: %v)\n", root, eff.Trusted, eff.Allowed)
			fmt.Fprintf(w, "route: %s → %s (%s)\n", orDash(from), chosen, reason)
			for _, n := range eff.Notes {
				fmt.Fprintf(w, "note: %s\n", n)
			}
			fmt.Fprint(w, prep.Packet.Preview())
			for _, n := range prep.Notes {
				fmt.Fprintf(w, "note: %s\n", n)
			}
			if prep.Verdict.Allowed {
				fmt.Fprintf(w, "billing: %s, allowed (%s)\n", prep.Verdict.Billing, prep.Verdict.Reason)
			} else {
				fmt.Fprintf(w, "billing: BLOCKED: %s %s\n", prep.Verdict.Reason, prep.Verdict.Hint)
			}
			fmt.Fprintln(w, "inference: none (dry run)")
			return nil
		},
	}
	f := cmd.Flags()
	f.BoolVar(&dryRun, "dry-run", false, "required: plan without running anything")
	f.StringVar(&from, "from", "", "lead agent (excluded as a destination)")
	f.StringVar(&to, "to", "", "explicit destination (user choice always wins)")
	f.StringArrayVar(&files, "file", nil, "file to include (repeatable)")
	return cmd
}

type candidate struct {
	ID       string `json:"id"`
	Eligible bool   `json:"eligible"`
	Why      string `json:"why"`
}

// chooseRoute applies explicit routing: user choice first, then exclusion of
// the lead, installation/login, and project allowlist. It never ranks models;
// if more than one destination remains it asks the user to choose.
func chooseRoute(ctx context.Context, ctl *controller.Controller, eff config.Effective, from, to string) (string, string, []candidate) {
	var cands []candidate
	var eligible []string
	for _, id := range ctl.AgentIDs() {
		c := candidate{ID: id}
		d := ctl.Agents[id].Discover(ctx)
		switch {
		case id == from:
			c.Why = "is the lead"
		case !d.Installed:
			c.Why = "not installed"
		case d.LoggedIn == "no":
			c.Why = "not logged in"
		case eff.Trusted && !eff.AllowsDestination(id):
			c.Why = "not allowed for this project"
		default:
			c.Eligible, c.Why = true, "installed, logged in"
			eligible = append(eligible, id)
		}
		cands = append(cands, c)
	}
	if to != "" {
		for _, c := range cands {
			if c.ID == to {
				if c.Eligible {
					return to, "explicit user choice", cands
				}
				return "", fmt.Sprintf("requested %s but it %s", to, c.Why), cands
			}
		}
		return "", "unknown destination " + to, cands
	}
	switch len(eligible) {
	case 0:
		return "", "no installed, logged-in, allowed destination", cands
	case 1:
		return eligible[0], "only eligible destination", cands
	}
	return "", fmt.Sprintf("several destinations are eligible %v; pass --to (Fusion does not assume one model is better)", eligible), cands
}
