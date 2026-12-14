package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"fusion/internal/config"
)

func newTrustCmd(app *App) *cobra.Command {
	var (
		allow   string
		profile string
		remove  bool
		list    bool
	)
	cmd := &cobra.Command{
		Use:   "trust [--allow claude,codex] [--profile isolated|native-readonly] [--remove] [--list]",
		Short: "Allow (or revoke) MCP-initiated delegation for this project; only a human can do this",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := app.loadConfig()
			if err != nil {
				return err
			}
			if list {
				if app.JSON {
					return writeJSON(app.Stdout, cfg.Projects)
				}
				if len(cfg.Projects) == 0 {
					fmt.Fprintln(app.Stdout, "no trusted projects")
				}
				for _, p := range cfg.Projects {
					fmt.Fprintf(app.Stdout, "%s  allow=%s profile=%s claude_plan=%s trusted_at=%s\n", p.Root, strings.Join(p.Allow, ","), orDash(p.WorkerProfile), orDash(p.ClaudePlan), p.TrustedAt)
				}
				return nil
			}
			if mcpDepth() > 0 {
				return exitf(ExitBlocked, "refused: trust cannot be changed from inside a delegated worker")
			}
			root, err := projectRoot(".")
			if err != nil {
				return err
			}
			if remove {
				if !cfg.Untrust(root) {
					fmt.Fprintf(app.Stdout, "%s was not trusted\n", root)
					return nil
				}
				if err := config.Save(cfg); err != nil {
					return err
				}
				fmt.Fprintf(app.Stdout, "revoked trust for %s\n", root)
				return nil
			}
			allowed := splitList(allow)
			if len(allowed) == 0 {
				return exitf(ExitUsage, "--allow is required (e.g. --allow claude,codex)")
			}
			ctl := app.controller(cfg)
			for _, a := range allowed {
				if _, ok := ctl.Agents[a]; !ok {
					return exitf(ExitUsage, "unknown agent %q (known: %v)", a, ctl.AgentIDs())
				}
			}
			if profile != "isolated" && profile != "native-readonly" {
				return exitf(ExitUsage, "--profile must be isolated or native-readonly")
			}
			p := config.Project{Root: root, Allow: allowed, WorkerProfile: profile}
			if containsStr(allowed, "claude") {
				ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
				d := ctl.Agents["claude"].Discover(ctx)
				cancel()
				p.ClaudePlan = d.Plan
			}
			cfg.Trust(p)
			if err := config.Save(cfg); err != nil {
				return err
			}
			path, _ := config.Path()
			fmt.Fprintf(app.Stdout, "trusted %s\n  destinations: %s\n  worker profile: %s\n", root, strings.Join(allowed, ", "), profile)
			if p.ClaudePlan != "" {
				fmt.Fprintf(app.Stdout, "  recorded Claude plan: %s (a change will block delegation until re-trusted)\n", p.ClaudePlan)
			}
			if profile == "native-readonly" {
				fmt.Fprintln(app.Stdout, "  warning: native-readonly workers run inside the repository and may read files beyond the packet")
			}
			fmt.Fprintf(app.Stdout, "  config: %s\n", path)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&allow, "allow", "", "comma-separated destinations MCP leads may delegate to (claude,codex)")
	f.StringVar(&profile, "profile", "isolated", "worker profile for MCP delegations: isolated | native-readonly")
	f.BoolVar(&remove, "remove", false, "revoke trust for this project")
	f.BoolVar(&list, "list", false, "list trusted projects")
	return cmd
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" && !containsStr(out, p) {
			out = append(out, p)
		}
	}
	return out
}
