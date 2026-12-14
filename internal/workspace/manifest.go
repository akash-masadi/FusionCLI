// Package workspace loads the multi-repository manifest and manages
// Fusion-owned git worktrees for concurrent writers: creation, diffs,
// reversible patch export, safe removal, conflict detection and integration
// checks in throwaway worktrees. It never merges, pushes or discards user work.
package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"

	"fusion/internal/gitx"
)

// ManifestName is the workspace manifest file name.
const ManifestName = "fusion.workspace.toml"

// Repo is one repository in the workspace.
type Repo struct {
	Name      string   `toml:"name"`
	Path      string   `toml:"path"`
	Policy    string   `toml:"policy"` // read | write
	Test      string   `toml:"test"`
	Providers []string `toml:"providers"`
	DependsOn []string `toml:"depends_on"`
	Abs       string   `toml:"-"`
}

// Workspace is a parsed manifest.
type Workspace struct {
	Root     string `toml:"-"`
	Repos    []Repo `toml:"repos"`
	Contract struct {
		Test string `toml:"test"`
	} `toml:"contract"`
}

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// Find walks up from dir looking for the manifest.
func Find(dir string) (string, bool) {
	d, _ := filepath.Abs(dir)
	for {
		if fi, err := os.Lstat(filepath.Join(d, ManifestName)); err == nil && fi.Mode().IsRegular() {
			return d, true
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", false
		}
		d = parent
	}
}

// Load parses and validates the manifest in root.
func Load(ctx context.Context, root string) (*Workspace, error) {
	b, err := os.ReadFile(filepath.Join(root, ManifestName))
	if err != nil {
		return nil, err
	}
	ws := &Workspace{Root: root}
	if _, err := toml.Decode(string(b), ws); err != nil {
		return nil, fmt.Errorf("parse %s: %w", ManifestName, err)
	}
	seen := map[string]bool{}
	for i := range ws.Repos {
		r := &ws.Repos[i]
		if !nameRE.MatchString(r.Name) {
			return nil, fmt.Errorf("repo name %q must match %s", r.Name, nameRE)
		}
		if seen[r.Name] {
			return nil, fmt.Errorf("duplicate repo name %q", r.Name)
		}
		seen[r.Name] = true
		if r.Policy != "read" && r.Policy != "write" {
			return nil, fmt.Errorf("repo %s: policy must be read or write", r.Name)
		}
		p := r.Path
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, p)
		}
		abs, err := filepath.EvalSymlinks(p)
		if err != nil {
			return nil, fmt.Errorf("repo %s: %w", r.Name, err)
		}
		if !gitx.IsRepo(ctx, abs) {
			return nil, fmt.Errorf("repo %s: %s is not a git repository", r.Name, abs)
		}
		r.Abs = abs
	}
	for _, r := range ws.Repos {
		for _, d := range r.DependsOn {
			if !seen[d] {
				return nil, fmt.Errorf("repo %s depends on unknown repo %q", r.Name, d)
			}
		}
	}
	if _, err := ws.Order(); err != nil {
		return nil, err
	}
	return ws, nil
}

// Order returns repos in dependency order or reports a cycle.
func (ws *Workspace) Order() ([]Repo, error) {
	byName := map[string]Repo{}
	for _, r := range ws.Repos {
		byName[r.Name] = r
	}
	state := map[string]int{}
	var out []Repo
	var visit func(string, []string) error
	visit = func(n string, path []string) error {
		switch state[n] {
		case 1:
			return fmt.Errorf("dependency cycle: %s", strings.Join(append(path, n), " → "))
		case 2:
			return nil
		}
		state[n] = 1
		for _, d := range byName[n].DependsOn {
			if err := visit(d, append(path, n)); err != nil {
				return err
			}
		}
		state[n] = 2
		out = append(out, byName[n])
		return nil
	}
	for _, r := range ws.Repos {
		if err := visit(r.Name, nil); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ErrUnknownRepo is returned for a name not in the manifest.
var ErrUnknownRepo = errors.New("unknown repo")

// Repo resolves a repo by name or absolute path.
func (ws *Workspace) Repo(nameOrPath string) (Repo, error) {
	for _, r := range ws.Repos {
		if r.Name == nameOrPath || r.Abs == nameOrPath {
			return r, nil
		}
	}
	return Repo{}, fmt.Errorf("%w %q", ErrUnknownRepo, nameOrPath)
}
