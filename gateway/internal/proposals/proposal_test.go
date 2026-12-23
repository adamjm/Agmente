package proposals

import (
	"errors"
	"testing"
	"time"
)

var t0 = time.Date(2027, 2, 1, 9, 0, 0, 0, time.UTC)

func newTestProposal(t *testing.T) Proposal {
	t.Helper()
	p, err := NewProposal(NewInput{
		ID: "0123456789abcdef", GroupID: "fedcba9876543210",
		RunID: "run1", RoutineID: "r1", SessionID: "s1",
		ServerID: "mail", Tool: "send_reply",
		Args:    []byte(`{"to":"a@x.example","body":"hi"}`),
		Created: t0, Expires: t0.Add(12 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func reason(err error) string {
	var r *RefusalError
	if errors.As(err, &r) {
		return r.Reason
	}
	return ""
}

func TestNewProposalStartsPending(t *testing.T) {
	p := newTestProposal(t)
	if p.State != Pending || p.Revision != 1 || p.Rehearsal {
		t.Fatalf("new proposal: state %s revision %d rehearsal %v", p.State, p.Revision, p.Rehearsal)
	}
	if p.ArgsHash == "" || p.ArgsHash != mustHash(t, string(p.Args)) {
		t.Fatal("ArgsHash not set from Args")
	}
	if string(p.OriginalArgs) != string(p.Args) {
		t.Fatal("original args not kept")
	}
}

func TestNewProposalRefusesNonObjectArgs(t *testing.T) {
	for _, a := range []string{`[1]`, `"x"`, `null`, `{"a":1,"a":2}`, ``} {
		_, err := NewProposal(NewInput{ID: "x", Args: []byte(a), Created: t0, Expires: t0})
		if err == nil {
			t.Errorf("args accepted: %q", a)
		}
	}
}

func TestCanApproveAccepts(t *testing.T) {
	p := newTestProposal(t)
	if err := CanApprove(p, p.ArgsHash, t0.Add(time.Hour), "asks"); err != nil {
		t.Fatalf("want accepted, got %v", err)
	}
	if err := CanApprove(p, p.ArgsHash, t0, "runs"); err != nil {
		t.Fatalf("runs rule must not block approval: %v", err)
	}
}

// Each refusal has its own reason, and each is tested alone.
func TestCanApproveRefusals(t *testing.T) {
	base := newTestProposal(t)
	cases := []struct {
		name string
		p    Proposal
		hash string
		now  time.Time
		rule string
		want string
	}{
		{"changed hash", base, "deadbeef", t0, "asks", ReasonChanged},
		{"empty hash", base, "", t0, "asks", ReasonChanged},
		{"expired at deadline", base, base.ArgsHash, base.Expires, "asks", ReasonExpired},
		{"expired after", base, base.ArgsHash, base.Expires.Add(time.Minute), "asks", ReasonExpired},
		{"rule off", base, base.ArgsHash, t0, "off", ReasonRuleOff},
		{"rule unknown is off", base, base.ArgsHash, t0, "", ReasonRuleOff},
		{"rule garbage is off", base, base.ArgsHash, t0, "RUNS", ReasonRuleOff},
		{"rehearsal", rehearsal(base), base.ArgsHash, t0, "asks", ReasonRehearsal},
	}
	for _, c := range cases {
		err := CanApprove(c.p, c.hash, c.now, c.rule)
		if got := reason(err); got != c.want {
			t.Errorf("%s: reason %q, want %q (err %v)", c.name, got, c.want, err)
		}
	}
	for _, s := range []State{Executing, Executed, Failed, Unknown, Discarded, Expired} {
		p := base
		p.State = s
		if got := reason(CanApprove(p, p.ArgsHash, t0, "asks")); got != ReasonAlreadyDecided {
			t.Errorf("state %s: reason %q, want already_decided", s, got)
		}
	}
}

func TestCanApproveRehearsalBeatsEverything(t *testing.T) {
	p := rehearsal(newTestProposal(t))
	p.State = Executed
	if got := reason(CanApprove(p, "bad", t0.Add(48*time.Hour), "off")); got != ReasonRehearsal {
		t.Fatalf("rehearsal row reason %q", got)
	}
}

func TestCanApproveErrorIsNotRefusalForAccepted(t *testing.T) {
	p := newTestProposal(t)
	if err := CanApprove(p, p.ArgsHash, t0, "asks"); err != nil {
		t.Fatal(err)
	}
}

func rehearsal(p Proposal) Proposal {
	p.Rehearsal = true
	return p
}

func TestEditBumpsRevisionKeepsOriginal(t *testing.T) {
	p := newTestProposal(t)
	newArgs := []byte(`{"to":"b@x.example","body":"hello"}`)
	q, err := Edit(p, p.ArgsHash, newArgs, t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if q.Revision != p.Revision+1 {
		t.Fatalf("revision %d, want %d", q.Revision, p.Revision+1)
	}
	if string(q.Args) != string(newArgs) || q.ArgsHash != mustHash(t, string(newArgs)) {
		t.Fatal("edited args or hash not stored")
	}
	if string(q.OriginalArgs) != string(p.OriginalArgs) {
		t.Fatal("original args changed by an edit")
	}
	if q.ArgsHash == p.ArgsHash {
		t.Fatal("hash did not change")
	}
	if p.Revision != 1 {
		t.Fatal("Edit mutated its input")
	}
}

func TestEditRefusals(t *testing.T) {
	p := newTestProposal(t)
	newArgs := []byte(`{"x":1}`)
	if _, err := Edit(p, "stale", newArgs, t0); reason(err) != ReasonChanged {
		t.Errorf("stale hash: %v", err)
	}
	if _, err := Edit(p, p.ArgsHash, newArgs, p.Expires); reason(err) != ReasonExpired {
		t.Errorf("expired: %v", err)
	}
	done := p
	done.State = Executed
	if _, err := Edit(done, done.ArgsHash, newArgs, t0); reason(err) != ReasonAlreadyDecided {
		t.Errorf("decided: %v", err)
	}
	if _, err := Edit(p, p.ArgsHash, []byte(`[1]`), t0); err == nil {
		t.Error("non-object args accepted")
	}
	if _, err := Edit(p, p.ArgsHash, []byte(`{"a":1,"a":1}`), t0); err == nil {
		t.Error("duplicate key accepted")
	}
}

func TestGroupID(t *testing.T) {
	a := GroupID("run1", "mail", "send_reply")
	if a != GroupID("run1", "mail", "send_reply") {
		t.Fatal("not deterministic")
	}
	if len(a) != 16 {
		t.Fatalf("want 16 hex, got %q", a)
	}
	if a == GroupID("run2", "mail", "send_reply") || a == GroupID("run1", "mail", "archive") {
		t.Fatal("different run or tool shares a group")
	}
}

func TestCheckSizes(t *testing.T) {
	if err := CheckSummary(string(make([]byte, 200))); err != nil {
		t.Errorf("200 bytes refused: %v", err)
	}
	long := ""
	for i := 0; i < 201; i++ {
		long += "a"
	}
	if err := CheckSummary(long); err == nil {
		t.Error("201 characters accepted")
	}
	for n, ok := range map[int]bool{0: false, 1: true, 20: true, 21: false} {
		if (CheckBatchSize(n) == nil) != ok {
			t.Errorf("batch %d: ok=%v", n, ok)
		}
	}
}
