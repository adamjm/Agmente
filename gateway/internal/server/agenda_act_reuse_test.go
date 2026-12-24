package server

// A clientId belongs to one request. Sent again with another title, action or identity, it is
// refused: it never gets the first request's result, never reaches a server, and never changes the
// first request's record.

import (
	"context"
	"testing"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/mcpclient"
)

func TestActClientIDReusedForAnotherRequestIsRefused(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("create_task"), tool("complete_task")},
		map[string][2]string{"create_task": {"runs", "change"}, "complete_task": {"runs", "change"}}, &m)
	ctx := context.Background()
	owner := audit.Who{Identity: "owner"}
	first := actParams(t, `{"action":"task_add","title":"Buy milk","clientId":"`+clientA+`"}`)
	if _, rerr := f.s.agendaAct(ctx, owner, first); rerr != nil {
		t.Fatalf("first act: %+v", rerr)
	}
	others := []struct {
		name, params string
		who          audit.Who
	}{
		{"title", `{"action":"task_add","title":"Buy bread","clientId":"` + clientA + `"}`, owner},
		{"due", `{"action":"task_add","title":"Buy milk","due":"2026-12-25","clientId":"` + clientA + `"}`, owner},
		{"action", `{"action":"task_done","serverId":"` + agendaServer + `","itemId":"t1","clientId":"` + clientA + `"}`, owner},
		{"identity", `{"action":"task_add","title":"Buy milk","clientId":"` + clientA + `"}`, audit.Who{Identity: "other"}},
	}
	for _, when := range []string{"before a restart", "after a restart"} {
		for _, o := range others {
			res, rerr := f.s.agendaAct(ctx, o.who, actParams(t, o.params))
			if res != nil || rerr == nil || rerr.Code != rpcInvalidParams || actErr(rerr) != "client_id_reused" {
				t.Fatalf("%s, other %s = %v, %+v; want client_id_reused", when, o.name, res, rerr)
			}
		}
		// The first request still gets its own answer.
		if res, rerr := f.s.agendaAct(ctx, owner, first); res == nil || rerr != nil {
			t.Fatalf("%s, the first request again = %v, %+v", when, res, rerr)
		}
		f.restart()
	}
	if len(up.calls) != 1 {
		t.Fatalf("calls = %v; want one", up.calls)
	}
}

// A mismatched resend must not store its refusal as the outcome of an unfinished claim.
func TestActReuseDoesNotOverwriteAnUnfinishedClaim(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"runs", "change"}}, &m)
	f.hook(&hookUp{up: up, onCall: func() {
		if err := f.st.Close(); err != nil {
			t.Error(err)
		}
	}})
	ctx := context.Background()
	owner := audit.Who{Identity: "owner"}
	first := actParams(t, `{"action":"task_add","title":"Buy milk","clientId":"`+clientA+`"}`)
	f.s.agendaAct(ctx, owner, first)
	f.reopen()
	_, rerr := f.s.agendaAct(ctx, owner, actParams(t, `{"action":"task_add","title":"Buy bread","clientId":"`+clientA+`"}`))
	if actErr(rerr) != "client_id_reused" {
		t.Fatalf("other title = %+v; want client_id_reused", rerr)
	}
	if rec, err := f.st.ActRecord(ctx, clientA); err != nil || rec == nil || rec.Done {
		t.Fatalf("record = %+v, %v; the claim must be untouched", rec, err)
	}
	if _, rerr := f.s.agendaAct(ctx, owner, first); actErr(rerr) != "no_reply" {
		t.Fatalf("the first request = %+v; want no_reply", rerr)
	}
}

// While the first request is under way and has made no claim yet, another request with its clientId is refused, not made to wait for it.
func TestActReuseWhileTheCallRunsIsRefused(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"runs", "change"}}, &m)
	ctx := context.Background()
	owner := audit.Who{Identity: "owner"}
	var during *rpcError
	f.hook(&hookUp{up: up, onTools: func() {
		done := make(chan *rpcError, 1)
		go func() {
			_, rerr := f.s.agendaAct(ctx, owner, actParams(t, `{"action":"task_add","title":"Buy bread","clientId":"`+clientA+`"}`))
			done <- rerr
		}()
		select {
		case during = <-done:
		case <-time.After(500 * time.Millisecond):
		}
	}})
	if _, rerr := f.s.agendaAct(ctx, owner, actParams(t, `{"action":"task_add","title":"Buy milk","clientId":"`+clientA+`"}`)); rerr != nil {
		t.Fatalf("first act: %+v", rerr)
	}
	if actErr(during) != "client_id_reused" {
		t.Fatalf("during the call = %+v; want client_id_reused", during)
	}
}

// A phone that disconnects cancels its request. The call is still made and its outcome stored, so
// no claim is left unfinished.
func TestActCancelledRequestLeavesNoOpenClaim(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"runs", "change"}}, &m)
	ctx, cancel := context.WithCancel(context.Background())
	f.hook(&hookUp{up: up, onTools: cancel})
	if _, rerr := f.s.agendaAct(ctx, audit.Who{Identity: "owner"}, actParams(t, `{"action":"task_add","title":"Buy milk","clientId":"`+clientA+`"}`)); rerr != nil {
		t.Fatalf("act: %+v", rerr)
	}
	if rec, err := f.st.ActRecord(context.Background(), clientA); err != nil || rec == nil || !rec.Done || !rec.OK {
		t.Fatalf("record = %+v, %v; want a finished success", rec, err)
	}
}
