package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"fusion/internal/provider"
)

// plannedRoute documents routes assessed in feasibility but not implemented
// (or disabled), so `fusion providers` never implies support that is absent.
type plannedRoute struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}

var plannedRoutes = []plannedRoute{
	{"agy (Google Antigravity CLI)", "implemented, disabled by default", "enable [agy] in config; login unknown here and AI-credit overage must be user-attested (B9)"},
	{"deepseek (API, metered)", "implemented, disabled by default", "enable [deepseek] + profile=metered + caps + prices + key env (B12)"},
	{"gemini-cli", "descoped", "no longer serves consumer/AI Pro accounts since 2026-06-18 (B10)"},
	{"local models (ollama/llama.cpp/LM Studio)", "descoped", "no runtime installed; downloads not authorized (B11)"},
	{"copilot, vibe, qwen, kimi, gateways, enterprise clouds", "deferred", "P2: not installed / metered (feasibility §9–12)"},
}

func newProvidersCmd(app *App) *cobra.Command {
	var caps bool
	cmd := &cobra.Command{
		Use:   "providers",
		Short: "List agent routes, their install/login state and (with --capabilities) the evidence-graded capability matrix",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := app.loadConfig()
			if err != nil {
				return err
			}
			ctl := app.controller(cfg)
			ctx, cancel := context.WithTimeout(cmd.Context(), 60*time.Second)
			defer cancel()
			type row struct {
				Discovery    provider.Discovery    `json:"discovery"`
				Route        string                `json:"route"`
				Capabilities []provider.Capability `json:"capabilities,omitempty"`
			}
			var rows []row
			for _, id := range ctl.AgentIDs() {
				a := ctl.Agents[id]
				r := row{Discovery: a.Discover(ctx), Route: a.Route()}
				if caps {
					r.Capabilities = a.Capabilities()
				}
				rows = append(rows, r)
			}
			if app.JSON {
				return writeJSON(app.Stdout, map[string]any{"agents": rows, "other_routes": plannedRoutes, "profile": cfg.Profile})
			}
			w := app.Stdout
			fmt.Fprintf(w, "profile: %s\n\n", cfg.Profile)
			for _, r := range rows {
				d := r.Discovery
				state := "not installed"
				if d.Installed {
					state = fmt.Sprintf("%s, logged-in=%s %s", d.Version, d.LoggedIn, d.AuthMethod)
				}
				fmt.Fprintf(w, "%-7s route=%s  [%s]\n", d.ID, r.Route, state)
				for _, c := range r.Capabilities {
					fmt.Fprintf(w, "        %-40s %-11s %s\n", c.Name, c.Status, c.Note)
				}
			}
			fmt.Fprintln(w, "\nnot implemented / disabled:")
			for _, p := range plannedRoutes {
				fmt.Fprintf(w, "  %-52s %-32s %s\n", p.ID, p.Status, p.Reason)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&caps, "capabilities", false, "show the capability matrix (verified | documented | unknown)")
	return cmd
}
