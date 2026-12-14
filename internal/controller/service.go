package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"fusion/internal/findings"
	"fusion/internal/owner"
	"fusion/internal/packet"
	"fusion/internal/policy"
	"fusion/internal/provider"
	"fusion/internal/store"
	"fusion/internal/task"
)

// Service runs delegations as durable tasks: it persists every transition,
// admits work through global worker slots, observes cancellation requests
// from any process and reconciles orphans on start.
type Service struct {
	Ctl        *Controller
	Store      *store.Store
	Owner      owner.Owner
	MaxWorkers int
	Alive      func(owner.Owner) bool
	// OnEvent, if set, receives every progress event (e.g. CLI streaming).
	OnEvent func(taskID string, e provider.Event)
	// Metered budget caps (USD estimates); 0 = no cap configured. Metered
	// routes are refused unless both caps are set.
	PerTaskUSDCap, DailyUSDCap float64

	base    context.Context
	stop    context.CancelFunc
	mu      sync.Mutex
	running map[string]context.CancelFunc
	wg      sync.WaitGroup
	poll    time.Duration
}

// NewService builds a service and reconciles orphaned tasks.
func NewService(ctl *Controller, st *store.Store, maxWorkers int) (*Service, []string, error) {
	if maxWorkers <= 0 {
		maxWorkers = 1
	}
	base, stop := context.WithCancel(context.Background())
	s := &Service{Ctl: ctl, Store: st, Owner: owner.Self(), MaxWorkers: maxWorkers, Alive: owner.Alive,
		base: base, stop: stop, running: map[string]context.CancelFunc{}, poll: 250 * time.Millisecond}
	ids, err := st.ReconcileOrphans(context.Background(), s.Alive)
	return s, ids, err
}

// SubmitResult describes a submitted (or deduplicated) task.
type SubmitResult struct {
	Task     task.Task
	Prepared *Prepared
	Existed  bool
}

// IdempotencyKey derives the default deduplication key for a request.
func IdempotencyKey(p *Prepared) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s", p.Packet.Root, p.Request.From, p.Request.To, p.Request.Kind, p.Packet.Digest)))
	return hex.EncodeToString(h[:16])
}

// Submit validates, persists and schedules a delegation. A policy block is
// persisted as a failed task and returned as *BlockedError.
func (s *Service) Submit(ctx context.Context, req DelegateRequest, idemKey string) (SubmitResult, error) {
	prep, err := s.Ctl.Prepare(ctx, req)
	if err != nil {
		return SubmitResult{}, err
	}
	if len(prep.Packet.Files) == 0 && prep.Packet.Diff == "" && prep.Request.Kind != "change" {
		return SubmitResult{Prepared: prep}, ErrEmptyPacket
	}
	if idemKey == "" {
		idemKey = IdempotencyKey(prep)
	}
	pj, _ := json.Marshal(prep.Packet)
	vj, _ := json.Marshal(prep.Verdict)
	t, existed, err := s.Store.CreateOrGet(ctx, task.Task{
		IdemKey: idemKey, ParentID: req.ParentID, Kind: prep.Request.Kind, From: req.From, To: req.To, ProjectRoot: prep.Packet.Root,
		Objective: req.Objective, PacketDigest: prep.Packet.Digest, PacketJSON: string(pj), VerdictJSON: string(vj),
		OwnerPID: s.Owner.PID, OwnerStart: s.Owner.Start, OwnerNonce: s.Owner.Nonce,
	})
	if err != nil {
		return SubmitResult{}, err
	}
	res := SubmitResult{Task: t, Prepared: prep, Existed: existed}
	if existed {
		return res, nil
	}
	if !prep.Verdict.Allowed {
		t, _ = s.Store.Transition(ctx, t.ID, store.Update{To: task.Failed, ErrorClass: "policy_blocked", Reason: prep.Verdict.Reason})
		res.Task = t
		return res, &BlockedError{Verdict: prep.Verdict}
	}
	s.wg.Add(1)
	go s.runLoop(t.ID, prep)
	return res, nil
}

// meteredCost keeps subscription runs at 0: their list-price "cost" is not a bill.
func meteredCost(p *Prepared, u provider.Usage) float64 {
	if p.Verdict.Billing == policy.BillingMetered {
		return u.CostUSDEstimate
	}
	return 0
}

// ErrEmptyPacket is returned when no file survived policy.
var ErrEmptyPacket = errors.New("nothing to send: no file passed policy")

func (s *Service) track(id string, cancel context.CancelFunc) {
	s.mu.Lock()
	s.running[id] = cancel
	s.mu.Unlock()
}

func (s *Service) untrack(id string) {
	s.mu.Lock()
	delete(s.running, id)
	s.mu.Unlock()
}

func (s *Service) runLoop(id string, prep *Prepared) {
	defer s.wg.Done()
	bg := context.Background()
	ctx, cancel := context.WithCancel(s.base)
	defer cancel()
	s.track(id, cancel)
	defer s.untrack(id)

	// 1. admission
	for {
		t, err := s.Store.Get(bg, id)
		if err != nil {
			return
		}
		if t.CancelReq {
			_, _ = s.Store.Transition(bg, id, store.Update{To: task.Cancelled, Reason: "cancelled while queued", From: []task.State{task.Queued}})
			return
		}
		ok, err := s.Store.ClaimSlot(bg, id, s.Owner, s.MaxWorkers, s.Alive)
		if err == nil && ok {
			break
		}
		select {
		case <-ctx.Done():
			if cur, err := s.Store.Get(bg, id); err == nil && cur.CancelReq {
				_, _ = s.Store.Transition(bg, id, store.Update{To: task.Cancelled, Reason: "cancelled while queued", From: []task.State{task.Queued}})
				return
			}
			_, _ = s.Store.Transition(bg, id, store.Update{To: task.Interrupted, Reason: "fusion stopped before the task was admitted", From: []task.State{task.Queued}})
			return
		case <-time.After(s.poll):
		}
	}
	defer func() { _ = s.Store.ReleaseSlot(bg, id) }()

	if prep.Verdict.Billing == policy.BillingMetered {
		est, ok := prep.Agent.(provider.Estimator)
		reason := ""
		switch {
		case !ok:
			reason = "metered route cannot estimate cost"
		case s.PerTaskUSDCap <= 0 || s.DailyUSDCap <= 0:
			reason = "metered routes need per_task_usd_cap and daily_usd_cap in [metered]"
		default:
			if err := s.Store.Reserve(bg, id, prep.Verdict.Route, est.Estimate(RenderPrompt(prep)), s.PerTaskUSDCap, s.DailyUSDCap); err != nil {
				reason = err.Error()
			}
		}
		if reason != "" {
			_, _ = s.Store.Transition(bg, id, store.Update{To: task.Failed, ErrorClass: "budget_blocked", Reason: reason, From: []task.State{task.Queued}})
			return
		}
	}
	t, err := s.Store.Transition(bg, id, store.Update{To: task.Running, NewAttempt: true, Owner: &s.Owner, From: []task.State{task.Queued}, Reason: "worker admitted"})
	if err != nil {
		_ = s.Store.ReleaseReservation(bg, id)
		return
	}
	attempt := t.Attempt

	// 2. cross-process cancellation watcher
	watchDone := make(chan struct{})
	defer close(watchDone)
	go func() {
		tk := time.NewTicker(s.poll)
		defer tk.Stop()
		for {
			select {
			case <-watchDone:
				return
			case <-tk.C:
				if cur, err := s.Store.Get(bg, id); err == nil && cur.CancelReq {
					cancel()
					return
				}
			}
		}
	}()

	sink := func(e provider.Event) {
		_ = s.Store.AppendEvent(bg, id, attempt, e.Kind, e.Text)
		if s.OnEvent != nil {
			s.OnEvent(id, e)
		}
	}
	out, err := s.Ctl.Execute(ctx, prep, sink)
	if err == nil {
		_ = s.Store.Settle(bg, store.UsageRecord{TaskID: id, Route: prep.Verdict.Route, Billing: string(prep.Verdict.Billing), Source: out.Run.Usage.Source,
			Input: out.Run.Usage.InputTokens, Cached: out.Run.Usage.CachedInputTokens, Output: out.Run.Usage.OutputTokens, EstimatedUSD: meteredCost(prep, out.Run.Usage)})
		runj, _ := json.Marshal(out.Run)
		rs, runs := string(out.Stored), string(runj)
		_, _ = s.Store.Transition(bg, id, store.Update{To: task.Completed, Attempt: attempt, ResultJSON: &rs, RunJSON: &runs,
			Reason: fmt.Sprintf("%s: %d item(s)", prep.Request.Kind, out.Count)})
		return
	}
	_ = s.Store.ReleaseReservation(bg, id) // no usage observed; consumed usage (if any) is unknown
	class := provider.ClassOf(err)
	u := store.Update{To: task.Failed, Attempt: attempt, ErrorClass: string(class), Reason: err.Error()}
	switch class {
	case provider.QuotaExhausted, provider.RateLimited:
		u.To = task.RateLimited
		var pe *provider.Error
		if errors.As(err, &pe) {
			u.RetryAfter = pe.RetryAfter
		}
		u.Reason += " (no automatic fallback to another provider)"
	case provider.Cancelled:
		cur, _ := s.Store.Get(bg, id)
		if cur.CancelReq {
			u.To = task.Cancelled
			u.Reason = "cancelled by request; worker process group stopped"
		} else {
			u.To = task.Interrupted
			u.Reason = "fusion stopped while the worker was running; nothing is replayed automatically"
		}
	}
	_, _ = s.Store.Transition(bg, id, u)
}

// Wait polls until the task leaves queued/running or d elapses.
func (s *Service) Wait(ctx context.Context, id string, d time.Duration) (task.Task, error) {
	deadline := time.Now().Add(d)
	for {
		t, err := s.Store.Get(ctx, id)
		if err != nil {
			return t, err
		}
		if t.State != task.Queued && t.State != task.Running {
			return t, nil
		}
		if !time.Now().Before(deadline) {
			return t, nil
		}
		select {
		case <-ctx.Done():
			return t, ctx.Err()
		case <-time.After(s.poll):
		}
	}
}

// Cancel requests cancellation; tasks owned by this process are stopped
// immediately, others are stopped by their owner (or settled here if the
// owner is gone).
func (s *Service) Cancel(ctx context.Context, id string) (task.Task, error) {
	t, err := s.Store.Get(ctx, id)
	if err != nil {
		return t, err
	}
	if t.State.Terminal() {
		return t, nil
	}
	if err := s.Store.RequestCancel(ctx, id); err != nil {
		return t, err
	}
	s.mu.Lock()
	cancel := s.running[id]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		return s.Store.Get(ctx, id)
	}
	switch t.State {
	case task.Interrupted, task.RateLimited, task.Blocked, task.WaitingApproval:
		return s.Store.Transition(ctx, id, store.Update{To: task.Cancelled, Reason: "cancelled by request", From: []task.State{t.State}})
	}
	if !s.Alive(owner.Owner{PID: t.OwnerPID, Start: t.OwnerStart, Nonce: t.OwnerNonce}) {
		return s.Store.Transition(ctx, id, store.Update{To: task.Cancelled, Reason: "cancelled; owner process was gone", From: []task.State{t.State}})
	}
	return s.Store.Get(ctx, id)
}

// Shutdown stops owned work (tasks become interrupted) and waits briefly.
func (s *Service) Shutdown(timeout time.Duration) {
	s.stop()
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}

// ErrNotResumable is returned for tasks that cannot be resumed.
var ErrNotResumable = errors.New("only interrupted or rate-limited tasks can be resumed")

// Resume re-queues an interrupted or rate-limited task. Workers are read-only,
// so the frozen packet is re-sent unchanged after a fresh billing preflight;
// nothing with side effects is replayed. The caller is the explicit user.
func (s *Service) Resume(ctx context.Context, id string, profile provider.WorkerProfile) (task.Task, error) {
	t, err := s.Store.Get(ctx, id)
	if err != nil {
		return t, err
	}
	if t.State != task.Interrupted && t.State != task.RateLimited {
		return t, fmt.Errorf("%w (task %s is %s)", ErrNotResumable, id, t.State)
	}
	var pkt packet.Packet
	if err := json.Unmarshal([]byte(t.PacketJSON), &pkt); err != nil || pkt.Digest == "" {
		return t, fmt.Errorf("task %s has no frozen packet to resume", id)
	}
	a, ok := s.Ctl.Agents[t.To]
	if !ok {
		return t, fmt.Errorf("%w %q", ErrUnknownAgent, t.To)
	}
	if profile == "" {
		profile = provider.Isolated
	}
	v := a.Preflight(ctx, provider.PreflightRequest{Env: s.Ctl.Env, Profile: s.Ctl.Profile})
	if !v.Allowed {
		return t, &BlockedError{Verdict: v}
	}
	prep := &Prepared{
		Request: DelegateRequest{From: t.From, To: t.To, Root: t.ProjectRoot, Objective: t.Objective, Kind: t.Kind, Profile: profile, Timeout: 10 * time.Minute},
		Agent:   a, Packet: &pkt, Verdict: v, Notes: disclosure(t.To, profile),
	}
	t, err = s.Store.Transition(ctx, id, store.Update{To: task.Queued, From: []task.State{t.State}, Owner: &s.Owner, ResetCancel: true,
		Reason: "resumed by user: read-only re-run of the frozen packet " + short(pkt.Digest)})
	if err != nil {
		return t, err
	}
	s.wg.Add(1)
	go s.runLoop(id, prep)
	return t, nil
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

// Decoded returns the parsed result and run of a completed task.
func Decoded(t task.Task) (*findings.Result, *provider.RunResult) {
	var r *findings.Result
	var run *provider.RunResult
	if t.ResultJSON != "" && t.Kind != "proposal" && t.Kind != "critique" && t.Kind != "change" {
		r = &findings.Result{}
		if json.Unmarshal([]byte(t.ResultJSON), r) != nil {
			r = nil
		}
	}
	if t.RunJSON != "" {
		run = &provider.RunResult{}
		if json.Unmarshal([]byte(t.RunJSON), run) != nil {
			run = nil
		}
	}
	return r, run
}
