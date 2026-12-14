package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"fusion/internal/config"
	"fusion/internal/policy"
	"fusion/internal/provider"
	"fusion/internal/provider/codex"
	"fusion/internal/store"
)

type doctorReport struct {
	Version    string               `json:"version"`
	Profile    string               `json:"profile"`
	Offline    bool                 `json:"offline"`
	Agents     []provider.Discovery `json:"agents"`
	Codex      map[string]any       `json:"codex_account,omitempty"`
	Overrides  []policy.Override    `json:"billing_overrides_present"`
	Project    map[string]any       `json:"project"`
	StatePath  string               `json:"state_path"`
	ConfigPath string               `json:"config_path"`
	Guarantees []string             `json:"cannot_guarantee"`
	Inference  string               `json:"inference"`
}

var cannotGuarantee = []string{
	"Account-level overage (Claude org usage credits, purchased Codex credits) is controlled by your account, not Fusion; Fusion refuses runs when the provider reports overage in use or credits available.",
	"Fusion controls only work it launches; a native lead session can still edit files or run tools on its own.",
	"Codex's read-only sandbox blocks writes and network but not reads of other files your user can read.",
	"Remaining subscription quota is shown only when the provider reports it; otherwise it is unknown.",
}

func newDoctorCmd(app *App) *cobra.Command {
	var offline bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Show installed clients, login state, billing overrides, trust and storage (never runs inference)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 60*time.Second)
			defer cancel()
			cfg, err := app.loadConfig()
			if err != nil {
				return err
			}
			ctl := app.controller(cfg)
			rep := doctorReport{Version: app.Version, Profile: cfg.Profile, Offline: offline,
				Overrides: policy.DetectOverrides(app.Env), Guarantees: cannotGuarantee, Inference: "none (doctor never runs inference)"}
			rep.StatePath, _ = store.DefaultPath()
			rep.ConfigPath, _ = config.Path()
			for _, id := range ctl.AgentIDs() {
				rep.Agents = append(rep.Agents, ctl.Agents[id].Discover(ctx))
			}
			if root, err := projectRoot("."); err == nil {
				eff, _ := config.Resolve(cfg, root)
				rep.Project = map[string]any{"root": root, "trusted": eff.Trusted, "allowed": eff.Allowed, "worker_profile": eff.WorkerProfile, "notes": eff.Notes}
			}
			if !offline {
				if cx, ok := ctl.Agents["codex"].(*codex.Agent); ok {
					pr, err := cx.Account(ctx, app.Env, "")
					if err != nil {
						rep.Codex = map[string]any{"error": err.Error()}
					} else {
						rep.Codex = map[string]any{"type": pr.Account.Type, "plan": pr.Account.PlanType, "has_credits": pr.Limits.HasCredits,
							"limit_reached": pr.Limits.ReachedType, "primary_used_percent": pr.Limits.PrimaryPct, "primary_window_mins": pr.Limits.PrimaryMins,
							"secondary_used_percent": pr.Limits.SecondaryPct, "secondary_window_mins": pr.Limits.SecondaryMins, "model_provider": pr.ModelProvider}
					}
				}
			}
			if app.JSON {
				return writeJSON(app.Stdout, rep)
			}
			w := app.Stdout
			mode := "offline: status commands only"
			if !offline {
				mode = "online: includes Codex account/limit read (network, no inference)"
			}
			fmt.Fprintf(w, "fusion %s   profile: %s   inference: none   (%s)\n\n", rep.Version, rep.Profile, mode)
			for _, d := range rep.Agents {
				state := "not installed"
				if d.Installed {
					state = fmt.Sprintf("%s  logged-in=%s", d.Version, d.LoggedIn)
					if d.AuthMethod != "" {
						state += "  auth=" + d.AuthMethod
					}
					if d.Plan != "" {
						state += "  plan=" + d.Plan
					}
				}
				fmt.Fprintf(w, "  %-8s %s\n", d.ID, state)
				for _, n := range d.Notes {
					fmt.Fprintf(w, "           note: %s\n", n)
				}
			}
			if rep.Codex != nil {
				if e, ok := rep.Codex["error"]; ok {
					fmt.Fprintf(w, "  codex account: unavailable (%v)\n", e)
				} else {
					fmt.Fprintf(w, "  codex account: %v plan=%v credits=%v limit_reached=%q  5h=%.0f%% weekly=%.0f%% (provider-reported)\n",
						rep.Codex["type"], rep.Codex["plan"], rep.Codex["has_credits"], rep.Codex["limit_reached"], rep.Codex["primary_used_percent"], rep.Codex["secondary_used_percent"])
				}
			}
			fmt.Fprintln(w)
			if len(rep.Overrides) == 0 {
				fmt.Fprintln(w, "billing overrides: none set (subscription routes cannot be silently switched to API keys)")
			} else {
				names := make([]string, 0, len(rep.Overrides))
				for _, o := range rep.Overrides {
					names = append(names, fmt.Sprintf("%s (affects %s)", o.Name, strings.Join(o.Providers, ",")))
				}
				fmt.Fprintf(w, "billing overrides PRESENT (values not shown): %s\n  -> subscription-only runs on affected providers will be blocked\n", strings.Join(names, "; "))
			}
			if rep.Project != nil {
				fmt.Fprintf(w, "project: %v  trusted=%v allowed=%v profile=%v\n", rep.Project["root"], rep.Project["trusted"], rep.Project["allowed"], rep.Project["worker_profile"])
			}
			fmt.Fprintf(w, "state: %s\nconfig: %s\n", rep.StatePath, rep.ConfigPath)
			fmt.Fprintln(w, "\nFusion cannot guarantee:")
			for _, g := range rep.Guarantees {
				fmt.Fprintf(w, "  - %s\n", g)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&offline, "offline", false, "skip any check that contacts a provider (status commands only)")
	return cmd
}
