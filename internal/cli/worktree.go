package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"fusion/internal/findings"
	"fusion/internal/store"
	"fusion/internal/task"
	"fusion/internal/workspace"
)

func worktreeManager() (workspace.Manager, *store.Store, error) {
	st, err := openStore()
	if err != nil {
		return workspace.Manager{}, nil, err
	}
	return workspace.Manager{DB: st.DB(), BaseDir: filepath.Join(filepath.Dir(st.Path), "worktrees")}, st, nil
}

// resolveRepo maps --repo (a workspace repo name or a path) to a repo root and
// its workspace entry (if a manifest exists).
func resolveRepo(ctx context.Context, repo string) (string, *workspace.Workspace, *workspace.Repo, error) {
	var ws *workspace.Workspace
	if wsRoot, ok := workspace.Find("."); ok {
		w, err := workspace.Load(ctx, wsRoot)
		if err != nil {
			return "", nil, nil, err
		}
		ws = w
	}
	if repo != "" && ws != nil {
		if r, err := ws.Repo(repo); err == nil {
			return r.Abs, ws, &r, nil
		}
	}
	dir := repo
	if dir == "" {
		dir = "."
	}
	root, err := projectRoot(dir)
	if err != nil {
		return "", nil, nil, err
	}
	if ws != nil {
		if r, err := ws.Repo(root); err == nil {
			return root, ws, &r, nil
		}
	}
	return root, ws, nil, nil
}

func newWorktreeCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{Use: "worktree", Short: "Manage Fusion-owned git worktrees for concurrent writers"}
	var repo, owner string
	var owns []string
	add := &cobra.Command{
		Use:   "add <name> [--repo NAME|PATH] [--owner claude|codex] [--owns F]...",
		Short: "Create a worktree on a new fusion/<name> branch from the repo's HEAD (outside your repo)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			root, _, r, err := resolveRepo(cmd.Context(), repo)
			if err != nil {
				return exitf(ExitUsage, "%v", err)
			}
			if r != nil && r.Policy == "read" {
				return exitf(ExitBlocked, "repo %s is read-only in %s; worktrees for writers are not allowed", r.Name, workspace.ManifestName)
			}
			m, st, err := worktreeManager()
			if err != nil {
				return err
			}
			defer st.Close()
			w, err := m.Add(cmd.Context(), root, args[0], owner, owns)
			if err != nil {
				return exitf(ExitUsage, "%v", err)
			}
			if app.JSON {
				return writeJSON(app.Stdout, w)
			}
			fmt.Fprintf(app.Stdout, "worktree %s\n  repo:   %s\n  path:   %s\n  branch: %s (from %s)\n  owner:  %s  owns: %s\n", w.Name, w.RepoRoot, w.Path, w.Branch, short(w.Base), orDash(w.Owner), strings.Join(w.Owns, ", "))
			fmt.Fprintln(app.Stdout, "note: a worktree shares git metadata and is not a sandbox; dependencies, ports and databases are not isolated.")
			return nil
		},
	}
	add.Flags().StringVar(&repo, "repo", "", "workspace repo name or path (default: current project)")
	add.Flags().StringVar(&owner, "owner", "", "agent that will write here")
	add.Flags().StringArrayVar(&owns, "owns", nil, "files this worktree's writer may change (repeatable)")

	list := &cobra.Command{
		Use: "list", Short: "List Fusion worktrees", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			m, st, err := worktreeManager()
			if err != nil {
				return err
			}
			defer st.Close()
			ws, err := m.List(cmd.Context(), "")
			if err != nil {
				return err
			}
			if app.JSON {
				if ws == nil {
					ws = []*workspace.Worktree{}
				}
				return writeJSON(app.Stdout, ws)
			}
			if len(ws) == 0 {
				fmt.Fprintln(app.Stdout, "no worktrees")
			}
			for _, w := range ws {
				_, files, _ := m.Patch(cmd.Context(), w)
				exp := "not exported"
				if w.ExportedDigest != "" {
					exp = "exported → " + w.ExportedPath
				}
				fmt.Fprintf(app.Stdout, "%-14s %-6s %d changed  %s  %s\n", w.Name, orDash(w.Owner), len(files), filepath.Base(w.RepoRoot), exp)
			}
			return nil
		},
	}
	diff := &cobra.Command{
		Use: "diff <name>", Short: "Show the worktree's changes against its base (with ownership check)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			m, st, err := worktreeManager()
			if err != nil {
				return err
			}
			defer st.Close()
			w, err := m.Get(cmd.Context(), "", args[0])
			if err != nil {
				return exitf(ExitUsage, "%v", err)
			}
			patch, files, err := m.Patch(cmd.Context(), w)
			if err != nil {
				return err
			}
			viol := workspace.Violations(w, files)
			if app.JSON {
				return writeJSON(app.Stdout, map[string]any{"files": files, "ownership_violations": viol, "patch": patch})
			}
			fmt.Fprintf(app.Stdout, "%s: %d changed file(s): %s\n", w.Name, len(files), strings.Join(files, ", "))
			if len(viol) > 0 {
				fmt.Fprintf(app.Stdout, "OWNERSHIP VIOLATION: changed outside --owns: %s\n", strings.Join(viol, ", "))
			}
			fmt.Fprint(app.Stdout, patch)
			return nil
		},
	}
	var out string
	export := &cobra.Command{
		Use: "export <name> [--out FILE]", Short: "Write the worktree's changes as a patch (apply later with `git apply`)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			m, st, err := worktreeManager()
			if err != nil {
				return err
			}
			defer st.Close()
			w, err := m.Get(cmd.Context(), "", args[0])
			if err != nil {
				return exitf(ExitUsage, "%v", err)
			}
			p, err := m.Export(cmd.Context(), w, out)
			if err != nil {
				return err
			}
			fmt.Fprintf(app.Stdout, "exported %s → %s\napply to your checkout after review with: git -C %s apply %s\n", w.Name, p, w.RepoRoot, p)
			return nil
		},
	}
	export.Flags().StringVar(&out, "out", "", "patch file path")
	var force bool
	remove := &cobra.Command{
		Use: "remove <name> [--force]", Short: "Remove a worktree and its fusion/ branch (refuses if changes were not exported)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			m, st, err := worktreeManager()
			if err != nil {
				return err
			}
			defer st.Close()
			w, err := m.Get(cmd.Context(), "", args[0])
			if err != nil {
				return exitf(ExitUsage, "%v", err)
			}
			if err := m.Remove(cmd.Context(), w, force); err != nil {
				if errors.Is(err, workspace.ErrUnexported) {
					return exitf(ExitBlocked, "%v", err)
				}
				return err
			}
			fmt.Fprintf(app.Stdout, "removed worktree %s and branch %s\n", w.Name, w.Branch)
			return nil
		},
	}
	remove.Flags().BoolVar(&force, "force", false, "discard unexported changes")
	cmd.AddCommand(add, list, diff, export, remove)
	return cmd
}

func newConflictsCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "conflicts <worktree-a> <worktree-b>",
		Short: "Detect overlapping edits between two worktrees (file overlap and patch-apply conflict)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			m, st, err := worktreeManager()
			if err != nil {
				return err
			}
			defer st.Close()
			a, err := m.Get(cmd.Context(), "", args[0])
			if err != nil {
				return exitf(ExitUsage, "%v", err)
			}
			b, err := m.Get(cmd.Context(), "", args[1])
			if err != nil {
				return exitf(ExitUsage, "%v", err)
			}
			r, err := m.Conflicts(cmd.Context(), a, b)
			if err != nil {
				return err
			}
			if app.JSON {
				if err := writeJSON(app.Stdout, r); err != nil {
					return err
				}
			} else {
				fmt.Fprintf(app.Stdout, "%s vs %s (same repo: %v)\n  overlapping files: %s\n  patches apply together: %v\n", a.Name, b.Name, r.SameRepo, orDash(strings.Join(r.OverlappingFiles, ", ")), !r.ApplyConflict)
				if r.Detail != "" {
					fmt.Fprintf(app.Stdout, "  detail: %s\n", r.Detail)
				}
			}
			if r.ApplyConflict {
				return exitf(ExitFailure, "conflict: %s and %s cannot be applied together", a.Name, b.Name)
			}
			return nil
		},
	}
}

func newIntegrateCmd(app *App) *cobra.Command {
	var check bool
	cmd := &cobra.Command{
		Use:   "integrate --check <worktree>...",
		Short: "Apply worktree patches in throwaway trees, run repo tests and the workspace contract test (never merges)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !check {
				return exitf(ExitUsage, "integrate only supports --check (Fusion never merges into your branches; export patches and apply them yourself)")
			}
			wsRoot, ok := workspace.Find(".")
			if !ok {
				return exitf(ExitUsage, "no %s found in this directory or its parents", workspace.ManifestName)
			}
			ws, err := workspace.Load(cmd.Context(), wsRoot)
			if err != nil {
				return exitf(ExitUsage, "%v", err)
			}
			m, st, err := worktreeManager()
			if err != nil {
				return err
			}
			defer st.Close()
			var wts []*workspace.Worktree
			for _, n := range args {
				w, err := m.Get(cmd.Context(), "", n)
				if err != nil {
					return exitf(ExitUsage, "%v", err)
				}
				wts = append(wts, w)
			}
			rep, err := m.Integrate(cmd.Context(), ws, wts)
			if err != nil {
				return exitf(ExitBlocked, "%v", err)
			}
			if app.JSON {
				if err := writeJSON(app.Stdout, rep); err != nil {
					return err
				}
			} else {
				for _, s := range rep.Steps {
					mark := "ok  "
					if !s.OK {
						mark = "FAIL"
					}
					fmt.Fprintf(app.Stdout, "[%s] %s %s\n", mark, s.Step, s.Duration)
					if s.Detail != "" {
						fmt.Fprintf(app.Stdout, "       %s\n", strings.ReplaceAll(s.Detail, "\n", "\n       "))
					}
				}
				for _, l := range rep.ReadOnlyCheckLog {
					fmt.Fprintf(app.Stdout, "read-only repo %s\n", l)
				}
				fmt.Fprintf(app.Stdout, "integration check: %s (nothing was merged)\n", map[bool]string{true: "PASS", false: "FAIL"}[rep.OK])
			}
			if !rep.OK {
				return exitf(ExitFailure, "integration check failed")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "required: check only")
	return cmd
}

// printChangeTask renders a completed write task: the worker's (untrusted)
// report next to the real diff Fusion read from git.
func printChangeTask(app *App, t task.Task, m workspace.Manager, w *workspace.Worktree) error {
	var rep findings.ChangeReport
	_ = json.Unmarshal([]byte(t.ResultJSON), &rep)
	_, files, err := m.Patch(context.Background(), w)
	if err != nil {
		return err
	}
	viol := workspace.Violations(w, files)
	if app.JSON {
		return writeJSON(app.Stdout, map[string]any{"task": t, "report": rep, "actual_changed_files": files, "ownership_violations": viol})
	}
	fmt.Fprintf(app.Stdout, "worker report (untrusted): %s\n  claims changed: %s\n  notes: %s\n", rep.Summary, strings.Join(rep.FilesChanged, ", "), rep.Notes)
	fmt.Fprintf(app.Stdout, "actual changes in %s (from git): %s\n", w.Name, orDash(strings.Join(files, ", ")))
	if len(viol) > 0 {
		fmt.Fprintf(app.Stdout, "OWNERSHIP VIOLATION: %s\n", strings.Join(viol, ", "))
	}
	fmt.Fprintf(app.Stdout, "review: fusion worktree diff %s   export: fusion worktree export %s   (nothing was merged)\n", w.Name, w.Name)
	return nil
}
