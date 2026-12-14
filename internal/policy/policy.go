// Package policy holds profiles, billing-override detection and verdicts.
// It never reads or returns secret values: only variable names.
package policy

import (
	"sort"
	"strings"
)

// Profile selects which access routes may be used.
type Profile string

const (
	// SubscriptionOnly allows only official CLIs on the user's subscription logins.
	SubscriptionOnly Profile = "subscription-only"
	// LocalOnly allows only local inference endpoints.
	LocalOnly Profile = "local-only"
	// Metered allows explicitly configured pay-per-use routes.
	Metered Profile = "metered"
)

// BillingClass describes how a route is paid for.
type BillingClass string

const (
	BillingSubscription BillingClass = "subscription"
	BillingLocal        BillingClass = "local"
	BillingMetered      BillingClass = "metered"
	BillingUnknown      BillingClass = "unknown"
)

// overrideVars maps billing-affecting variables to the providers they affect.
var overrideVars = map[string][]string{
	"ANTHROPIC_API_KEY":         {"claude"},
	"ANTHROPIC_AUTH_TOKEN":      {"claude"},
	"ANTHROPIC_BASE_URL":        {"claude"},
	"CLAUDE_CODE_USE_BEDROCK":   {"claude"},
	"CLAUDE_CODE_USE_VERTEX":    {"claude"},
	"CLAUDE_CODE_USE_FOUNDRY":   {"claude"},
	"OPENAI_API_KEY":            {"codex"},
	"CODEX_API_KEY":             {"codex"},
	"OPENAI_BASE_URL":           {"codex"},
	"GEMINI_API_KEY":            {"agy"},
	"GOOGLE_API_KEY":            {"agy"},
	"GOOGLE_GENAI_USE_VERTEXAI": {"agy"},
	"DEEPSEEK_API_KEY":          {"deepseek"},
	"OPENROUTER_API_KEY":        {"openrouter"},
}

// Override is a billing-affecting variable that is set (value never kept).
type Override struct {
	Name      string   `json:"name"`
	Providers []string `json:"providers"`
}

// DetectOverrides returns the names of set, non-empty billing variables.
func DetectOverrides(env []string) []Override {
	var out []Override
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || v == "" {
			continue
		}
		if provs, hit := overrideVars[k]; hit {
			out = append(out, Override{Name: k, Providers: provs})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// OverridesFor filters overrides relevant to one provider.
func OverridesFor(all []Override, provider string) []string {
	var names []string
	for _, o := range all {
		for _, p := range o.Providers {
			if p == provider {
				names = append(names, o.Name)
			}
		}
	}
	return names
}

// Verdict is the controller's decision about running something.
type Verdict struct {
	Allowed bool         `json:"allowed"`
	Route   string       `json:"route"`
	Billing BillingClass `json:"billing"`
	Reason  string       `json:"reason"`
	Hint    string       `json:"hint,omitempty"`
}

// Allow builds an allowing verdict.
func Allow(route string, billing BillingClass, reason string) Verdict {
	return Verdict{Allowed: true, Route: route, Billing: billing, Reason: reason}
}

// Block builds a blocking verdict.
func Block(route string, billing BillingClass, reason, hint string) Verdict {
	return Verdict{Allowed: false, Route: route, Billing: billing, Reason: reason, Hint: hint}
}

// ProfileAllows reports whether a billing class may run under the profile.
func ProfileAllows(p Profile, b BillingClass) bool {
	switch p {
	case SubscriptionOnly:
		return b == BillingSubscription
	case LocalOnly:
		return b == BillingLocal
	case Metered:
		return b == BillingSubscription || b == BillingLocal || b == BillingMetered
	}
	return false
}
