// Package config loads Fusion's user configuration (trusted, written only by
// the user via `fusion trust`) and the optional per-project fusion.toml
// manifest (untrusted: it can only narrow what user configuration allows).
package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"fusion/internal/policy"
)

// Project is a trusted project entry.
type Project struct {
	Root          string   `toml:"root"`
	Allow         []string `toml:"allow"`
	WorkerProfile string   `toml:"worker_profile,omitempty"`
	ClaudePlan    string   `toml:"claude_plan,omitempty"`
	TrustedAt     string   `toml:"trusted_at"`
}

// AgyConfig enables the optional Antigravity CLI worker.
type AgyConfig struct {
	Enabled                 bool `toml:"enabled"`
	OverageDisabledAttested bool `toml:"overage_disabled_attested"` // you set AI credits to "Never" in agy
}

// DeepseekConfig enables the optional metered DeepSeek review endpoint.
type DeepseekConfig struct {
	Enabled         bool     `toml:"enabled"`
	BaseURL         string   `toml:"base_url"`
	APIKeyEnv       string   `toml:"api_key_env"`
	Model           string   `toml:"model"`
	Models          []string `toml:"models"`
	MaxOutputTokens int      `toml:"max_output_tokens"`
	MaxInputBytes   int      `toml:"max_input_bytes"`
	PriceInPerMTok  float64  `toml:"price_in_per_mtok"`
	PriceOutPerMTok float64  `toml:"price_out_per_mtok"`
	PriceDate       string   `toml:"price_date"`
}

// MeteredConfig holds budget caps (USD estimates) for metered routes.
type MeteredConfig struct {
	PerTaskUSDCap float64 `toml:"per_task_usd_cap"`
	DailyUSDCap   float64 `toml:"daily_usd_cap"`
}

// Config is the user configuration.
type Config struct {
	Profile           string         `toml:"profile"`
	MaxWorkers        int            `toml:"max_workers"`
	AllowCodexCredits bool           `toml:"allow_codex_credits"`
	Projects          []Project      `toml:"projects"`
	Agy               AgyConfig      `toml:"agy"`
	Deepseek          DeepseekConfig `toml:"deepseek"`
	Metered           MeteredConfig  `toml:"metered"`
}

// Default returns the built-in defaults.
func Default() Config {
	return Config{Profile: string(policy.SubscriptionOnly), MaxWorkers: 1}
}

// Dir is $FUSION_CONFIG_DIR, $XDG_CONFIG_HOME/fusion or ~/.config/fusion.
func Dir() (string, error) {
	if d := os.Getenv("FUSION_CONFIG_DIR"); d != "" {
		return d, nil
	}
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "fusion"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "fusion"), nil
}

// Path returns the config file path.
func Path() (string, error) {
	d, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "config.toml"), nil
}

// Load reads the user config; a missing file yields defaults.
func Load() (Config, error) {
	c := Default()
	p, err := Path()
	if err != nil {
		return c, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if _, err := toml.Decode(string(b), &c); err != nil {
		return c, fmt.Errorf("parse %s: %w", p, err)
	}
	if c.Profile == "" {
		c.Profile = string(policy.SubscriptionOnly)
	}
	if c.MaxWorkers <= 0 {
		c.MaxWorkers = 1
	}
	if c.MaxWorkers > 4 {
		c.MaxWorkers = 4
	}
	switch policy.Profile(c.Profile) {
	case policy.SubscriptionOnly, policy.LocalOnly, policy.Metered:
	default:
		return c, fmt.Errorf("unknown profile %q in %s", c.Profile, p)
	}
	if u := c.Deepseek.BaseURL; u != "" && !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://127.0.0.1") && !strings.HasPrefix(u, "http://localhost") {
		return c, fmt.Errorf("[deepseek] base_url must use https (or loopback for testing)")
	}
	return c, nil
}

// Save writes the config atomically with mode 0600.
func Save(c Config) error {
	p, err := Path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	sort.Slice(c.Projects, func(i, j int) bool { return c.Projects[i].Root < c.Projects[j].Root })
	var buf bytes.Buffer
	buf.WriteString("# Fusion user configuration. Edited by `fusion trust`; agents never write this file.\n")
	if err := toml.NewEncoder(&buf).Encode(c); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".config-*.toml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

// ProjectFor returns the trust entry for root (exact match after cleaning).
func (c Config) ProjectFor(root string) (Project, bool) {
	root = filepath.Clean(root)
	for _, p := range c.Projects {
		if filepath.Clean(p.Root) == root {
			return p, true
		}
	}
	return Project{}, false
}

// Trust adds or replaces a project entry.
func (c *Config) Trust(p Project) {
	p.Root = filepath.Clean(p.Root)
	if p.TrustedAt == "" {
		p.TrustedAt = time.Now().UTC().Format(time.RFC3339)
	}
	for i := range c.Projects {
		if filepath.Clean(c.Projects[i].Root) == p.Root {
			c.Projects[i] = p
			return
		}
	}
	c.Projects = append(c.Projects, p)
}

// Untrust removes a project entry; reports whether it existed.
func (c *Config) Untrust(root string) bool {
	root = filepath.Clean(root)
	for i := range c.Projects {
		if filepath.Clean(c.Projects[i].Root) == root {
			c.Projects = append(c.Projects[:i], c.Projects[i+1:]...)
			return true
		}
	}
	return false
}

// Manifest is the optional, untrusted project file fusion.toml.
type Manifest struct {
	Allow        []string `toml:"allow"`
	DenyPaths    []string `toml:"deny_paths"`
	Test         string   `toml:"test"`
	MaxFileBytes int      `toml:"max_file_bytes"`
}

// LoadManifest reads <root>/fusion.toml if present.
func LoadManifest(root string) (Manifest, bool, error) {
	var m Manifest
	fi, err := os.Lstat(filepath.Join(root, "fusion.toml"))
	if errors.Is(err, os.ErrNotExist) {
		return m, false, nil
	}
	if err != nil {
		return m, false, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > 64*1024 {
		return m, false, fmt.Errorf("fusion.toml must be a regular file under 64 KiB")
	}
	b, err := os.ReadFile(filepath.Join(root, "fusion.toml"))
	if err != nil {
		return m, false, err
	}
	if _, err := toml.Decode(string(b), &m); err != nil {
		return m, false, fmt.Errorf("parse fusion.toml: %w", err)
	}
	return m, true, nil
}

// Effective is the intersection of user trust and the project manifest.
type Effective struct {
	Trusted       bool
	Allowed       []string
	WorkerProfile string
	DenyPaths     []string
	Test          string
	MaxFileBytes  int
	Profile       policy.Profile
	MaxWorkers    int
	ClaudePlan    string
	Notes         []string
}

// Resolve computes effective policy for a project root. The manifest may only
// remove destinations and add path denials; it can never add a destination.
func Resolve(c Config, root string) (Effective, error) {
	e := Effective{Profile: policy.Profile(c.Profile), MaxWorkers: c.MaxWorkers, WorkerProfile: "isolated"}
	p, ok := c.ProjectFor(root)
	if ok {
		e.Trusted = true
		e.Allowed = append([]string{}, p.Allow...)
		if p.WorkerProfile != "" {
			e.WorkerProfile = p.WorkerProfile
		}
		e.ClaudePlan = p.ClaudePlan
	}
	m, found, err := LoadManifest(root)
	if err != nil {
		return e, err
	}
	if found {
		if len(m.Allow) > 0 {
			before := e.Allowed
			e.Allowed = intersect(e.Allowed, m.Allow)
			for _, a := range m.Allow {
				if !contains(before, a) {
					e.Notes = append(e.Notes, "fusion.toml asked to allow "+a+" but only user trust can grant destinations (ignored)")
				}
			}
		}
		e.DenyPaths = m.DenyPaths
		e.Test = m.Test
		e.MaxFileBytes = m.MaxFileBytes
	}
	return e, nil
}

// AllowsDestination reports whether the project may send packets to agent.
func (e Effective) AllowsDestination(agent string) bool {
	return e.Trusted && contains(e.Allowed, agent)
}

// Denied reports whether a relative path matches a manifest deny pattern.
// Patterns use path.Match syntax; a trailing "/**" matches a whole subtree.
func (e Effective) Denied(rel string) bool {
	rel = path.Clean(strings.TrimPrefix(rel, "./"))
	for _, pat := range e.DenyPaths {
		pat = path.Clean(strings.TrimPrefix(pat, "./"))
		if strings.HasSuffix(pat, "/**") {
			prefix := strings.TrimSuffix(pat, "/**")
			if rel == prefix || strings.HasPrefix(rel, prefix+"/") {
				return true
			}
			continue
		}
		if ok, _ := path.Match(pat, rel); ok {
			return true
		}
	}
	return false
}

func intersect(a, b []string) []string {
	var out []string
	for _, x := range a {
		if contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
