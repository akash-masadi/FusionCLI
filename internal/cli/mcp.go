package cli

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"fusion/internal/mcpserver"
)

func mcpDepth() int { return mcpserver.DepthFromEnv() }

func newMCPCmd(app *App) *cobra.Command {
	var lead, root string
	cmd := &cobra.Command{
		Use:   "mcp --lead claude|codex",
		Short: "Serve Fusion's delegation tools over stdio MCP (started by Claude Code or Codex, not by hand)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if lead != "claude" && lead != "codex" {
				return exitf(ExitUsage, "--lead must be claude or codex")
			}
			if root == "" {
				var err error
				if root, err = projectRoot("."); err != nil {
					return err
				}
			}
			cfg, err := app.loadConfig()
			if err != nil {
				return err
			}
			// Diagnostics must never reach stdout (reserved for MCP frames).
			app.Stdout = os.Stderr
			svc, closeSvc, err := app.service(app.controller(cfg), cfg.MaxWorkers)
			if err != nil {
				return err
			}
			defer closeSvc()
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			err = mcpserver.Run(ctx, svc, mcpserver.Options{Lead: lead, Root: root, Version: app.Version, Depth: mcpDepth()}, &mcp.StdioTransport{MaxLineLength: 4 << 20})
			if err != nil && ctx.Err() == nil {
				fmt.Fprintln(os.Stderr, "fusion mcp:", err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&lead, "lead", "", "the agent hosting this server (claude|codex)")
	cmd.Flags().StringVar(&root, "root", "", "project root (default: git top-level of the working directory)")
	return cmd
}
