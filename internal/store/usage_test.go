package store

import (
	"errors"
	"sync"
	"testing"
)

func TestReserveEnforcesCapsIncludingConcurrentReservations(t *testing.T) {
	s := open(t)
	if err := s.Reserve(ctx, "t1", "r", 0.06, 0.05, 1); !errors.Is(err, ErrBudget) {
		t.Fatalf("per-task cap not enforced: %v", err)
	}
	// 10 concurrent reservations of 0.03 against a 0.10 daily cap: at most 3 succeed.
	var wg sync.WaitGroup
	var mu sync.Mutex
	var won []string
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := "c" + string(rune('a'+i))
			if s.Reserve(ctx, id, "r", 0.03, 0.05, 0.10) == nil {
				mu.Lock()
				won = append(won, id)
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if len(won) != 3 {
		t.Fatalf("%d reservations succeeded, want 3", len(won))
	}
	// settling below the reservation frees budget
	if err := s.Settle(ctx, UsageRecord{TaskID: won[0], Route: "r", Billing: "metered", Input: 10, Output: 5, EstimatedUSD: 0.001}); err != nil {
		t.Fatal(err)
	}
	if err := s.Reserve(ctx, "new", "r", 0.03, 0.05, 0.10); err != nil {
		t.Fatalf("budget freed by settlement not reusable: %v", err)
	}
	_ = s.ReleaseReservation(ctx, "new")
	sums, err := s.Usage(ctx, "2000-01-01")
	if err != nil || len(sums) != 1 || sums[0].Tasks != 3 || sums[0].Input != 10 {
		t.Fatalf("%+v %v", sums, err)
	}
	// subscription usage is recorded but never counted against metered caps
	_ = s.Settle(ctx, UsageRecord{TaskID: "sub", Route: "claude", Billing: "subscription", Input: 5000, Output: 100})
	if err := s.Reserve(ctx, "after-sub", "r", 0.03, 0.05, 0.10); err != nil {
		t.Fatalf("subscription usage counted against metered cap: %v", err)
	}
}
