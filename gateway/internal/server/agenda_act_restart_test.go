package server

// A clientId's act survives a restart of the gateway (schema 16, act_claims): a resend after a
// restart is answered from the stored outcome, a claim with no outcome is reported as no_reply and
// never sent again, and a refusal that made no call leaves no record.

import (
	"context"
	"encoding/json"
	"testing"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/mcpclient"
)

func TestActRestartIsOneUpstreamCall(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"runs", "change"}}, &m)
	ctx := context.Background()
	p := actParams(t, `{"action":"task_add","title":"Buy milk","due":"2026-12-25","clientId":"`+clientA+`"}`)
	first, rerr := f.s.agendaAct(ctx, audit.Who{Identity: "owner"}, p)
	if rerr != nil {
		t.Fatalf("first act: %+v", rerr)
	}
	f.restart()
	second, rerr := f.s.agendaAct(ctx, audit.Who{Identity: "owner"}, p)
	if rerr != nil {
		t.Fatalf("resend after restart: %+v", rerr)
	}
	if len(up.calls) != 1 {
		t.Fatalf("calls = %v; a clientId is one upstream call, restart or not", up.calls)
	}
	a, _ := json.Marshal(first)
	b, _ := json.Marshal(second)
	if string(a) != string(b) {
		t.Fatalf("the resend answer after restart differs: %s vs %s", a, b)
	}
}

func TestActRestartAfterFailedCallIsNotRetried(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"runs", "change"}}, &m)
	up.errs["create_task"] = context.DeadlineExceeded
	ctx := context.Background()
	p := actParams(t, `{"action":"task_add","title":"Buy milk","clientId":"`+clientA+`"}`)
	if _, rerr := f.s.agendaAct(ctx, audit.Who{Identity: "owner"}, p); rerr == nil || rerr.Code != rpcInternal {
		t.Fatalf("first act = %+v; want the failure", rerr)
	}
	f.restart()
	delete(up.errs, "create_task") // a retry would now succeed, so a second call would show
	_, rerr := f.s.agendaAct(ctx, audit.Who{Identity: "owner"}, p)
	if rerr == nil || rerr.Code != rpcInternal || actErr(rerr) != "no_reply" {
		t.Fatalf("resend after restart = %+v; want the stored no_reply", rerr)
	}
	if len(up.calls) != 1 {
		t.Fatalf("calls = %v; a failed call is not sent again after a restart", up.calls)
	}
}

// A claim with no stored outcome is what a crash between the call and its record leaves. The gateway
// cannot know whether the server acted, so it reports no_reply and does not call again.
func TestActClaimWithoutOutcomeIsNoReplyAndNeverSent(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"runs", "change"}}, &m)
	if ok, err := f.st.ClaimAct(context.Background(), clientA, actDigest("owner", actRequest{action: "task_add", title: "Buy milk"}), "2026-12-24T09:00:00.000Z"); err != nil || !ok {
		t.Fatalf("claim = %v, %v", ok, err)
	}
	f.restart()
	ctx := context.Background()
	p := actParams(t, `{"action":"task_add","title":"Buy milk","clientId":"`+clientA+`"}`)
	for i := range 2 {
		_, rerr := f.s.agendaAct(ctx, audit.Who{Identity: "owner"}, p)
		if rerr == nil || rerr.Code != rpcInternal || actErr(rerr) != "no_reply" {
			t.Fatalf("send %d = %+v; want no_reply", i+1, rerr)
		}
	}
	if len(up.calls) != 0 {
		t.Fatalf("calls = %v; an unfinished claim must not reach the server", up.calls)
	}
}

func TestActRefusalLeavesNoRecordAndCanBeSentAfterFix(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"off", "change"}}, &m)
	ctx := context.Background()
	p := actParams(t, `{"action":"task_add","title":"Buy milk","clientId":"`+clientA+`"}`)
	if _, rerr := f.s.agendaAct(ctx, audit.Who{Identity: "owner"}, p); actErr(rerr) != "rule_off" {
		t.Fatalf("rule off = %+v", rerr)
	}
	if rec, err := f.st.ActRecord(ctx, clientA); err != nil || rec != nil {
		t.Fatalf("a refusal that made no call left a record: %+v, %v", rec, err)
	}
	f.restart()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"runs", "change"}}, &m)
	if _, rerr := f.s.agendaAct(ctx, audit.Who{Identity: "owner"}, p); rerr != nil || len(up.calls) != 1 {
		t.Fatalf("after the fix: rerr = %+v, calls = %v; want one call", rerr, up.calls)
	}
}

// A stop while the server is being called: the database closes under the call, so the outcome cannot
// be stored. The claim made before the call must then forbid a second call after the restart.
func TestActStopDuringTheCallIsNeverSentAgain(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"runs", "change"}}, &m)
	f.hook(&hookUp{up: up, onCall: func() {
		if err := f.st.Close(); err != nil {
			t.Error(err)
		}
	}})
	ctx := context.Background()
	p := actParams(t, `{"action":"task_add","title":"Buy milk","clientId":"`+clientA+`"}`)
	f.s.agendaAct(ctx, audit.Who{Identity: "owner"}, p) // the answer is lost with the process
	f.reopen()
	_, rerr := f.s.agendaAct(ctx, audit.Who{Identity: "owner"}, p)
	if rerr == nil || actErr(rerr) != "no_reply" {
		t.Fatalf("resend after the stop = %+v; want no_reply", rerr)
	}
	if len(up.calls) != 1 {
		t.Fatalf("calls = %v; the stopped call must not be made again", up.calls)
	}
}
