// Package proposals holds the pure rules for stored proposals (plan 4.2, 12.1; D-141, FR-57,
// FR-58, C-7). It has no database and no I/O: the store and the executor call these functions.
//
// A proposal is an Asks call made in a routine run. It runs at most once, and only after the owner
// approves its exact arguments. Anything this package cannot read or decide is refused.
package proposals

import (
	"errors"
	"fmt"
	"time"
)

// State is the state of one proposal.
type State string

const (
	Pending   State = "pending"
	Executing State = "executing"
	Executed  State = "executed"
	Failed    State = "failed"
	Unknown   State = "unknown"
	Discarded State = "discarded"
	Expired   State = "expired"
)

// AllStates lists every state, in a fixed order.
func AllStates() []State {
	return []State{Pending, Executing, Executed, Failed, Unknown, Discarded, Expired}
}

// ParseState accepts only the seven names. Anything else is an error.
func ParseState(s string) (State, error) {
	for _, st := range AllStates() {
		if string(st) == s {
			return st, nil
		}
	}
	return "", fmt.Errorf("unknown proposal state %q", s)
}

// ErrIllegalTransition is returned for every move the plan does not allow.
var ErrIllegalTransition = errors.New("illegal proposal transition")

// allowed is the complete move table. Every other pair is refused. Terminal states have no
// outgoing move, so an unknown or executed proposal can never run again.
var allowed = map[State][]State{
	Pending:   {Executing, Discarded, Expired},
	Executing: {Executed, Failed, Unknown},
}

// Transition returns nil when the move from -> to is allowed, else ErrIllegalTransition.
func Transition(from, to State) error {
	for _, next := range allowed[from] {
		if next == to {
			return nil
		}
	}
	return fmt.Errorf("%w: %s -> %s", ErrIllegalTransition, from, to)
}

// Move applies Transition to a proposal and returns the changed copy. The input is not changed.
// A rehearsal row never moves to executing. Move is not an approval: call CanApprove first.
func Move(p Proposal, to State) (Proposal, error) {
	if err := Transition(p.State, to); err != nil {
		return p, err
	}
	if p.Rehearsal && to == Executing {
		return p, refuse(ReasonRehearsal)
	}
	p.State = to
	return p, nil
}

// Recover is run once at start. A proposal left in executing means the gateway stopped during
// the call, so the outcome is unknown. It becomes unknown and is never retried (C-7, T-69).
// The bool reports whether anything changed.
func Recover(p Proposal) (Proposal, bool) {
	if p.State != Executing {
		return p, false
	}
	p.State = Unknown
	return p, true
}

// Expire moves a pending proposal to expired once now reaches its deadline (NFR-20). An
// executing proposal is never expired: its call may already be in flight. The bool reports
// whether it changed.
func Expire(p Proposal, now time.Time) (Proposal, bool) {
	if p.State != Pending || !pastDeadline(now, p.Expires) {
		return p, false
	}
	p.State = Expired
	return p, true
}
