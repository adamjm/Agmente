package server

import (
	"io"
	"testing"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
)

// D-141: only an explicit allow_once from the held call's own options approves it.
func TestHeldOnlyAllowOnceApproves(t *testing.T) {
	cases := []struct {
		name    string
		outcome string // "" means nil
		want    bool
	}{
		{"allow_once selected", `{"outcome":"selected","optionId":"allow_once"}`, true},
		{"reject_once selected", `{"outcome":"selected","optionId":"reject_once"}`, false},
		{"cancelled", `{"outcome":"cancelled"}`, false},
		{"another option id", `{"outcome":"selected","optionId":"proceed_once"}`, false},
		{"allow kind under another id", `{"outcome":"selected","optionId":"allow_always"}`, false},
		{"selected with no option", `{"outcome":"selected"}`, false},
		{"wrong case", `{"outcome":"selected","optionId":"ALLOW_ONCE"}`, false},
		{"nil outcome (agent exit, timeout)", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &Server{}
			p := &permission{decide: make(chan bool, 1)}
			var outcome *jsonv.Value
			if c.outcome != "" {
				v, err := jsonv.Parse([]byte(c.outcome))
				if err != nil {
					t.Fatal(err)
				}
				outcome = v
			}
			s.decideHeld(p, outcome)
			if got := <-p.decide; got != c.want {
				t.Fatalf("approved = %v, want %v", got, c.want)
			}
		})
	}
}

// A second answer to a held call never blocks, and the first one stands.
func TestHeldDecisionIsSentOnce(t *testing.T) {
	s := &Server{}
	p := &permission{decide: make(chan bool, 1)}
	reject, _ := jsonv.Parse([]byte(`{"outcome":"selected","optionId":"reject_once"}`))
	allow, _ := jsonv.Parse([]byte(`{"outcome":"selected","optionId":"allow_once"}`))
	s.decideHeld(p, reject)
	s.decideHeld(p, allow) // must not block, must not replace the first answer
	if got := <-p.decide; got {
		t.Fatal("the first answer was reject, but the call was approved")
	}
}

// The gateway's hold is H = min(approval timeout, one hour), never less than a second.
func TestHeldTimeoutCap(t *testing.T) {
	cases := []struct {
		secs int64
		want time.Duration
	}{
		{43200, time.Hour},
		{3600, time.Hour},
		{120, 120 * time.Second},
		{0, time.Second},
	}
	for _, c := range cases {
		if got := heldTimeout(c.secs); got != c.want {
			t.Errorf("heldTimeout(%d) = %v, want %v", c.secs, got, c.want)
		}
	}
}

// probe 10.4: omp's MCP timeout must outlast the hold, so it is H plus a margin, in milliseconds.
func TestOmpMCPTimeoutOutlastsHold(t *testing.T) {
	if got, want := ompMCPTimeoutEnv(120), "OMP_MCP_TIMEOUT_MS=240000"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if got, want := ompMCPTimeoutEnv(43200), "OMP_MCP_TIMEOUT_MS=3720000"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// D-141: only a full-scope token answers a held call. scope.go refuses the others on the wire first;
// this is the second check, on the approval itself.
func TestHeldAnswerNeedsFullScope(t *testing.T) {
	s := &Server{audit: audit.New(io.Discard), perms: map[string]*permission{
		"held":  {id: "held", decide: make(chan bool, 1)},
		"agent": {id: "agent"},
	}}
	for _, scope := range []string{config.ScopeIntent, config.ScopeConnector, "", "Full", "unknown"} {
		if s.heldScopeRefusal("held", audit.Who{Scope: scope}, "_acpcode/approvals/answer") == nil {
			t.Errorf("scope %q may answer a held call", scope)
		}
	}
	if s.heldScopeRefusal("held", audit.Who{Scope: config.ScopeFull}, "response") != nil {
		t.Error("the full scope may not answer a held call")
	}
}
