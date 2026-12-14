package packet

import (
	"path"
	"regexp"
	"strings"
)

// CanaryMarker is the synthetic secret marker used by fixtures and tests.
// Any file containing it is excluded.
const CanaryMarker = "FUSION-CANARY"

var deniedComponents = map[string]bool{
	".git": true, ".ssh": true, ".aws": true, ".gnupg": true, ".docker": true,
	"keys": true, "secrets": true, ".secrets": true, ".kube": true,
}

var deniedNames = map[string]bool{
	".npmrc": true, ".netrc": true, ".pypirc": true, ".pgpass": true,
	"auth.json": true, "credentials": true, "credentials.json": true,
	".git-credentials": true, "id_rsa": true, "id_ed25519": true, "id_ecdsa": true, "id_dsa": true,
}

var deniedSuffixes = []string{".pem", ".key", ".p12", ".pfx", ".kdbx", ".keystore", ".jks", ".ppk"}

// DeniedName returns a reason if a relative path names a likely-secret file.
func DeniedName(rel string) string {
	parts := strings.Split(rel, "/")
	for _, p := range parts[:len(parts)-1] {
		if deniedComponents[strings.ToLower(p)] {
			return "path is in a protected directory (" + p + ")"
		}
	}
	base := strings.ToLower(path.Base(rel))
	if deniedComponents[base] {
		return "protected directory"
	}
	if base == ".env" || strings.HasPrefix(base, ".env.") || strings.HasSuffix(base, ".env") {
		return "environment files are never shared"
	}
	if deniedNames[base] || strings.HasPrefix(base, "id_rsa") || strings.HasPrefix(base, "id_ed25519") || strings.HasPrefix(base, "id_ecdsa") {
		return "credential files are never shared"
	}
	for _, s := range deniedSuffixes {
		if strings.HasSuffix(base, s) {
			return "key/certificate files are never shared"
		}
	}
	return ""
}

var secretPatterns = []struct {
	re     *regexp.Regexp
	reason string
}{
	{regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`), "contains a private key"},
	{regexp.MustCompile(regexp.QuoteMeta(CanaryMarker)), "contains a secret canary"},
	{regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`), "contains an AWS access key id"},
	{regexp.MustCompile(`\bsk-(?:ant-|proj-)?[A-Za-z0-9_\-]{20,}`), "contains an API key"},
	{regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{30,}`), "contains a GitHub token"},
	{regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`), "contains a GitHub token"},
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`), "contains a Slack token"},
	{regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{35}\b`), "contains a Google API key"},
	{regexp.MustCompile(`(?i)\b(?:password|passwd|secret|api[_-]?key|access[_-]?token|auth[_-]?token|client[_-]?secret)\b["']?\s*[:=]\s*["'][^"'\s]{8,}["']`), "contains a hard-coded credential"},
	{regexp.MustCompile(`(?i)\b(?:mongodb(?:\+srv)?|postgres(?:ql)?|mysql|redis|amqp)://[^\s:/@]+:[^\s@/]+@`), "contains a connection string with a password"},
}

// ScanContent returns a reason if data looks like it contains a secret.
func ScanContent(data []byte) string {
	for _, p := range secretPatterns {
		if p.re.Match(data) {
			return p.reason
		}
	}
	return ""
}
