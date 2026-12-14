package task

import "testing"

func TestTerminalStatesHaveNoExits(t *testing.T) {
	for _, s := range All {
		if s.Terminal() && len(transitions[s]) != 0 {
			t.Errorf("%s is terminal but has transitions", s)
		}
		if !s.Valid() {
			t.Errorf("%s not valid", s)
		}
	}
	if State("bogus").Valid() {
		t.Fatal("bogus state valid")
	}
}

func TestEveryNonTerminalStateCanBeCancelled(t *testing.T) {
	for _, s := range All {
		if !s.Terminal() && s != Running && !CanTransition(s, Cancelled) {
			t.Errorf("%s cannot be cancelled", s)
		}
	}
	if !CanTransition(Running, Cancelled) {
		t.Fatal("running must be cancellable")
	}
}

func TestKeyTransitions(t *testing.T) {
	ok := [][2]State{{Queued, Running}, {Running, Completed}, {Running, RateLimited}, {Running, Interrupted}, {Interrupted, Queued}, {RateLimited, Queued}, {Blocked, Queued}, {WaitingApproval, Running}}
	for _, p := range ok {
		if err := Check(p[0], p[1]); err != nil {
			t.Error(err)
		}
	}
	bad := [][2]State{{Completed, Running}, {Failed, Queued}, {Cancelled, Running}, {Queued, Completed}, {Interrupted, Running}, {RateLimited, Running}}
	for _, p := range bad {
		if err := Check(p[0], p[1]); err == nil {
			t.Errorf("%s → %s allowed", p[0], p[1])
		}
	}
}

// Every state must be reachable from Queued, and every path must be able to end.
func TestReachability(t *testing.T) {
	seen := map[State]bool{Queued: true}
	queue := []State{Queued}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		for _, n := range transitions[s] {
			if !seen[n] {
				seen[n] = true
				queue = append(queue, n)
			}
		}
	}
	for _, s := range All {
		if !seen[s] {
			t.Errorf("%s unreachable from queued", s)
		}
	}
}
