// Command fusion is a local controller that lets the official Claude Code and
// Codex CLIs delegate bounded work to each other on the user's subscriptions.
package main

import (
	"fmt"
	"os"

	"fusion/internal/cli"
	"fusion/internal/redact"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "0.1.0-dev"

func main() {
	app := &cli.App{Version: version, Stdout: os.Stdout, Stderr: os.Stderr, Stdin: os.Stdin, Env: os.Environ()}
	root := cli.NewRoot(app)
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "fusion:", redact.Terminal(err.Error()))
		os.Exit(cli.CodeOf(err))
	}
}
