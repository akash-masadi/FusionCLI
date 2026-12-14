// Package task defines the task record and its explicit state machine. It is
// pure (no I/O) so transitions can be tested exhaustively.
package task

import (
	"fmt"
	"time"
)

// State is a task lifecycle state.
type State string

const (
	Queued          State = "queued"
	Blocked         State = "blocked"
	Running         State = "running"
	WaitingApproval State = "waiting_approval"
	Interrupted     State = "interrupted"
	RateLimited     State = "rate_limited"
	Completed       State = "completed"
	Failed          State = "failed"
	Cancelled       State = "cancelled"
)

// All lists every state.
var All = []State{Queued, Blocked, Running, WaitingApproval, Interrupted, RateLimited, Completed, Failed, Cancelled}

var transitions = map[State][]State{
	Queued:          {Running, Blocked, Cancelled, Interrupted, Failed},
	Blocked:         {Queued, Cancelled, Failed},
	Running:         {Completed, Failed, Cancelled, Interrupted, RateLimited, WaitingApproval},
	WaitingApproval: {Running, Cancelled, Interrupted},
	Interrupted:     {Queued, Cancelled},
	RateLimited:     {Queued, Cancelled},
	Completed:       {},
	Failed:          {},
	Cancelled:       {},
}

// Terminal reports whether no further transitions are possible.
func (s State) Terminal() bool { return s == Completed || s == Failed || s == Cancelled }

// Valid reports whether s is a known state.
func (s State) Valid() bool {
	_, ok := transitions[s]
	return ok
}

// CanTransition reports whether from → to is allowed.
func CanTransition(from, to State) bool {
	for _, t := range transitions[from] {
		if t == to {
			return true
		}
	}
	return false
}

// ErrTransition reports an illegal transition.
type ErrTransition struct{ From, To State }

func (e ErrTransition) Error() string {
	return fmt.Sprintf("illegal task transition %s → %s", e.From, e.To)
}

// Check returns an error unless from → to is allowed.
func Check(from, to State) error {
	if !CanTransition(from, to) {
		return ErrTransition{from, to}
	}
	return nil
}

// Task is the durable task record.
type Task struct {
	ID           string    `json:"id"`
	ParentID     string    `json:"parent_id,omitempty"`
	IdemKey      string    `json:"idempotency_key"`
	Kind         string    `json:"kind"`
	From         string    `json:"from,omitempty"`
	To           string    `json:"to"`
	ProjectRoot  string    `json:"project_root"`
	Objective    string    `json:"objective"`
	State        State     `json:"state"`
	Attempt      int       `json:"attempt"`
	Reason       string    `json:"reason,omitempty"`
	ErrorClass   string    `json:"error_class,omitempty"`
	RetryAfter   time.Time `json:"retry_after,omitempty"`
	PacketDigest string    `json:"packet_digest,omitempty"`
	PacketJSON   string    `json:"-"`
	VerdictJSON  string    `json:"-"`
	ResultJSON   string    `json:"-"`
	RunJSON      string    `json:"-"`
	OwnerPID     int       `json:"owner_pid,omitempty"`
	OwnerStart   string    `json:"-"`
	OwnerNonce   string    `json:"-"`
	CancelReq    bool      `json:"cancel_requested"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Event is one entry in a task's append-only history.
type Event struct {
	ID      int64     `json:"id"`
	TaskID  string    `json:"task_id"`
	Attempt int       `json:"attempt"`
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"`
	From    State     `json:"from,omitempty"`
	To      State     `json:"to,omitempty"`
	Text    string    `json:"text"`
}
