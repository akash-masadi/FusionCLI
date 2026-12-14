package proc

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// allowedEnv lists variables passed through to provider children. Everything
// else (API keys, tokens, sockets, loader variables, proxies) is dropped.
var allowedEnv = map[string]bool{
	"HOME": true, "PATH": true, "USER": true, "LOGNAME": true, "SHELL": true,
	"TMPDIR": true, "LANG": true, "TERM": true, "TZ": true,
	"__CF_USER_TEXT_ENCODING": true, "CLAUDE_CONFIG_DIR": true, "CODEX_HOME": true,
	"SSL_CERT_FILE": true, "SSL_CERT_DIR": true, "NO_COLOR": true,
}

var allowedPrefixes = []string{"LC_", "XDG_"}

// ChildEnv builds the allowlisted environment for a provider child from the
// parent environment, then appends extra KEY=VALUE pairs (which win).
func ChildEnv(parent []string, extra ...string) []string {
	out := make([]string, 0, len(parent)+len(extra))
	overridden := map[string]bool{}
	for _, kv := range extra {
		if k, _, ok := strings.Cut(kv, "="); ok {
			overridden[k] = true
		}
	}
	for _, kv := range parent {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || overridden[k] {
			continue
		}
		if allowedEnv[k] || hasAllowedPrefix(k) {
			out = append(out, kv)
		}
	}
	return append(out, extra...)
}

func hasAllowedPrefix(k string) bool {
	for _, p := range allowedPrefixes {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}

// Resolve finds an executable: an explicit override (e.g. FUSION_CLAUDE_BIN)
// wins, otherwise PATH lookup. The result is always absolute.
func Resolve(name, override string) (string, error) {
	p := override
	if p == "" {
		var err error
		p, err = exec.LookPath(name)
		if err != nil {
			return "", err
		}
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if fi.IsDir() || fi.Mode().Perm()&0o111 == 0 {
		return "", fmt.Errorf("%s is not an executable file", abs)
	}
	return abs, nil
}
