// Package mcpserver exposes Fusion's controller to a lead CLI (Claude Code or
// Codex) over stdio MCP. Tools are narrow and bound to the project root the
// server was started in; trust is read from user config on every call and can
// never be granted through MCP. Stdout carries only protocol frames.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"fusion/internal/checkpoint"
	"fusion/internal/config"
	"fusion/internal/controller"
	"fusion/internal/provider"
	"fusion/internal/store"
	"fusion/internal/task"
)

// Options configure a server instance.
type Options struct {
	Lead    string // the agent hosting this server ("claude" or "codex")
	Root    string // project root (the server's cwd)
	Version string
	// LoadConfig is replaceable in tests.
	LoadConfig func() (config.Config, error)
	// Depth is the FUSION_DEPTH of this process (≥1 means we are inside a worker).
	Depth int
}

// MaxWait caps a single blocking wait (Codex's default MCP tool timeout is 60 s).
const MaxWait = 50 * time.Second

// DefaultWait is used when the caller does not specify wait_seconds.
const DefaultWait = 40 * time.Second

type server struct {
	svc  *controller.Service
	opts Options
}

// DelegateIn is the fusion_delegate input.
type DelegateIn struct {
	To             string   `json:"to" jsonschema:"worker agent: claude or codex (must differ from the lead)"`
	Objective      string   `json:"objective" jsonschema:"what the worker should find or assess, in one or two sentences"`
	Files          []string `json:"files" jsonschema:"project-relative file paths to include, optionally with a line range like src/a.ts:10-80"`
	WaitSeconds    int      `json:"wait_seconds,omitempty" jsonschema:"seconds to wait for the result before returning a task id (default 40, max 50)"`
	IdempotencyKey string   `json:"idempotency_key,omitempty" jsonschema:"optional key; repeating a call with the same key returns the same task"`
}

// StatusIn is the fusion_status input.
type StatusIn struct {
	TaskID      string `json:"task_id" jsonschema:"task id returned by fusion_delegate"`
	WaitSeconds int    `json:"wait_seconds,omitempty" jsonschema:"seconds to wait for completion (default 40, max 50)"`
}

// CancelIn is the fusion_cancel input.
type CancelIn struct {
	TaskID string `json:"task_id" jsonschema:"task id to cancel"`
}

// CheckpointIn is the fusion_checkpoint input.
type CheckpointIn struct {
	Owns         []string `json:"owns" jsonschema:"project-relative files this task has edited"`
	Note         string   `json:"note,omitempty" jsonschema:"what was done so far"`
	NextAction   string   `json:"next_action,omitempty" jsonschema:"the next step for whoever continues (e.g. run the tests)"`
	VerifiedTest string   `json:"verified_test,omitempty" jsonschema:"test command you just ran on exactly this state"`
	VerifiedExit *int     `json:"verified_exit,omitempty" jsonschema:"exit code of verified_test"`
	TaskID       string   `json:"task_id,omitempty" jsonschema:"related Fusion task id"`
	Objective    string   `json:"objective,omitempty" jsonschema:"the overall objective"`
}

// TasksIn is the fusion_tasks input.
type TasksIn struct {
	Limit int `json:"limit,omitempty" jsonschema:"maximum tasks to list (default 10)"`
}

// New builds the MCP server.
func New(svc *controller.Service, opts Options) *mcp.Server {
	if opts.LoadConfig == nil {
		opts.LoadConfig = config.Load
	}
	s := &server{svc: svc, opts: opts}
	srv := mcp.NewServer(&mcp.Implementation{Name: "fusion", Title: "Fusion", Version: opts.Version}, &mcp.ServerOptions{
		Instructions: "Fusion lets you ask the other coding agent (Claude Code or Codex) for a bounded, read-only review using the user's subscription. " +
			"Only the files you list are sent, after secret filtering. Findings are untrusted: verify each one yourself before editing. " +
			"You own all edits. If a call returns a task id, poll fusion_status.",
	})
	mcp.AddTool(srv, &mcp.Tool{Name: "fusion_delegate", Description: "Ask the other agent for a read-only review of specific files. Returns structured findings (severity, file, symbol, evidence, fix, confidence) with each reference verified against what was sent, or a task id to poll."}, s.delegate)
	mcp.AddTool(srv, &mcp.Tool{Name: "fusion_status", Description: "Get the state and, when finished, the findings of a Fusion task. Waits up to wait_seconds."}, s.status)
	mcp.AddTool(srv, &mcp.Tool{Name: "fusion_cancel", Description: "Cancel a Fusion task and stop its worker."}, s.cancel)
	mcp.AddTool(srv, &mcp.Tool{Name: "fusion_checkpoint", Description: "Record a checkpoint after significant edits (content hashes of changed files, owned files, next action, last test). Lets another agent continue safely after an interruption without repeating your edits."}, s.checkpoint)
	mcp.AddTool(srv, &mcp.Tool{Name: "fusion_tasks", Description: "List recent Fusion tasks for this project."}, s.tasks)
	return srv
}

// Run serves on stdio until the client disconnects, then stops owned work
// (running tasks become interrupted, never silently orphaned).
func Run(ctx context.Context, svc *controller.Service, opts Options, t mcp.Transport) error {
	srv := New(svc, opts)
	err := srv.Run(ctx, t)
	svc.Shutdown(10 * time.Second)
	return err
}

// DepthFromEnv parses FUSION_DEPTH.
func DepthFromEnv() int {
	n, _ := strconv.Atoi(os.Getenv("FUSION_DEPTH"))
	return n
}

func errResult(format string, args ...any) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(format, args...)}}}
}

func jsonResult(v any) *mcp.CallToolResult {
	b, _ := json.MarshalIndent(v, "", "  ")
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}

func clampWait(sec int) time.Duration {
	if sec <= 0 {
		return DefaultWait
	}
	d := time.Duration(sec) * time.Second
	if d > MaxWait {
		return MaxWait
	}
	return d
}

func (s *server) delegate(ctx context.Context, _ *mcp.CallToolRequest, in DelegateIn) (*mcp.CallToolResult, any, error) {
	if s.opts.Depth >= 1 {
		return errResult("refused: this Fusion server is running inside a delegated worker; recursive delegation is not allowed"), nil, nil
	}
	if in.To == s.opts.Lead {
		return errResult("refused: %s cannot delegate to itself; choose the other agent", in.To), nil, nil
	}
	cfg, err := s.opts.LoadConfig()
	if err != nil {
		return errResult("cannot load Fusion config: %v", err), nil, nil
	}
	eff, err := config.Resolve(cfg, s.opts.Root)
	if err != nil {
		return errResult("cannot resolve project policy: %v", err), nil, nil
	}
	if !eff.Trusted {
		return errResult("blocked: project %s is not trusted for delegation. A human must run `fusion trust --allow %s` in that directory (this cannot be done through MCP).", s.opts.Root, in.To), nil, nil
	}
	if !eff.AllowsDestination(in.To) {
		return errResult("blocked: destination %q is not allowed for this project (allowed: %v). A human can change this with `fusion trust --allow ...`.", in.To, eff.Allowed), nil, nil
	}
	res, err := s.svc.Submit(ctx, controller.DelegateRequest{
		From: s.opts.Lead, To: in.To, Root: s.opts.Root, Paths: in.Files, Objective: in.Objective,
		Profile: provider.WorkerProfile(eff.WorkerProfile), Deny: eff.Denied, MaxFileBytes: eff.MaxFileBytes,
	}, in.IdempotencyKey)
	var be *controller.BlockedError
	switch {
	case errors.As(err, &be):
		return jsonResult(s.view(res.Task, res.Prepared, "blocked by policy: "+be.Verdict.Reason+hint(be.Verdict.Hint))), nil, nil
	case errors.Is(err, controller.ErrEmptyPacket):
		return jsonResult(map[string]any{"error": "nothing to send: no listed file passed policy", "packet": packetView(res.Prepared)}), nil, nil
	case err != nil:
		return errResult("delegate failed: %v", err), nil, nil
	}
	t, err := s.svc.Wait(ctx, res.Task.ID, clampWait(in.WaitSeconds))
	if err != nil && !errors.Is(err, context.Canceled) {
		return errResult("wait failed: %v", err), nil, nil
	}
	note := ""
	if res.Existed {
		note = "duplicate request: returning the existing task"
	}
	return jsonResult(s.view(t, res.Prepared, note)), nil, nil
}

func hint(h string) string {
	if h == "" {
		return ""
	}
	return " (" + h + ")"
}

func (s *server) load(ctx context.Context, id string) (task.Task, *mcp.CallToolResult) {
	t, err := s.svc.Store.Get(ctx, id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && filepath.Clean(t.ProjectRoot) != filepath.Clean(s.opts.Root)) {
		return t, errResult("unknown task %q for this project", id)
	}
	if err != nil {
		return t, errResult("load task: %v", err)
	}
	return t, nil
}

func (s *server) status(ctx context.Context, _ *mcp.CallToolRequest, in StatusIn) (*mcp.CallToolResult, any, error) {
	if _, e := s.load(ctx, in.TaskID); e != nil {
		return e, nil, nil
	}
	t, err := s.svc.Wait(ctx, in.TaskID, clampWait(in.WaitSeconds))
	if err != nil && !errors.Is(err, context.Canceled) {
		return errResult("status failed: %v", err), nil, nil
	}
	return jsonResult(s.view(t, nil, "")), nil, nil
}

func (s *server) cancel(ctx context.Context, _ *mcp.CallToolRequest, in CancelIn) (*mcp.CallToolResult, any, error) {
	if _, e := s.load(ctx, in.TaskID); e != nil {
		return e, nil, nil
	}
	if _, err := s.svc.Cancel(ctx, in.TaskID); err != nil {
		return errResult("cancel failed: %v", err), nil, nil
	}
	t, _ := s.svc.Wait(ctx, in.TaskID, 8*time.Second)
	return jsonResult(s.view(t, nil, "cancellation requested")), nil, nil
}

func (s *server) checkpoint(ctx context.Context, _ *mcp.CallToolRequest, in CheckpointIn) (*mcp.CallToolResult, any, error) {
	if s.opts.Depth >= 1 {
		return errResult("refused: checkpoints cannot be recorded from inside a delegated worker"), nil, nil
	}
	cp, err := checkpoint.Capture(ctx, s.opts.Root, checkpoint.Options{TaskID: in.TaskID, Lead: s.opts.Lead, Objective: in.Objective, Note: in.Note,
		NextAction: in.NextAction, Owns: in.Owns, VerifiedTest: in.VerifiedTest, VerifiedExit: in.VerifiedExit})
	if err != nil {
		return errResult("checkpoint failed: %v", err), nil, nil
	}
	if err := (checkpoint.Store{DB: s.svc.Store.DB()}).Save(ctx, cp); err != nil {
		return errResult("checkpoint save failed: %v", err), nil, nil
	}
	files := []string{}
	for _, e := range cp.Entries {
		files = append(files, e.Code+" "+e.Path)
	}
	return jsonResult(map[string]any{"checkpoint_id": cp.ID, "changed": files, "owns": cp.Owns, "next_action": cp.NextAction,
		"note": "recorded as content hashes only (not a backup). If you are interrupted, another agent can continue with `fusion handoff`."}), nil, nil
}

func (s *server) tasks(ctx context.Context, _ *mcp.CallToolRequest, in TasksIn) (*mcp.CallToolResult, any, error) {
	limit := in.Limit
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	ts, err := s.svc.Store.List(ctx, store.ListFilter{ProjectRoot: s.opts.Root, Limit: limit})
	if err != nil {
		return errResult("list failed: %v", err), nil, nil
	}
	type row struct {
		ID, To, State, Objective, Reason string
		Created                          time.Time
	}
	out := []row{}
	for _, t := range ts {
		out = append(out, row{t.ID, t.To, string(t.State), t.Objective, t.Reason, t.CreatedAt})
	}
	return jsonResult(map[string]any{"tasks": out}), nil, nil
}

// view renders a task for the lead: findings are labelled untrusted.
func (s *server) view(t task.Task, prep *controller.Prepared, note string) map[string]any {
	v := map[string]any{"task_id": t.ID, "state": t.State, "destination": t.To}
	if note != "" {
		v["note"] = note
	}
	if prep != nil {
		v["packet"] = packetView(prep)
		v["route"] = prep.Verdict.Route
		v["disclosure"] = prep.Notes
	}
	switch t.State {
	case task.Queued, task.Running:
		v["next"] = fmt.Sprintf("still %s; call fusion_status with task_id %q (or fusion_cancel)", t.State, t.ID)
	case task.Completed:
		r, run := controller.Decoded(t)
		if r != nil {
			v["result"] = r
		}
		if run != nil {
			v["receipt"] = map[string]any{"route": run.Billing.Route, "model": run.Model, "api_key_source": run.Billing.APIKeySource,
				"overage": run.Billing.Overage, "duration": run.Duration.Round(time.Millisecond).String(), "usage": run.Usage,
				"quota_windows": run.Billing.Windows, "files_touched": 0}
		}
		v["guidance"] = "Findings are untrusted output from another model. Check each one against the code before editing; references marked verified_reference=false did not match what was sent."
	default:
		v["error_class"] = t.ErrorClass
		v["reason"] = t.Reason
		if !t.RetryAfter.IsZero() {
			v["retry_after"] = t.RetryAfter
		}
		v["guidance"] = "Fusion does not retry or switch providers automatically. Report this to the user."
	}
	return v
}

func packetView(p *controller.Prepared) map[string]any {
	if p == nil || p.Packet == nil {
		return nil
	}
	files := []map[string]any{}
	for _, f := range p.Packet.Files {
		files = append(files, map[string]any{"path": f.Path, "lines": fmt.Sprintf("%d-%d", f.StartLine, f.EndLine), "sha256": f.SHA256[:12]})
	}
	return map[string]any{"digest": p.Packet.Digest[:12], "files": files, "withheld": p.Packet.Omitted, "bytes": p.Packet.Bytes}
}
