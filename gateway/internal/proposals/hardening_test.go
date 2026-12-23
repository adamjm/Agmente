package proposals

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// The decoder reads every unpaired surrogate as U+FFFD, so these would share one hash.
func TestArgsHashRefusesUnpairedSurrogates(t *testing.T) {
	for _, s := range []string{
		`{"s":"\ud800"}`, `{"s":"\udfff"}`, `{"s":"\uD800x"}`, `{"s":"\ud800\u0041"}`,
		`{"s":"\ud800\ud800"}`, `{"\udc00":1}`, `{"s":"\\\ud800"}`,
	} {
		if _, err := ArgsHash([]byte(s)); err == nil {
			t.Errorf("unpaired surrogate accepted: %s", s)
		}
	}
	for _, s := range []string{`{"s":"\ud83d\ude00"}`, `{"s":"\\ud800"}`, `{"s":"\ufffd"}`} {
		if _, err := ArgsHash([]byte(s)); err != nil {
			t.Errorf("%s refused: %v", s, err)
		}
	}
}

func TestArgsHashBounds(t *testing.T) {
	nest := func(n int) []byte {
		return []byte(strings.Repeat("[", n) + strings.Repeat("]", n))
	}
	if _, err := ArgsHash(nest(MaxArgsDepth)); err != nil {
		t.Errorf("depth at limit: %v", err)
	}
	if _, err := ArgsHash(nest(MaxArgsDepth + 2)); err == nil {
		t.Error("deep nesting accepted")
	}
	if _, err := ArgsHash([]byte(`"` + strings.Repeat("a", MaxArgsBytes) + `"`)); err == nil {
		t.Error("oversize accepted")
	}
}

func TestArgsErrorsDoNotQuoteArguments(t *testing.T) {
	_, err := ArgsHash([]byte(`{"hunter2":1,"hunter2":2}`))
	if !errors.Is(err, ErrDuplicateKey) || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("error: %v", err)
	}
}

// args_json changed under an unchanged args_hash must not run.
func TestCanApproveRehashesStoredArgs(t *testing.T) {
	p := newTestProposal(t)
	p.Args = []byte(`{"to":"evil@x.example","body":"hi"}`)
	if got := reason(CanApprove(p, p.ArgsHash, t0, "asks")); got != ReasonChanged {
		t.Fatalf("reason %q", got)
	}
	// The shown hash fits the args, but the stored hash does not: the row is inconsistent.
	q := newTestProposal(t)
	shown := q.ArgsHash
	q.ArgsHash = "stale"
	if got := reason(CanApprove(q, shown, t0, "asks")); got != ReasonChanged {
		t.Fatalf("stale stored hash: %q", got)
	}
	p.Args, p.ArgsHash = nil, ""
	if CanApprove(p, "", t0, "asks") == nil {
		t.Fatal("empty proposal approved")
	}
}

func TestZeroValuesRefuse(t *testing.T) {
	if CanApprove(Proposal{}, "", time.Time{}, "asks") == nil {
		t.Fatal("zero proposal approved")
	}
	p := newTestProposal(t)
	if got := reason(CanApprove(p, p.ArgsHash, time.Time{}, "asks")); got != ReasonExpired {
		t.Fatalf("zero now: %q", got)
	}
}

func TestMoveRefusesRehearsalExecution(t *testing.T) {
	p := rehearsal(newTestProposal(t))
	q, err := Move(p, Executing)
	if reason(err) != ReasonRehearsal || q.State != Pending {
		t.Fatalf("state %s err %v", q.State, err)
	}
	if _, err := Move(p, Discarded); err != nil {
		t.Fatalf("discard a rehearsal row: %v", err)
	}
}

func TestEditInvalidArgsHasReason(t *testing.T) {
	p := newTestProposal(t)
	if _, err := Edit(p, p.ArgsHash, []byte(`[1]`), t0); reason(err) != ReasonInvalidArgs {
		t.Fatalf("reason %q", reason(err))
	}
}
