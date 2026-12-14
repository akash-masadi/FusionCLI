package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"fusion/internal/checkpoint"
	"fusion/internal/config"
	"fusion/internal/controller"
	"fusion/internal/handoff"
	"fusion/internal/proc"
	"fusion/internal/provider"
	"fusion/internal/store"
)

func newCheckpointCmd(app *App) *cobra.Command {
	var (
		taskID, lead, session, objective, note, next, verifiedTest string
		owns                                                       []string
		exitCode                                                   int
		list                                                       bool
	)
	cmd := &cobra.Command{
		Use:   "checkpoint [--owns F]... [--note …] [--next …] [--verified-test CMD --exit N]",
		Short: "Record the working-tree state (content hashes only) and the task's next step",
		Long: "A checkpoint records HEAD, branch and a sha256 per changed path (secret-looking paths: size and mtime only).\n" +
			"It never writes git objects or copies file contents, so it detects drift but is NOT a backup.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root, err := projectRoot(".")
			if err != nil {
				return err
			}
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			cs := checkpoint.Store{DB: st.DB()}
			if list {
				cps, err := cs.List(cmd.Context(), root, 20)
				if err != nil {
					return err
				}
				if app.JSON {
					return writeJSON(app.Stdout, cps)
				}
				if len(cps) == 0 {
					fmt.Fprintln(app.Stdout, "no checkpoints")
				}
				for _, c := range cps {
					fmt.Fprintf(app.Stdout, "%s  %s  %d changed  owns=%s  next=%q\n", c.ID, c.CreatedAt.Local().Format("2006-01-02 15:04:05"), len(c.Entries), strings.Join(c.Owns, ","), c.NextAction)
				}
				return nil
			}
			o := checkpoint.Options{TaskID: taskID, Lead: lead, SessionRef: session, Objective: objective, Note: note, NextAction: next, Owns: owns, VerifiedTest: verifiedTest}
			if cmd.Flags().Changed("exit") {
				if verifiedTest == "" {
					return exitf(ExitUsage, "--exit requires --verified-test")
				}
				o.VerifiedExit = &exitCode
			}
			cp, err := checkpoint.Capture(cmd.Context(), root, o)
			if errors.Is(err, checkpoint.ErrNotRepo) {
				return exitf(ExitUsage, "checkpoints need a git repository")
			}
			if err != nil {
				return err
			}
			if err := cs.Save(cmd.Context(), cp); err != nil {
				return err
			}
			if app.JSON {
				return writeJSON(app.Stdout, cp)
			}
			fmt.Fprintf(app.Stdout, "checkpoint %s  branch=%s head=%s  %d changed path(s), %d ignored (not recorded)\n", cp.ID, cp.Branch, short(cp.Head), len(cp.Entries), cp.IgnoredCount)
			for _, e := range cp.Entries {
				h := short(e.SHA256)
				if e.Sensitive {
					h = "(sensitive: size/mtime only)"
				}
				mark := " "
				for _, o := range cp.Owns {
					if o == e.Path {
						mark = "*"
					}
				}
				fmt.Fprintf(app.Stdout, " %s %s %-40s %s\n", mark, e.Code, e.Path, h)
			}
			if len(cp.Owns) > 0 {
				fmt.Fprintln(app.Stdout, "   (* = owned by the task)")
			}
			fmt.Fprintln(app.Stdout, "note: a checkpoint detects drift; it does not back up file contents.")
			return nil
		},
	}
	f := cmd.Flags()
	f.StringArrayVar(&owns, "owns", nil, "file edited by this task (repeatable); everything else dirty is treated as unrelated user work")
	f.StringVar(&note, "note", "", "what was done (recorded as an unverified claim)")
	f.StringVar(&next, "next", "", "the next action for whoever continues")
	f.StringVar(&verifiedTest, "verified-test", "", "test command that was just run on exactly this state")
	f.IntVar(&exitCode, "exit", 0, "exit code of --verified-test")
	f.StringVar(&taskID, "task", "", "related task id")
	f.StringVar(&lead, "lead", "", "agent that made the edits (claude|codex)")
	f.StringVar(&session, "session", "", "native session id of the lead (for same-provider resume)")
	f.StringVar(&objective, "objective", "", "task objective")
	f.BoolVar(&list, "list", false, "list recent checkpoints for this project")
	return cmd
}

func newHandoffCmd(app *App) *cobra.Command {
	var (
		to, cpID     string
		print, exec_ bool
	)
	cmd := &cobra.Command{
		Use:   "handoff --to claude|codex [--preview | --print | --exec]",
		Short: "Rebuild a verified handoff from the latest checkpoint and the actual working tree",
		Long: "Reconciles the latest checkpoint with the working tree and builds a bounded packet: verified applied edits\n" +
			"(do not repeat), unrelated user changes (do not modify), test state, next action and the task's diff.\n" +
			"--preview (default) shows it; --print writes only the prompt to stdout; --exec hands the terminal to the destination CLI.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if to != "claude" && to != "codex" {
				return exitf(ExitUsage, "--to must be claude or codex")
			}
			root, err := projectRoot(".")
			if err != nil {
				return err
			}
			st, err := openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			cs := checkpoint.Store{DB: st.DB()}
			var cp *checkpoint.Checkpoint
			if cpID != "" {
				cp, err = cs.Get(cmd.Context(), cpID)
			} else {
				cp, err = cs.Latest(cmd.Context(), root, "")
			}
			if errors.Is(err, checkpoint.ErrNone) {
				return exitf(ExitUsage, "no checkpoint for %s: run `fusion checkpoint --owns <files> --next \"…\"` first (a manual handoff without verified facts is not offered)", root)
			}
			if err != nil {
				return err
			}
			if cp.ProjectRoot != root {
				return exitf(ExitUsage, "checkpoint %s belongs to %s, not %s", cp.ID, cp.ProjectRoot, root)
			}
			drift, err := checkpoint.Reconcile(cmd.Context(), cp)
			if err != nil {
				return err
			}
			cfg, err := app.loadConfig()
			if err != nil {
				return err
			}
			eff, _ := config.Resolve(cfg, root)
			in := handoff.Input{Checkpoint: cp, Drift: drift, To: to, TestCommand: eff.Test}
			if cp.TaskID != "" {
				if t, err := st.Get(cmd.Context(), cp.TaskID); err == nil {
					in.Objective = t.Objective
					in.Findings, _ = controller.Decoded(t)
				}
			}
			pkt, plan, err := handoff.Build(cmd.Context(), in)
			if err != nil {
				return err
			}
			prompt := handoff.Prompt(pkt, to)
			switch {
			case print:
				fmt.Fprint(app.Stdout, prompt)
				return nil
			case exec_:
				if !isTTY(app.Stdin) || !isTTY(os.Stdout) {
					return exitf(ExitUsage, "--exec needs an interactive terminal; use --print and pipe it instead")
				}
				bin, err := proc.Resolve(to, "")
				if err != nil {
					return exitf(ExitProvider, "%s CLI not found", to)
				}
				if names := policyOverrides(app.Env, to); len(names) > 0 {
					return exitf(ExitBlocked, "blocked: %s would bill an API key (%s set); unset it first", to, strings.Join(names, ", "))
				}
				fmt.Fprintf(app.Stderr, "handing the terminal to %s with handoff %s (checkpoint %s)…\n", to, short(pkt.Digest), cp.ID)
				// Replace this process: the native client owns the terminal from here.
				return syscall.Exec(bin, []string{to, prompt}, os.Environ())
			}
			if app.JSON {
				return writeJSON(app.Stdout, map[string]any{"plan": plan, "packet": pkt, "drift": drift, "prompt_bytes": len(prompt)})
			}
			w := app.Stdout
			fmt.Fprintf(w, "── handoff preview → %s ──\ncheckpoint %s (%s, by %s)  drift: %s\n", to, cp.ID, cp.CreatedAt.Local().Format(time.RFC3339), orDash(cp.Lead), map[bool]string{true: "none", false: "DETECTED"}[plan.Clean])
			for _, a := range plan.Applied {
				fmt.Fprintf(w, "  applied (do not repeat): %s\n", a)
			}
			for _, m := range plan.DoNotModify {
				fmt.Fprintf(w, "  preserve (unrelated):    %s\n", m)
			}
			for _, x := range plan.Warnings {
				fmt.Fprintf(w, "  WARNING: %s\n", x)
			}
			fmt.Fprintf(w, "  test: %s\n  next: %s\n", plan.TestState, plan.NextAction)
			fmt.Fprint(w, pkt.Preview())
			fmt.Fprintf(w, "prompt: %d bytes (no transcript). The destination is a lead with its own repository access and permissions.\n", len(prompt))
			fmt.Fprintf(w, "continue with: fusion handoff --to %s --exec   (or --print | %s …)\n", to, to)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&to, "to", "", "destination lead agent (claude|codex)")
	f.StringVar(&cpID, "checkpoint", "", "checkpoint id (default: latest for this project)")
	f.Bool("preview", true, "show the handoff (default)")
	f.BoolVar(&print, "print", false, "print only the handoff prompt to stdout (for piping into a CLI)")
	f.BoolVar(&exec_, "exec", false, "replace this process with the destination CLI, starting it with the handoff prompt")
	return cmd
}

func policyOverrides(env []string, to string) []string {
	var names []string
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if v == "" {
			continue
		}
		switch {
		case to == "claude" && (k == "ANTHROPIC_API_KEY" || k == "ANTHROPIC_AUTH_TOKEN"):
			names = append(names, k)
		case to == "codex" && (k == "OPENAI_API_KEY" || k == "CODEX_API_KEY"):
			names = append(names, k)
		}
	}
	return names
}

func newResumeCmd(app *App) *cobra.Command {
	var agent string
	var execNative bool
	cmd := &cobra.Command{
		Use:   "resume <task-id | checkpoint-id | session-id>",
		Short: "Resume an interrupted/rate-limited task, or print the native resume command for a session",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			switch {
			case strings.HasPrefix(id, "t-"):
				cfg, err := app.loadConfig()
				if err != nil {
					return err
				}
				root, _ := projectRoot(".")
				eff, _ := config.Resolve(cfg, root)
				svc, closeSvc, err := app.service(app.controller(cfg), cfg.MaxWorkers)
				if err != nil {
					return err
				}
				defer closeSvc()
				svc.OnEvent = func(_ string, e provider.Event) {
					fmt.Fprintf(app.Stderr, "  [%s] %s %s\n", e.At.Format("15:04:05"), e.Kind, e.Text)
				}
				t, err := svc.Resume(cmd.Context(), id, provider.WorkerProfile(eff.WorkerProfile))
				switch {
				case errors.Is(err, store.ErrNotFound):
					return exitf(ExitUsage, "unknown task %s", id)
				case errors.Is(err, controller.ErrNotResumable):
					return exitf(ExitUsage, "%v; use `fusion delegate` for a new request", err)
				case err != nil:
					return err
				}
				fmt.Fprintf(app.Stderr, "task %s re-queued (attempt %d will start when a worker slot is free)\n", t.ID, t.Attempt+1)
				done, err := waitTask(cmd.Context(), svc, id, app)
				if err != nil {
					return err
				}
				return reportTask(app, done, nil)
			case strings.HasPrefix(id, "cp-"):
				return exitf(ExitUsage, "to continue from a checkpoint use `fusion handoff --checkpoint %s --to claude|codex`", id)
			}
			// native session id: same-provider resume only
			var argv []string
			switch agent {
			case "claude":
				argv = []string{"claude", "--resume", id}
			case "codex":
				argv = []string{"codex", "resume", id}
			default:
				return exitf(ExitUsage, "for a native session id pass --agent claude|codex (cross-provider work uses `fusion handoff`)")
			}
			if !execNative {
				if app.JSON {
					return writeJSON(app.Stdout, map[string]any{"command": argv})
				}
				fmt.Fprintf(app.Stdout, "%s\n", strings.Join(argv, " "))
				fmt.Fprintln(app.Stderr, "(native resume works only with the same provider and a persisted session; add --exec to run it)")
				return nil
			}
			bin, err := proc.Resolve(argv[0], "")
			if err != nil {
				return exitf(ExitProvider, "%s CLI not found", argv[0])
			}
			return syscall.Exec(bin, argv, os.Environ())
		},
	}
	cmd.Flags().StringVar(&agent, "agent", "", "provider of a native session id (claude|codex)")
	cmd.Flags().BoolVar(&execNative, "exec", false, "run the native resume command (hands over the terminal)")
	return cmd
}
