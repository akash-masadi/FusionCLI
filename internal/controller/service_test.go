package controller

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"fusion/internal/policy"
	"fusion/internal/provider"
	"fusion/internal/provider/claude"
	"fusion/internal/provider/codex"
	"fusion/internal/store"
	"fusion/internal/task"
	"fusion/internal/testutil"
)

type env struct {
	svc *Service
	st  *store.Store
	fx  string
}

func setup(t *testing.T, claudeScenario, codexScenario string, maxWorkers int, codexVars ...string) env {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "fusion.db"))
	if err != nil {
		t.Fatal(err)
	}
	cx := codex.New("test")
	cx.BinOverride = testutil.FakeAgent(t, "codex", append([]string{"FAKE_SCENARIO=" + codexScenario}, codexVars...)...)
	ctl := New(testutil.Env(), policy.SubscriptionOnly,
		&claude.Agent{BinOverride: testutil.FakeAgent(t, "claude", "FAKE_SCENARIO="+claudeScenario)}, cx)
	svc, _, err := NewService(ctl, st, maxWorkers)
	if err != nil {
		t.Fatal(err)
	}
	svc.poll = 50 * time.Millisecond
	t.Cleanup(func() { svc.Shutdown(5 * time.Second); _ = st.Close() })
	return env{svc: svc, st: st, fx: testutil.Fixture(t)}
}

func req(e env, to, objective string) DelegateRequest {
	return DelegateRequest{From: "x", To: to, Root: e.fx, Paths: []string{"src/paginate.js"}, Objective: objective}
}

func TestSubmitCompletesAndRecordsEverything(t *testing.T) {
	e := setup(t, "ok", "ok", 1)
	res, err := e.svc.Submit(context.Background(), req(e, "codex", "find bug"), "")
	if err != nil {
		t.Fatal(err)
	}
	tk, err := e.svc.Wait(context.Background(), res.Task.ID, 20*time.Second)
	if err != nil || tk.State != task.Completed || tk.Attempt != 1 {
		t.Fatalf("%+v %v", tk, err)
	}
	r, run := Decoded(tk)
	if r == nil || len(r.Findings) != 1 || !r.Findings[0].VerifiedReference || run == nil || run.SessionRef != "thr-fake-1" {
		t.Fatalf("result %+v run %+v", r, run)
	}
	evs, _ := e.st.Events(context.Background(), tk.ID)
	var states []task.State
	for _, ev := range evs {
		if ev.Kind == "state" {
			states = append(states, ev.To)
		}
	}
	if len(states) != 3 || states[0] != task.Queued || states[1] != task.Running || states[2] != task.Completed {
		t.Fatalf("state history %v", states)
	}
	if n, _ := e.st.ActiveSlots(context.Background()); n != 0 {
		t.Fatalf("slot leaked: %d", n)
	}
}

func TestDuplicateSubmissionReturnsSameTask(t *testing.T) {
	e := setup(t, "ok", "hang", 1)
	a, err := e.svc.Submit(context.Background(), req(e, "codex", "same"), "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.svc.Submit(context.Background(), req(e, "codex", "same"), "")
	if err != nil || !b.Existed || b.Task.ID != a.Task.ID {
		t.Fatalf("dedupe: %+v %v", b, err)
	}
	_, _ = e.svc.Cancel(context.Background(), a.Task.ID)
}

func TestBlockedIsPersistedAndNothingRuns(t *testing.T) {
	e := setup(t, "ok", "ok", 1, "FAKE_LIMITS=credits")
	res, err := e.svc.Submit(context.Background(), req(e, "codex", "x"), "")
	var be *BlockedError
	if !errors.As(err, &be) {
		t.Fatalf("expected block, got %v", err)
	}
	tk, _ := e.st.Get(context.Background(), res.Task.ID)
	if tk.State != task.Failed || tk.ErrorClass != "policy_blocked" {
		t.Fatalf("%+v", tk)
	}
}

func TestEmptyPacketRejected(t *testing.T) {
	e := setup(t, "ok", "ok", 1)
	r := req(e, "claude", "x")
	r.Paths = []string{".env"}
	if _, err := e.svc.Submit(context.Background(), r, ""); !errors.Is(err, ErrEmptyPacket) {
		t.Fatalf("got %v", err)
	}
}

func TestBoundedConcurrencyQueuesSecondTask(t *testing.T) {
	e := setup(t, "ok", "hang", 1)
	first, _ := e.svc.Submit(context.Background(), req(e, "codex", "slow one"), "")
	waitState(t, e, first.Task.ID, task.Running)
	second, _ := e.svc.Submit(context.Background(), req(e, "claude", "fast one"), "")
	time.Sleep(400 * time.Millisecond)
	if tk, _ := e.st.Get(context.Background(), second.Task.ID); tk.State != task.Queued {
		t.Fatalf("second task should wait for the slot, is %s", tk.State)
	}
	if n, _ := e.st.ActiveSlots(context.Background()); n != 1 {
		t.Fatalf("active slots %d", n)
	}
	start := time.Now()
	if _, err := e.svc.Cancel(context.Background(), first.Task.ID); err != nil {
		t.Fatal(err)
	}
	tk := waitState(t, e, first.Task.ID, task.Cancelled)
	if lat := time.Since(start); lat > 6*time.Second {
		t.Fatalf("cancel latency %s", lat)
	}
	_ = tk
	if tk2, _ := e.svc.Wait(context.Background(), second.Task.ID, 20*time.Second); tk2.State != task.Completed {
		t.Fatalf("queued task did not run after slot freed: %s %s", tk2.State, tk2.Reason)
	}
}

func TestCancelQueuedTask(t *testing.T) {
	e := setup(t, "ok", "hang", 1)
	first, _ := e.svc.Submit(context.Background(), req(e, "codex", "slow"), "")
	waitState(t, e, first.Task.ID, task.Running)
	second, _ := e.svc.Submit(context.Background(), req(e, "claude", "queued"), "")
	if _, err := e.svc.Cancel(context.Background(), second.Task.ID); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, second.Task.ID, task.Cancelled)
	_, _ = e.svc.Cancel(context.Background(), first.Task.ID)
}

func TestCrossProcessCancelViaFlag(t *testing.T) {
	e := setup(t, "ok", "hang", 1)
	first, _ := e.svc.Submit(context.Background(), req(e, "codex", "slow"), "")
	waitState(t, e, first.Task.ID, task.Running)
	// another process only has the store: it sets the flag.
	if err := e.st.RequestCancel(context.Background(), first.Task.ID); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, first.Task.ID, task.Cancelled)
}

func TestShutdownInterruptsRunningTask(t *testing.T) {
	e := setup(t, "ok", "hang", 1)
	first, _ := e.svc.Submit(context.Background(), req(e, "codex", "slow"), "")
	waitState(t, e, first.Task.ID, task.Running)
	e.svc.Shutdown(8 * time.Second)
	tk, _ := e.st.Get(context.Background(), first.Task.ID)
	if tk.State != task.Interrupted {
		t.Fatalf("state %s", tk.State)
	}
}

func TestQuotaBecomesRateLimitedWithoutFallback(t *testing.T) {
	e := setup(t, "ok", "quota", 1)
	res, _ := e.svc.Submit(context.Background(), req(e, "codex", "x"), "")
	tk, _ := e.svc.Wait(context.Background(), res.Task.ID, 20*time.Second)
	if tk.State != task.RateLimited || tk.ErrorClass != string(provider.QuotaExhausted) {
		t.Fatalf("%+v", tk)
	}
	all, _ := e.st.List(context.Background(), store.ListFilter{})
	for _, other := range all {
		if other.To == "claude" {
			t.Fatal("silent fallback to another provider")
		}
	}
}

func TestAuthFailureIsFailed(t *testing.T) {
	e := setup(t, "auth", "ok", 1)
	res, _ := e.svc.Submit(context.Background(), req(e, "claude", "x"), "")
	tk, _ := e.svc.Wait(context.Background(), res.Task.ID, 20*time.Second)
	if tk.State != task.Failed || tk.ErrorClass != string(provider.AuthFailed) {
		t.Fatalf("%+v", tk)
	}
}

func waitState(t *testing.T, e env, id string, want task.State) task.Task {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		tk, _ := e.st.Get(context.Background(), id)
		if tk.State == want {
			return tk
		}
		time.Sleep(40 * time.Millisecond)
	}
	tk, _ := e.st.Get(context.Background(), id)
	t.Fatalf("task %s never reached %s (is %s: %s)", id, want, tk.State, tk.Reason)
	return tk
}
