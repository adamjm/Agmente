package server

// The reasons on act errors that made no upstream call (the app codes against them):
// not_sent when no call was made, in_progress when the call is still running.

import (
	"context"
	"sync"
	"testing"
	"time"

	"acpcode/gateway/internal/mcpclient"
)

// The gateway is stopping: refused before anything is read or claimed.
func TestActNotSentWhenStopping(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("complete_task")}, map[string][2]string{"complete_task": {"runs", "change"}}, &m)
	f.seedCache(t)
	f.s.agenda.stop()
	_, rerr := f.s.agendaAct(context.Background(), owner, actParams(t, `{"action":"task_done","serverId":"`+agendaServer+`","itemId":"t1","clientId":"`+clientA+`"}`))
	if rerr == nil || rerr.Code != rpcInternal || actErr(rerr) != "not_sent" {
		t.Fatalf("stopping = %+v; want internal error with reason not_sent", rerr)
	}
	if len(up.calls) != 0 {
		t.Fatalf("calls = %v; a refused act makes no call", up.calls)
	}
	if rec, err := f.st.ActRecord(context.Background(), clientA); err != nil || rec != nil {
		t.Fatalf("record = %+v, %v; a not_sent refusal must not be stored", rec, err)
	}
}

// The act record cannot be read: refused before the claim, with no call.
func TestActNotSentWhenRecordUnreadable(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("complete_task")}, map[string][2]string{"complete_task": {"runs", "change"}}, &m)
	f.seedCache(t)
	if err := f.st.Close(); err != nil {
		t.Fatal(err)
	}
	_, rerr := f.s.agendaAct(context.Background(), owner, actParams(t, `{"action":"task_done","serverId":"`+agendaServer+`","itemId":"t1","clientId":"`+clientA+`"}`))
	if rerr == nil || rerr.Code != rpcInternal || actErr(rerr) != "not_sent" {
		t.Fatalf("unreadable record = %+v; want internal error with reason not_sent", rerr)
	}
	if len(up.calls) != 0 {
		t.Fatalf("calls = %v; no call without a readable record", up.calls)
	}
}

// The claim cannot be recorded (another request holds the clientId by the time it is claimed): the
// call is not made, and the claim of the other request is left as it was.
func TestActNotSentWhenClaimFails(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("complete_task")}, map[string][2]string{"complete_task": {"runs", "change"}}, &m)
	f.seedCache(t)
	var once sync.Once
	f.hook(&hookUp{up: up, onTools: func() {
		once.Do(func() {
			// Another request takes the clientId between the check and the claim.
			if _, err := f.st.ClaimAct(context.Background(), clientA, "other-request", "2026-12-24T09:00:00.000Z"); err != nil {
				t.Errorf("claim: %v", err)
			}
		})
	}})
	_, rerr := f.s.agendaAct(context.Background(), owner, actParams(t, `{"action":"task_done","serverId":"`+agendaServer+`","itemId":"t1","clientId":"`+clientA+`"}`))
	if rerr == nil || rerr.Code != rpcInternal || actErr(rerr) != "not_sent" {
		t.Fatalf("claim failure = %+v; want internal error with reason not_sent", rerr)
	}
	if len(up.calls) != 0 {
		t.Fatalf("calls = %v; a failed claim makes no call", up.calls)
	}
	rec, err := f.st.ActRecord(context.Background(), clientA)
	if err != nil || rec == nil || rec.Done || rec.Request != "other-request" {
		t.Fatalf("record = %+v, %v; the other request's claim must stand and nothing may be finished", rec, err)
	}
}

// A second request for a clientId whose call is still running, when the base context ends while it
// waits: in_progress, not a final outcome. The waiter reads the record before it waits, so the test
// lets it reach the wait (a short pause) before it ends the base context. The first call then
// finishes normally and its outcome is stored once.
func TestActInProgressWhileCallRuns(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("complete_task")}, map[string][2]string{"complete_task": {"runs", "change"}}, &m)
	f.seedCache(t)
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	f.hook(&hookUp{up: up, onCall: func() {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
	}})
	base, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.s.agenda.ctx = base
	p := actParams(t, `{"action":"task_done","serverId":"`+agendaServer+`","itemId":"t1","clientId":"`+clientA+`"}`)
	first := make(chan *rpcError, 1)
	go func() {
		_, rerr := f.s.agendaAct(context.Background(), owner, p)
		first <- rerr
	}()
	<-entered
	second := make(chan *rpcError, 1)
	go func() {
		_, rerr := f.s.agendaAct(context.Background(), owner, p)
		second <- rerr
	}()
	time.Sleep(200 * time.Millisecond) // let the second request reach its wait
	cancel()
	if rerr := <-second; rerr == nil || rerr.Code != rpcInternal || actErr(rerr) != "in_progress" {
		t.Fatalf("second request = %+v; want internal error with reason in_progress", rerr)
	}
	release <- struct{}{}
	if rerr := <-first; rerr != nil {
		t.Fatalf("first request = %+v; its own call still finishes", rerr)
	}
	if len(up.calls) != 1 {
		t.Fatalf("calls = %v; one call only", up.calls)
	}
}

// A store that cannot be read before the call (a stop closing things, a disk fault) is not_sent too,
// so the app does not report an unconfirmed task for one that was never sent.
func TestActNotSentWhenTheStoreFailsBeforeTheCall(t *testing.T) {
	cases := []struct {
		name, params string
		duringTools  bool // close the store while the server lists its tools, else before the act
	}{
		{"done, at the cached item", `{"action":"task_done","serverId":"` + agendaServer + `","itemId":"t1"}`, false},
		{"add, at the rule read", `{"action":"task_add","title":"Milk","clientId":"` + clientA + `"}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newAgendaFixture(t)
			m := agendaMapping()
			up := f.serve(agendaServer, []mcpclient.Tool{tool("complete_task"), tool("create_task")},
				map[string][2]string{"complete_task": {"runs", "change"}, "create_task": {"runs", "change"}}, &m)
			f.seedCache(t)
			if tc.duringTools {
				f.hook(&hookUp{up: up, onTools: func() { _ = f.st.Close() }})
			} else if err := f.st.Close(); err != nil {
				t.Fatal(err)
			}
			_, rerr := f.s.agendaAct(context.Background(), owner, actParams(t, tc.params))
			if rerr == nil || rerr.Code != rpcInternal || actErr(rerr) != "not_sent" {
				t.Fatalf("%+v; want internal error with reason not_sent", rerr)
			}
			if len(up.calls) != 0 {
				t.Fatalf("calls = %v; no call was to be made", up.calls)
			}
		})
	}
}
