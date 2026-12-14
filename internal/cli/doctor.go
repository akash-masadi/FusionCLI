package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"fusion/internal/policy"
	"fusion/internal/provider"
)

type doctorReport struct {
	Version    string               `json:"version"`
	Profile    policy.Profile       `json:"profile"`
	Offline    bool                 `json:"offline"`
	Agents     []provider.Discovery `json:"agents"`
	Overrides  []policy.Override    `json:"billing_overrides_present"`
	Guarantees []string             `json:"cannot_guarantee"`
	Inference  string               `json:"inference"`
}

var cannotGuarantee = []string{
	"Account-level overage (Claude org usage credits, purchased Codex credits) is controlled by your account, not Fusion; Fusion refuses runs when the provider reports overage in use.",
	"Fusion controls only work it launches; a native lead session can still edit files or run tools on its own.",
	"Codex's read-only sandbox blocks writes and network but not reads of other files your user can read.",
	"Remaining subscription quota is shown only when the provider reports it; otherwise it is unknown.",
}

func newDoctorCmd(app *App) *cobra.Command {
	var offline bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Show installed clients, login state, billing overrides and trust boundaries (no inference)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 60*time.Second)
			defer cancel()
			ctl := app.NewController(app.Env, policy.SubscriptionOnly)
			rep := doctorReport{
				Version: app.Version, Profile: ctl.Profile, Offline: offline,
				Overrides:  policy.DetectOverrides(app.Env),
				Guarantees: cannotGuarantee,
				Inference:  "none (doctor never runs inference)",
			}
			for _, id := range ctl.AgentIDs() {
				rep.Agents = append(rep.Agents, ctl.Agents[id].Discover(ctx))
			}
			if app.JSON {
				return writeJSON(app.Stdout, rep)
			}
			w := app.Stdout
			fmt.Fprintf(w, "fusion %s   profile: %s   inference: none\n\n", rep.Version, rep.Profile)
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
