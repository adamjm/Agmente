package proposals

import (
	"errors"
	"testing"
	"time"
)

// TestTransitions checks every ordered pair of states. Only the moves in
// the plan (section 4.2 and flows 2.2 and 2.3) may succeed.
func TestTransitions(t *testing.T) {
	allowed := map[[2]State]bool{
		{Pending, Executing}:  true,
		{Pending, Discarded}:  true,
		{Pending, Expired}:    true,
		{Executing, Executed}: true,
		{Executing, Failed}:   true,
		{Executing, Unknown}:  true,
	}
	all := AllStates()
	if len(all) != 7 {
		t.Fatalf("want 7 states, got %d", len(all))
	}
	for _, from := range all {
		for _, to := range all {
			err := Transition(from, to)
			want := allowed[[2]State{from, to}]
			if want && err != nil {
				t.Errorf("%s -> %s: want allowed, got %v", from, to, err)
			}
			if !want && err == nil {
				t.Errorf("%s -> %s: want refused, got allowed", from, to)
			}
			if !want && err != nil && !errors.Is(err, ErrIllegalTransition) {
				t.Errorf("%s -> %s: want ErrIllegalTransition, got %v", from, to, err)
			}
		}
	}
}

// TestUnknownStateNeverMoves: a crashed execution can never be retried.
func TestUnknownStateNeverMoves(t *testing.T) {
	for _, to := range AllStates() {
		if Transition(Unknown, to) == nil {
			t.Errorf("unknown -> %s allowed", to)
		}
		if Transition(Executed, to) == nil {
			t.Errorf("executed -> %s allowed", to)
		}
	}
}

func TestParseState(t *testing.T) {
	for _, s := range AllStates() {
		got, err := ParseState(string(s))
		if err != nil || got != s {
			t.Errorf("ParseState(%q) = %q, %v", s, got, err)
		}
	}
	for _, bad := range []string{"", "Pending", "running", "done"} {
		if _, err := ParseState(bad); err == nil {
			t.Errorf("ParseState(%q) accepted", bad)
		}
	}
}

func TestMoveUpdatesState(t *testing.T) {
	p := Proposal{ID: "a", State: Pending}
	q, err := Move(p, Executing)
	if err != nil || q.State != Executing || p.State != Pending {
		t.Fatalf("Move: %+v %v (original must be unchanged)", q, err)
	}
	if _, err := Move(q, Pending); err == nil {
		t.Fatal("executing -> pending allowed")
	}
}

// TestRecoverMakesExecutingUnknown: an execution found at start is unknown,
// never pending and never retried.
func TestRecoverMakesExecutingUnknown(t *testing.T) {
	p := Proposal{ID: "a", State: Executing}
	q, changed := Recover(p)
	if !changed || q.State != Unknown {
		t.Fatalf("Recover(executing) = %s, changed %v", q.State, changed)
	}
	for _, s := range []State{Pending, Executed, Failed, Unknown, Discarded, Expired} {
		r, changed := Recover(Proposal{State: s})
		if changed || r.State != s {
			t.Errorf("Recover(%s) changed it to %s", s, r.State)
		}
	}
}

func TestExpireOnlyPendingPastDeadline(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	past := Proposal{State: Pending, Expires: now.Add(-time.Second)}
	if q, ok := Expire(past, now); !ok || q.State != Expired {
		t.Fatalf("pending past deadline: %s %v", q.State, ok)
	}
	atDeadline := Proposal{State: Pending, Expires: now}
	if q, ok := Expire(atDeadline, now); !ok || q.State != Expired {
		t.Fatalf("pending at deadline must expire: %s %v", q.State, ok)
	}
	future := Proposal{State: Pending, Expires: now.Add(time.Second)}
	if _, ok := Expire(future, now); ok {
		t.Fatal("future proposal expired")
	}
	executing := Proposal{State: Executing, Expires: now.Add(-time.Hour)}
	if q, ok := Expire(executing, now); ok || q.State != Executing {
		t.Fatalf("executing must never expire: %s %v", q.State, ok)
	}
}
