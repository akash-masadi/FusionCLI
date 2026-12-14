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

	"github.com/spf13/cobra"

	"fusion/internal/controller"
	"fusion/internal/policy"
	"fusion/internal/provider"
	"fusion/internal/provider/claude"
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
	// NewController is replaceable in tests.
	NewController func(env []string, profile policy.Profile) *controller.Controller
}

// DefaultController registers the production adapters.
func DefaultController(env []string, profile policy.Profile) *controller.Controller {
	return controller.New(env, profile, agents()...)
}

func agents() []provider.Agent {
	return []provider.Agent{claude.New()}
}

// NewRoot builds the command tree.
func NewRoot(app *App) *cobra.Command {
	if app.NewController == nil {
		app.NewController = DefaultController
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
	root.AddCommand(newVersionCmd(app), newDoctorCmd(app), newDelegateCmd(app))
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

// projectRoot returns the git top-level of dir, or dir itself outside git.
func projectRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	out, err := exec.Command("git", "-C", abs, "rev-parse", "--show-toplevel").Output()
	if err == nil {
		return strings.TrimSpace(string(out)), nil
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
