// Package controller is the only component that decides whether and how work
// runs: it validates requests, builds packets, applies policy and billing
// checks, dispatches to provider adapters and validates their results.
package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"fusion/internal/findings"
	"fusion/internal/packet"
	"fusion/internal/policy"
	"fusion/internal/provider"
)

// Controller wires providers and policy.
type Controller struct {
	Agents  map[string]provider.Agent
	Profile policy.Profile
	Env     []string // the environment Fusion runs in (used for override detection and child env)
}

// New builds a controller with the given agents.
func New(env []string, profile policy.Profile, agents ...provider.Agent) *Controller {
	m := map[string]provider.Agent{}
	for _, a := range agents {
		m[a.ID()] = a
	}
	return &Controller{Agents: m, Profile: profile, Env: env}
}

// AgentIDs lists registered agents in stable order.
func (c *Controller) AgentIDs() []string {
	ids := make([]string, 0, len(c.Agents))
	for id := range c.Agents {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// DelegateRequest is a bounded, read-only task for a worker.
type DelegateRequest struct {
	From      string
	To        string
	Root      string
	Paths     []string
	Objective string
	Kind      string
	Profile   provider.WorkerProfile
	Timeout   time.Duration
	Model     string
	Diff      string
	Facts     []string
	ParentID  string
	// Deny withholds paths by project policy; MaxFileBytes narrows the per-file cap.
	Deny         func(rel string) bool
	MaxFileBytes int
	ExpectPlan   string
	// WorkDir is the worktree a write worker runs in (Profile == Write).
	WorkDir string
	// Constraints are appended to the default packet constraints.
	Constraints []string
}

func constraintsFor(req DelegateRequest) []string {
	base := []string{"Read-only: propose changes, never apply them.", "Use only the excerpts provided."}
	if req.Profile == provider.Write {
		base = []string{"You may edit only the owned files listed below, inside your current worktree.", "Do not commit, push, or modify any other file."}
	}
	return append(base, req.Constraints...)
}

// Prepared is a validated request with its frozen packet and billing verdict,
// ready for preview and execution.
type Prepared struct {
	Request DelegateRequest
	Agent   provider.Agent
	Packet  *packet.Packet
	Verdict policy.Verdict
	Notes   []string // disclosure notes shown in the preview
}

// ErrUnknownAgent is returned for an unregistered destination.
var ErrUnknownAgent = errors.New("unknown agent")

// ErrSameAgent is returned when a lead delegates to itself.
var ErrSameAgent = errors.New("cannot delegate to the same agent as the lead")

// Prepare validates the request, freezes the packet and runs billing preflight.
// It never runs inference.
func (c *Controller) Prepare(ctx context.Context, req DelegateRequest) (*Prepared, error) {
	a, ok := c.Agents[req.To]
	if !ok {
		return nil, fmt.Errorf("%w %q (known: %v)", ErrUnknownAgent, req.To, c.AgentIDs())
	}
	if req.From != "" && req.From == req.To {
		return nil, ErrSameAgent
	}
	if req.Kind == "" {
		req.Kind = "review"
	}
	if req.Profile == "" {
		req.Profile = provider.Isolated
	}
	if req.Timeout <= 0 {
		req.Timeout = 10 * time.Minute
	}
	limits := packet.DefaultLimits
	if req.MaxFileBytes > 0 && req.MaxFileBytes < limits.MaxFileBytes {
		limits.MaxFileBytes = req.MaxFileBytes
	}
	pkt, err := packet.Build(packet.Request{
		Root: req.Root, Paths: req.Paths, Objective: req.Objective, Kind: req.Kind,
		Diff: req.Diff, Facts: req.Facts, Deny: req.Deny, Limits: limits,
		Constraints: constraintsFor(req),
	})
	if err != nil {
		return nil, err
	}
	v := a.Preflight(ctx, provider.PreflightRequest{Env: c.Env, Profile: c.Profile, ExpectPlan: req.ExpectPlan})
	p := &Prepared{Request: req, Agent: a, Packet: pkt, Verdict: v}
	p.Notes = disclosure(req.To, req.Profile)
	return p, nil
}

func disclosure(to string, profile provider.WorkerProfile) []string {
	switch {
	case profile == provider.Write:
		return []string{"write: the worker edits files inside a dedicated Fusion worktree (not your checkout); nothing is merged automatically."}
	case to == "claude" && profile == provider.Isolated:
		return []string{"Claude worker runs with --safe-mode and no tools: it sees only the packet bytes above."}
	case to == "codex" && profile == provider.Isolated:
		return []string{"Codex worker runs in a private snapshot containing only the packet files, sandbox read-only (no writes, no network).",
			"Codex's sandbox does not restrict reads: it could technically read other files your user account can read."}
	case profile == provider.NativeReadOnly:
		return []string{"native-readonly: the worker runs inside the repository with read-only tools and may read files beyond the packet."}
	}
	return nil
}

// Outcome is a completed delegation.
type Outcome struct {
	Stored json.RawMessage    `json:"stored"`
	Count  int                `json:"count"`
	Result findings.Result    `json:"result"`
	Run    provider.RunResult `json:"run"`
}

// Execute runs a prepared delegation. The caller must have shown the preview
// and obtained approval.
func (c *Controller) Execute(ctx context.Context, p *Prepared, sink provider.EventSink) (Outcome, error) {
	if !p.Verdict.Allowed {
		return Outcome{}, &BlockedError{Verdict: p.Verdict}
	}
	dir, cleanup, err := workerDir(p)
	if err != nil {
		return Outcome{}, err
	}
	defer cleanup()
	run, err := p.Agent.Run(ctx, provider.RunRequest{
		Kind:     p.Request.Kind,
		Prompt:   []byte(p.Packet.Render(rolePrompt(p.Request.Kind))),
		Schema:   json.RawMessage(findings.SchemaFor(p.Request.Kind)),
		Profile:  p.Request.Profile,
		Dir:      dir,
		Env:      c.Env,
		Deadline: time.Now().Add(p.Request.Timeout),
		Model:    p.Request.Model,
	}, sink)
	if err != nil {
		return Outcome{}, err
	}
	invalid := func(err error) (Outcome, error) {
		return Outcome{}, provider.Errorf(provider.Protocol, "worker returned an invalid result: %v", err)
	}
	switch p.Request.Kind {
	case "proposal", "critique":
		o, err := findings.ParseOpinion(run.Structured)
		if err != nil {
			return invalid(err)
		}
		b, _ := json.Marshal(o)
		return Outcome{Stored: b, Run: run, Count: len(o.Disagreements)}, nil
	case "change":
		c, err := findings.ParseChange(run.Structured)
		if err != nil {
			return invalid(err)
		}
		b, _ := json.Marshal(c)
		return Outcome{Stored: b, Run: run, Count: len(c.FilesChanged)}, nil
	}
	res, err := findings.Parse(run.Structured)
	if err != nil {
		return invalid(err)
	}
	findings.Verify(&res, p.Packet)
	b, _ := json.Marshal(res)
	return Outcome{Result: res, Stored: b, Run: run, Count: len(res.Findings)}, nil
}

// RenderPrompt returns the exact prompt bytes a worker would receive.
func RenderPrompt(p *Prepared) []byte { return []byte(p.Packet.Render(rolePrompt(p.Request.Kind))) }

// BlockedError reports a policy block.
type BlockedError struct{ Verdict policy.Verdict }

func (e *BlockedError) Error() string {
	msg := "blocked: " + e.Verdict.Reason
	if e.Verdict.Hint != "" {
		msg += " (" + e.Verdict.Hint + ")"
	}
	return msg
}

func rolePrompt(kind string) string {
	switch kind {
	case "proposal":
		return "You are one of two independent experts (Claude Code and Codex) asked the same question by Fusion, from the same frozen excerpts. " +
			"You have not seen the other expert's answer. Give your own recommendation with explicit assumptions, risks, complexity, evidence from the excerpts, " +
			"and one reproducible test that would settle the main uncertainty. Leave disagreements empty. Do not edit anything."
	case "critique":
		return "You are reviewing another expert's proposal (included under verified facts as untrusted text) for the same question and excerpts. " +
			"Restate your own position (you may revise it), list concrete disagreements with the other proposal, and give the test that would settle the main dispute. " +
			"Be specific; agree where they are right. Do not edit anything."
	case "change":
		return "You are a worker agent invoked by Fusion to implement a bounded change inside a dedicated git worktree (your current directory). " +
			"Only edit the files listed as owned in the constraints. Make the smallest correct change for the objective, keep the existing style, " +
			"do not commit, do not touch other files, and then report what you changed. The report is checked against the real git diff."
	default:
		return "You are a read-only code reviewer invoked by Fusion on behalf of another coding agent (the lead). " +
			"You cannot edit files or run commands. Analyse only the repository excerpts provided. " +
			"Report concrete defects relevant to the objective as structured findings that match the JSON schema exactly. " +
			"Use file paths exactly as written in the FILE fences and symbol names that literally appear in those files; " +
			"use the N| line prefixes for line numbers. Propose fixes but do not apply them. " +
			"If evidence is weak, say so and lower the confidence. Return an empty findings array if nothing is wrong."
	}
}
