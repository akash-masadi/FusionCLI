// Package provider defines the native-agent and endpoint interfaces and the
// shared error classification. Adapters live in sub-packages.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"fusion/internal/policy"
)

// Class classifies provider failures so the controller can react correctly.
type Class string

const (
	QuotaExhausted   Class = "quota_exhausted"
	RateLimited      Class = "rate_limited"
	ContextOverflow  Class = "context_overflow"
	PermissionDenied Class = "permission_denied"
	AuthFailed       Class = "auth_failed"
	Network          Class = "network"
	BillingMismatch  Class = "billing_mismatch"
	Protocol         Class = "protocol"
	Cancelled        Class = "cancelled"
	Timeout          Class = "timeout"
	Unavailable      Class = "unavailable"
	Unknown          Class = "unknown"
)

// Error is a classified provider failure.
type Error struct {
	Class      Class     `json:"class"`
	Msg        string    `json:"message"`
	Retryable  bool      `json:"retryable"`
	RetryAfter time.Time `json:"retry_after,omitempty"`
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Class, e.Msg) }

// Errorf builds a classified error.
func Errorf(c Class, format string, args ...any) *Error {
	return &Error{Class: c, Msg: fmt.Sprintf(format, args...), Retryable: c == Network}
}

// ClassOf extracts the class of err (Unknown if unclassified).
func ClassOf(err error) Class {
	var pe *Error
	if errors.As(err, &pe) {
		return pe.Class
	}
	if errors.Is(err, context.Canceled) {
		return Cancelled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return Timeout
	}
	return Unknown
}

// WorkerProfile controls what a worker can see and do.
type WorkerProfile string

const (
	// Isolated sends only packet bytes; no repository access where enforceable.
	Isolated WorkerProfile = "isolated"
	// NativeReadOnly runs inside the repo with native instructions, read-only tools.
	NativeReadOnly WorkerProfile = "native-readonly"
	// Write edits files inside a dedicated Fusion-owned worktree (never the user's checkout).
	Write WorkerProfile = "write"
)

// RunRequest is one bounded worker run.
type RunRequest struct {
	TaskID   string
	Kind     string
	Prompt   []byte
	Schema   json.RawMessage
	Profile  WorkerProfile
	Dir      string
	Env      []string // parent environment; adapters build an allowlisted child env
	Deadline time.Time
	Model    string
}

// Usage is observed or estimated usage. Source says which.
type Usage struct {
	InputTokens       int64   `json:"input_tokens"`
	CachedInputTokens int64   `json:"cached_input_tokens"`
	OutputTokens      int64   `json:"output_tokens"`
	CostUSDEstimate   float64 `json:"cost_usd_estimate,omitempty"`
	Source            string  `json:"source"`
}

// QuotaWindow is a provider-reported utilization window.
type QuotaWindow struct {
	Name        string    `json:"name"`
	UsedPercent float64   `json:"used_percent"`
	ResetsAt    time.Time `json:"resets_at,omitempty"`
	Status      string    `json:"status,omitempty"`
}

// ObservedBilling is what the provider itself reported about the route used.
type ObservedBilling struct {
	Route        string        `json:"route"`
	APIKeySource string        `json:"api_key_source,omitempty"`
	Overage      string        `json:"overage,omitempty"`
	Plan         string        `json:"plan,omitempty"`
	Windows      []QuotaWindow `json:"windows,omitempty"`
}

// RunResult is a successful worker run.
type RunResult struct {
	Structured json.RawMessage `json:"structured"`
	SessionRef string          `json:"session_ref,omitempty"`
	Model      string          `json:"model,omitempty"`
	Usage      Usage           `json:"usage"`
	Billing    ObservedBilling `json:"billing"`
	Duration   time.Duration   `json:"duration"`
}

// Event is a progress event streamed during a run.
type Event struct {
	Kind string    `json:"kind"` // start | init | progress | tool | rate_limit | retry | done
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

// EventSink receives progress events; it must not block for long.
type EventSink func(Event)

// Discovery is non-inference information about an installed agent.
type Discovery struct {
	ID         string   `json:"id"`
	Installed  bool     `json:"installed"`
	Path       string   `json:"path,omitempty"`
	Version    string   `json:"version,omitempty"`
	LoggedIn   string   `json:"logged_in"` // yes | no | unknown
	AuthMethod string   `json:"auth_method,omitempty"`
	Plan       string   `json:"plan,omitempty"`
	Notes      []string `json:"notes,omitempty"`
}

// Capability is one row of the capability matrix.
type Capability struct {
	Name   string `json:"name"`
	Status string `json:"status"` // verified | documented | unsupported | blocked | unknown
	Note   string `json:"note,omitempty"`
}

// PreflightRequest carries what a non-inference billing check needs.
type PreflightRequest struct {
	Env     []string
	Profile policy.Profile
	// ExpectPlan, if set, must equal the plan reported by the provider
	// (recorded at `fusion trust` time); a change blocks the run.
	ExpectPlan string
}

// Estimator is implemented by metered routes to reserve a worst-case cost
// before dispatch.
type Estimator interface {
	Estimate(prompt []byte) float64
}

// Agent is a native coding agent driven headlessly as a worker. Model
// endpoints (e.g. DeepSeek) implement the same interface but refuse any
// profile other than Isolated and never get tools or file access.
type Agent interface {
	ID() string
	Route() string
	Discover(ctx context.Context) Discovery
	Preflight(ctx context.Context, req PreflightRequest) policy.Verdict
	Run(ctx context.Context, req RunRequest, sink EventSink) (RunResult, error)
	Capabilities() []Capability
}
