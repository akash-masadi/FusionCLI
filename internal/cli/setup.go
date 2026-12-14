package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

const (
	codexBegin = "# >>> fusion (managed by `fusion setup`; remove with `fusion setup --remove`)"
	codexEnd   = "# <<< fusion"
)

func fusionExecutable() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p, nil
}

func claudeSnippet(bin string) map[string]any {
	return map[string]any{"command": bin, "args": []string{"mcp", "--lead", "claude"}}
}

func codexBlock(bin string) string {
	q, _ := json.Marshal(bin) // JSON string quoting is valid TOML basic-string quoting
	// Read-only tools are pre-approved; fusion_delegate (which sends code to
	// another provider) keeps Codex's native approval prompt.
	return codexBegin + "\n[mcp_servers.fusion]\ncommand = " + string(q) + "\nargs = [\"mcp\", \"--lead\", \"codex\"]\nstartup_timeout_sec = 20\ntool_timeout_sec = 120\n" +
		"[mcp_servers.fusion.tools.fusion_status]\napproval_mode = \"approve\"\n" +
		"[mcp_servers.fusion.tools.fusion_tasks]\napproval_mode = \"approve\"\n" +
		"[mcp_servers.fusion.tools.fusion_cancel]\napproval_mode = \"approve\"\n" + codexEnd + "\n"
}

func newSetupCmd(app *App) *cobra.Command {
	var write, remove bool
	cmd := &cobra.Command{
		Use:   "setup [--write | --remove]",
		Short: "Register `fusion mcp` for this project in Claude Code (.mcp.json) and Codex (.codex/config.toml); prints by default",
		Long: "Fusion never edits global CLI configuration. By default this prints the project-local entries.\n" +
			"--write adds them to ./.mcp.json and ./.codex/config.toml (other entries are preserved); --remove takes them out.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root, err := projectRoot(".")
			if err != nil {
				return err
			}
			bin, err := fusionExecutable()
			if err != nil {
				return err
			}
			mcpPath := filepath.Join(root, ".mcp.json")
			codexPath := filepath.Join(root, ".codex", "config.toml")
			switch {
			case remove:
				r1, err := removeClaude(mcpPath)
				if err != nil {
					return err
				}
				r2, err := removeCodex(codexPath)
				if err != nil {
					return err
				}
				fmt.Fprintf(app.Stdout, "%s: %s\n%s: %s\n", mcpPath, r1, codexPath, r2)
				return nil
			case write:
				r1, err := writeClaude(mcpPath, bin)
				if err != nil {
					return err
				}
				r2, err := writeCodex(codexPath, bin)
				if err != nil {
					return err
				}
				fmt.Fprintf(app.Stdout, "%s: %s\n%s: %s\n", mcpPath, r1, codexPath, r2)
				fmt.Fprintln(app.Stdout, "\nnext:\n  - Claude Code asks you to approve project MCP servers on first use.\n  - Codex loads project config only for trusted projects.\n  - Allow delegation: fusion trust --allow claude,codex\n  - These files are in your repo: commit them or add them to .git/info/exclude.")
				return nil
			}
			b, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{"fusion": claudeSnippet(bin)}}, "", "  ")
			fmt.Fprintf(app.Stdout, "# Claude Code: %s\n%s\n\n# Codex: %s\n%s\nRun `fusion setup --write` to add these (existing entries are preserved), then `fusion trust --allow claude,codex`.\n",
				mcpPath, b, codexPath, codexBlock(bin))
			return nil
		},
	}
	cmd.Flags().BoolVar(&write, "write", false, "write the project-local entries")
	cmd.Flags().BoolVar(&remove, "remove", false, "remove Fusion's project-local entries")
	return cmd
}

func readJSONObject(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON; not modifying it: %w", path, err)
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

func writeClaude(path, bin string) (string, error) {
	m, err := readJSONObject(path)
	if err != nil {
		return "", err
	}
	servers, _ := m["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	servers["fusion"] = claudeSnippet(bin)
	m["mcpServers"] = servers
	b, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		return "", err
	}
	return "fusion server registered", nil
}

func removeClaude(path string) (string, error) {
	m, err := readJSONObject(path)
	if err != nil {
		return "", err
	}
	servers, _ := m["mcpServers"].(map[string]any)
	if _, ok := servers["fusion"]; !ok {
		return "no fusion entry", nil
	}
	delete(servers, "fusion")
	if len(servers) == 0 {
		delete(m, "mcpServers")
	}
	if len(m) == 0 {
		return "removed (file deleted, it held only fusion)", os.Remove(path)
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	return "fusion entry removed", os.WriteFile(path, append(b, '\n'), 0o644)
}

func writeCodex(path, bin string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	text := string(b)
	if strings.Contains(text, codexBegin) {
		text, _ = cutBlock(text)
	} else if strings.Contains(text, "[mcp_servers.fusion]") {
		return "", fmt.Errorf("%s already defines [mcp_servers.fusion] outside Fusion's markers; edit it manually", path)
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if text != "" {
		text += "\n"
	}
	text += codexBlock(bin)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	return "fusion server registered", os.WriteFile(path, []byte(text), 0o644)
}

func removeCodex(path string) (string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "no file", nil
	}
	if err != nil {
		return "", err
	}
	text, found := cutBlock(string(b))
	if !found {
		return "no fusion block", nil
	}
	if strings.TrimSpace(text) == "" {
		if err := os.Remove(path); err != nil {
			return "", err
		}
		_ = os.Remove(filepath.Dir(path)) // only succeeds if empty
		return "removed (file deleted, it held only fusion)", nil
	}
	return "fusion block removed", os.WriteFile(path, bytes.TrimLeft([]byte(text), "\n"), 0o644)
}

func cutBlock(text string) (string, bool) {
	i := strings.Index(text, codexBegin)
	if i < 0 {
		return text, false
	}
	j := strings.Index(text[i:], codexEnd)
	if j < 0 {
		return text, false
	}
	end := i + j + len(codexEnd)
	if end < len(text) && text[end] == '\n' {
		end++
	}
	return strings.TrimRight(text[:i], "\n") + "\n" + text[end:], true
}
