package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"fusion/internal/owner"
	"fusion/internal/task"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "state", "fusion.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

var ctx = context.Background()

func TestPermissionsAndMigrations(t *testing.T) {
	s := open(t)
	fi, _ := os.Stat(s.Path)
	di, _ := os.Stat(filepath.Dir(s.Path))
	if fi.Mode().Perm() != 0o600 || di.Mode().Perm() != 0o700 {
		t.Fatalf("perms file=%o dir=%o", fi.Mode().Perm(), di.Mode().Perm())
	}
	v, err := s.SchemaVersion()
	if err != nil || v < 1 {
		t.Fatalf("version %d %v", v, err)
	}
	// reopening is idempotent
	s2, err := Open(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	_ = s2.Close()
}

func newTask(key string) task.Task {
	o := owner.Self()
	return task.Task{IdemKey: key, Kind: "review", To: "codex", ProjectRoot: "/p", Objective: "o", OwnerPID: o.PID, OwnerStart: o.Start, OwnerNonce: o.Nonce}
}

func TestCreateDedupeAndTransitions(t *testing.T) {
	s := open(t)
	a, existed, err := s.CreateOrGet(ctx, newTask("k1"))
	if err != nil || existed || a.State != task.Queued {
		t.Fatalf("%+v %v %v", a, existed, err)
	}
	b, existed, err := s.CreateOrGet(ctx, newTask("k1"))
	if err != nil || !existed || b.ID != a.ID {
		t.Fatalf("dedupe failed: %+v %v", b, err)
	}
	r, err := s.Transition(ctx, a.ID, Update{To: task.Running, NewAttempt: true, From: []task.State{task.Queued}})
	if err != nil || r.Attempt != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := s.Transition(ctx, a.ID, Update{To: task.Completed, Attempt: 2}); !errors.Is(err, ErrStale) {
		t.Fatalf("expected stale fence, got %v", err)
	}
	if _, err := s.Transition(ctx, a.ID, Update{To: task.Queued}); err == nil {
		t.Fatal("illegal transition accepted")
	}
	res := `{"summary":"x"}`
	if _, err := s.Transition(ctx, a.ID, Update{To: task.Completed, Attempt: 1, ResultJSON: &res}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, a.ID)
	if got.State != task.Completed || got.ResultJSON != res {
		t.Fatalf("%+v", got)
	}
	// completed tasks still dedupe (same key returns the finished task)
	c, existed, _ := s.CreateOrGet(ctx, newTask("k1"))
	if !existed || c.ID != a.ID {
		t.Fatal("completed task should dedupe")
	}
	evs, _ := s.Events(ctx, a.ID)
	if len(evs) != 3 || evs[0].To != task.Queued || evs[2].To != task.Completed {
		t.Fatalf("events %+v", evs)
	}
}

func TestFailedTaskDoesNotDedupe(t *testing.T) {
	s := open(t)
	a, _, _ := s.CreateOrGet(ctx, newTask("k"))
	_, _ = s.Transition(ctx, a.ID, Update{To: task.Failed, Reason: "x"})
	b, existed, _ := s.CreateOrGet(ctx, newTask("k"))
	if existed || b.ID == a.ID {
		t.Fatal("failed task must not block a retry")
	}
}

func TestConcurrentSubmissionsFromTwoHandles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fusion.db")
	s1, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s1.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	var wg sync.WaitGroup
	ids := make(chan string, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			st := s1
			if i%2 == 1 {
				st = s2
			}
			got, _, err := st.CreateOrGet(ctx, newTask("same"))
			if err != nil {
				t.Error(err)
				return
			}
			ids <- got.ID
		}(i)
	}
	wg.Wait()
	close(ids)
	uniq := map[string]bool{}
	for id := range ids {
		uniq[id] = true
	}
	if len(uniq) != 1 {
		t.Fatalf("duplicate side effects: %d tasks created", len(uniq))
	}
}

func TestEventsBoundedAndFenced(t *testing.T) {
	s := open(t)
	a, _, _ := s.CreateOrGet(ctx, newTask(""))
	_, _ = s.Transition(ctx, a.ID, Update{To: task.Running, NewAttempt: true})
	for i := 0; i < MaxEventsPerTask+20; i++ {
		_ = s.AppendEvent(ctx, a.ID, 1, "progress", "x\x1b[31m")
	}
	if err := s.AppendEvent(ctx, a.ID, 99, "progress", "late"); !errors.Is(err, ErrStale) {
		t.Fatalf("late event accepted: %v", err)
	}
	evs, _ := s.Events(ctx, a.ID)
	if len(evs) > MaxEventsPerTask+2 {
		t.Fatalf("events unbounded: %d", len(evs))
	}
	for _, e := range evs {
		for _, r := range e.Text {
			if r == 0x1b {
				t.Fatal("escape stored")
			}
		}
	}
}

func TestSlotsAndOrphanReconciliation(t *testing.T) {
	s := open(t)
	me := owner.Self()
	dead := owner.Owner{PID: 999999, Start: "never", Nonce: "x"}
	alive := func(o owner.Owner) bool { return o.Nonce == me.Nonce }

	ok, _ := s.ClaimSlot(ctx, "t1", me, 1, alive)
	if !ok {
		t.Fatal("first claim failed")
	}
	ok, _ = s.ClaimSlot(ctx, "t2", me, 1, alive)
	if ok {
		t.Fatal("second claim should fail at max=1")
	}
	ok, _ = s.ClaimSlot(ctx, "t1", me, 1, alive)
	if !ok {
		t.Fatal("re-claim by holder should succeed")
	}
	_ = s.ReleaseSlot(ctx, "t1")
	// slot held by a dead owner is reclaimed
	if ok, _ := s.ClaimSlot(ctx, "t-dead", dead, 1, func(owner.Owner) bool { return true }); !ok {
		t.Fatal("setup claim failed")
	}
	if ok, _ := s.ClaimSlot(ctx, "t3", me, 1, alive); !ok {
		t.Fatal("dead owner's slot not reclaimed")
	}

	// orphan reconciliation
	orphan := newTask("")
	orphan.OwnerPID, orphan.OwnerStart, orphan.OwnerNonce = dead.PID, dead.Start, dead.Nonce
	o, _, _ := s.CreateOrGet(ctx, orphan)
	_, _ = s.Transition(ctx, o.ID, Update{To: task.Running, NewAttempt: true, Owner: &dead})
	mine, _, _ := s.CreateOrGet(ctx, newTask(""))
	ids, err := s.ReconcileOrphans(ctx, alive)
	if err != nil || len(ids) != 1 || ids[0] != o.ID {
		t.Fatalf("ids %v err %v", ids, err)
	}
	got, _ := s.Get(ctx, o.ID)
	if got.State != task.Interrupted {
		t.Fatalf("state %s", got.State)
	}
	if m, _ := s.Get(ctx, mine.ID); m.State != task.Queued {
		t.Fatalf("live task touched: %s", m.State)
	}
}

func TestRequestCancelAndList(t *testing.T) {
	s := open(t)
	a, _, _ := s.CreateOrGet(ctx, newTask(""))
	if err := s.RequestCancel(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RequestCancel(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, a.ID)
	if !got.CancelReq {
		t.Fatal("cancel flag not set")
	}
	ts, _ := s.List(ctx, ListFilter{ProjectRoot: "/p", States: []task.State{task.Queued}})
	if len(ts) != 1 {
		t.Fatalf("list %d", len(ts))
	}
	if ts, _ := s.List(ctx, ListFilter{ProjectRoot: "/other"}); len(ts) != 0 {
		t.Fatal("project filter")
	}
}
