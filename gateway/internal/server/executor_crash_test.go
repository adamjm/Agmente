package server

// A crash between the upstream call and the record of its result (plan 12.4, T-69, D-141). The call
// reaches the server once; the process dies before the result is stored. The row must stay
// executing, a restart must mark it unknown without a second call, and no later approval may call
// the tool again.

import (
	"context"
	"testing"

	"acpcode/gateway/internal/proposals"
	"acpcode/gateway/internal/store"
)

func TestSimExecutorCrash(t *testing.T) {
	f := newPropFixture(t, "asks", true)
	p := f.add("p1", sendArgs, false)
	ctx := context.Background()

	// The crash: the call has been made, then the goroutine dies before FinishProposal. A panic is
	// how the executor sees that inside approveOne (approveRecovered keeps it from ending the gateway).
	f.up.onCall = func() { panic("simulated crash after the call") }
	got := f.approve("p1", p.ArgsHash)
	if got.Reason != "store_error" {
		t.Fatalf("crashed approve = %+v, want store_error", got)
	}
	if row := f.get("p1"); row.State != proposals.Executing {
		t.Fatalf("row after crash = %+v, want executing", row)
	}
	if len(f.up.calls) != 1 {
		t.Fatalf("calls after crash = %d, want 1", len(f.up.calls))
	}

	// The restart: a new connection to the same database and a new executor, as a new process has.
	// Recovery marks the claimed row unknown and does not touch the server.
	f.up.onCall = nil
	f.restart()
	if err := f.ex.recoverProposals(ctx); err != nil {
		t.Fatal(err)
	}
	row := f.get("p1")
	if row.State != proposals.Unknown || row.ResultCode != "gateway_restart" {
		t.Fatalf("row after restart = %+v, want unknown/gateway_restart", row)
	}
	if len(f.up.calls) != 1 {
		t.Fatalf("calls after restart = %d, want 1: recovery must not call", len(f.up.calls))
	}

	// Any later approval of the same proposal is refused, and makes no call.
	if again := f.approve("p1", p.ArgsHash); again.Reason != "already_decided" {
		t.Fatalf("approve after restart = %+v, want already_decided", again)
	}
	if len(f.up.calls) != 1 {
		t.Fatalf("calls after a second approve = %d, want 1", len(f.up.calls))
	}
}

// restart closes the fixture's database and opens it again with a new executor, keeping the fake
// server, so nothing held in memory survives.
func (f *propFixture) restart() {
	f.t.Helper()
	if err := f.st.Close(); err != nil {
		f.t.Fatal(err)
	}
	st, err := store.Open(f.dbPath)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = st.Close() })
	old := f.ex
	f.st, f.srv.store, f.up.st = st, st, st
	f.ex = &proposalExecutor{st: st, audit: old.audit, who: old.who, by: old.by, now: old.now, timeout: old.timeout, resolve: old.resolve}
}
