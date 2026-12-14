// Package cli implements the fusion command line. It formats input and output
// and delegates every decision to the controller.
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"fusion/internal/config"
	"fusion/internal/controller"
	"fusion/internal/policy"
	"fusion/internal/provider"
	"fusion/internal/provider/agy"
	"fusion/internal/provider/claude"
	"fusion/internal/provider/codex"
	"fusion/internal/provider/deepseek"
	"fusion/internal/store"
)

// Exit codes.
const (
	ExitOK        = 0
	ExitFailure   = 1
	ExitUsage     = 2
	ExitBlocked   = 3
	ExitProvider  = 4
	ExitCancelled = 5
)

// ExitError carries a process exit code.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string { return e.Err.Error() }
func (e *ExitError) Unwrap() error { return e.Err }

func exitf(code int, format string, args ...any) error {
	return &ExitError{Code: code, Err: fmt.Errorf(format, args...)}
}

// App holds global state shared by commands.
type App struct {
	Version string
	Stdout  io.Writer
	Stderr  io.Writer
	Stdin   *os.File
	Env     []string
	JSON    bool
	NoColor bool
	// Agents is replaceable in tests; default registers the production adapters.
	Agents func(cfg config.Config) []provider.Agent
	cfg    config.Config
}

// DefaultAgents registers the production adapters.
func (app *App) defaultAgents(cfg config.Config) []provider.Agent {
	cx := codex.New(app.Version)
	cx.AllowCredits = cfg.AllowCodexCredits && policy.Profile(cfg.Profile) == policy.Metered
	agents := []provider.Agent{claude.New(), cx}
	if cfg.Agy.Enabled { // optional, disabled by default (ADR-012)
		agents = append(agents, agy.New(cfg.Agy.OverageDisabledAttested))
	}
	if cfg.Deepseek.Enabled { // optional metered endpoint, disabled by default
		d := cfg.Deepseek
		agents = append(agents, deepseek.New(deepseek.Config{Enabled: true, BaseURL: d.BaseURL, APIKeyEnv: d.APIKeyEnv, Model: d.Model, Models: d.Models,
			MaxOutputTokens: d.MaxOutputTokens, MaxInputBytes: d.MaxInputBytes, PriceInPerMTok: d.PriceInPerMTok, PriceOutPerMTok: d.PriceOutPerMTok, PriceDate: d.PriceDate}))
	}
	return agents
}

func (app *App) controller(cfg config.Config) *controller.Controller {
	agents := app.Agents
	if agents == nil {
		agents = app.defaultAgents
	}
	return controller.New(app.Env, policy.Profile(cfg.Profile), agents(cfg)...)
}

func (app *App) loadConfig() (config.Config, error) {
	c, err := config.Load()
	if err != nil {
		return c, exitf(ExitUsage, "%v", err)
	}
	app.cfg = c
	return c, nil
}

// service opens the store and builds a task service. Close it with the returned func.
func (app *App) service(ctl *controller.Controller, maxWorkers int) (*controller.Service, func(), error) {
	path, err := store.DefaultPath()
	if err != nil {
		return nil, nil, err
	}
	st, err := store.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("open state database %s: %w", path, err)
	}
	svc, recovered, err := controller.NewService(ctl, st, maxWorkers)
	if err != nil {
		_ = st.Close()
		return nil, nil, err
	}
	svc.PerTaskUSDCap, svc.DailyUSDCap = app.cfg.Metered.PerTaskUSDCap, app.cfg.Metered.DailyUSDCap
	for _, id := range recovered {
		fmt.Fprintf(app.Stderr, "note: task %s was interrupted (its fusion process is gone); nothing was replayed\n", id)
	}
	return svc, func() { svc.Shutdown(10e9); _ = st.Close() }, nil
}

// syncWriter serializes writes from concurrent goroutines (event streaming
// and the command's own output).
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(b)
}

// NewRoot builds the command tree.
func NewRoot(app *App) *cobra.Command {
	if _, ok := app.Stderr.(*syncWriter); !ok {
		app.Stderr = &syncWriter{w: app.Stderr}
	}
	if _, ok := app.Stdout.(*syncWriter); !ok {
		app.Stdout = &syncWriter{w: app.Stdout}
	}
	root := &cobra.Command{
		Use:           "fusion",
		Short:         "Let Claude Code and Codex delegate bounded work to each other on your own subscriptions",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       app.Version,
	}
	root.SetOut(app.Stdout)
	root.SetErr(app.Stderr)
	root.PersistentFlags().BoolVar(&app.JSON, "json", false, "machine-readable JSON output on stdout")
	root.PersistentFlags().BoolVar(&app.NoColor, "no-color", os.Getenv("NO_COLOR") != "", "disable color")
	root.AddCommand(newVersionCmd(app), newDoctorCmd(app), newDelegateCmd(app), newTasksCmd(app), newCancelCmd(app),
		newProvidersCmd(app), newPlanCmd(app), newTrustCmd(app), newSetupCmd(app), newMCPCmd(app),
		newCheckpointCmd(app), newHandoffCmd(app), newResumeCmd(app), newReviewCmd(app), newDebateCmd(app),
		newWorktreeCmd(app), newConflictsCmd(app), newIntegrateCmd(app), newUsageCmd(app), newDataCmd(app))
	return root
}

func newVersionCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the fusion version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if app.JSON {
				return writeJSON(app.Stdout, map[string]string{"version": app.Version})
			}
			fmt.Fprintln(app.Stdout, "fusion", app.Version)
			return nil
		},
	}
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// projectRoot returns the git top-level of dir, or dir itself outside git,
// with symlinks resolved.
func projectRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	out, err := exec.Command("git", "-C", abs, "rev-parse", "--show-toplevel").Output()
	if err == nil {
		abs = strings.TrimSpace(string(out))
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		abs = r
	}
	return abs, nil
}

func isTTY(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// CodeOf maps an error to an exit code.
func CodeOf(err error) int {
	if err == nil {
		return ExitOK
	}
	var ee *ExitError
	if errors.As(err, &ee) {
		return ee.Code
	}
	var be *controller.BlockedError
	if errors.As(err, &be) {
		return ExitBlocked
	}
	switch provider.ClassOf(err) {
	case provider.Cancelled:
		return ExitCancelled
	case provider.Unknown:
		return ExitFailure
	}
	return ExitProvider
}
