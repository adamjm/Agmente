package server

// The productivity methods (plan 13.3, 13.4): act refuses a rule that is not Runs or Asks, makes one
// upstream call per clientId, refuses an item the cache does not hold, and keeps the title out of the
// audit log. The views answer from the cache with lists, never null.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/store"
)

const clientA = "11111111-2222-4333-8444-555555555555"
const clientB = "66666666-7777-4888-8999-aaaaaaaaaaaa"

func actParams(t *testing.T, s string) *jsonv.Value { return parseJSON(t, s) }

// seedCache puts one task and one event in the cache, as a refresh would.
func (f *agendaFixture) seedCache(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	at := f.now.UTC().Format("2006-01-02T15:04:05Z")
	if err := f.st.ReplaceItems(ctx, store.ItemSource{ServerID: agendaServer, Kind: "task", FetchedAt: at, Checked: at, OK: true},
		[]store.Item{{ServerID: agendaServer, Kind: "task", ItemID: "t1", Data: `{"ID":"t1","Title":"Renew passport","Due":"2026-12-24T00:00:00Z","DueAllDay":true}`}}); err != nil {
		t.Fatal(err)
	}
}

func actErr(rerr *rpcError) string {
	if rerr == nil {
		return ""
	}
	if d, ok := rerr.Data.(map[string]string); ok {
		return d["reason"]
	}
	return ""
}

func TestActRuleOffIsRefusedWithoutACall(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("list_events"), tool("complete_task")},
		map[string][2]string{"complete_task": {"off", "change"}}, &m)
	f.seedCache(t)
	_, rerr := f.s.agendaAct(context.Background(), audit.Who{Identity: "owner"}, actParams(t, `{"action":"task_done","serverId":"`+agendaServer+`","itemId":"t1","clientId":"`+clientA+`"}`))
	if rerr == nil || rerr.Code != rpcRefused || actErr(rerr) != "rule_off" {
		t.Fatalf("rule off = %+v; want -32001 rule_off", rerr)
	}
	if len(up.calls) != 0 {
		t.Fatalf("calls = %v; a refused act makes no call", up.calls)
	}
}

func TestActIrreversibleOrSendIsRefusedWithoutACall(t *testing.T) {
	for name, c := range map[string]struct {
		class      string
		reversible bool
	}{"irreversible": {"change", false}, "send": {"send", true}} {
		t.Run(name, func(t *testing.T) {
			f := newAgendaFixture(t)
			m := agendaMapping()
			up := f.serve(agendaServer, []mcpclient.Tool{tool("list_events"), tool("complete_task")},
				map[string][2]string{"complete_task": {"asks", c.class}}, &m)
			f.seedCache(t)
			ctx := context.Background()
			rev, err := f.st.SourceRevision(ctx, agendaServer)
			if err != nil {
				t.Fatal(err)
			}
			list, err := f.st.ListTools(ctx, agendaServer)
			if err != nil {
				t.Fatal(err)
			}
			hash := findTool(list, "complete_task").SchemaHash
			if _, err := f.st.SetToolRules(ctx, agendaServer, rev, []store.RuleChange{{Name: "complete_task", Rule: "asks", ReviewedHash: hash, Reversible: &c.reversible}}, "t", "test"); err != nil {
				t.Fatal(err)
			}
			can, err := f.s.canWrite(ctx, f.maps, "task_done")
			if err != nil || can[agendaServer] {
				t.Fatalf("canWrite = %v, %v; want false", can, err)
			}
			_, rerr := f.s.agendaAct(ctx, audit.Who{Identity: "owner"}, actParams(t, `{"action":"task_done","serverId":"`+agendaServer+`","itemId":"t1","clientId":"`+clientA+`"}`))
			if rerr == nil || actErr(rerr) != "irreversible" || len(up.calls) != 0 {
				t.Fatalf("act = %+v, calls %v; want irreversible and no call", rerr, up.calls)
			}
		})
	}
}

// Replaces TestActWithoutMappingIsNoMapping. With no server that maps task_add, the add goes to the
// gateway's own list (D-180), with no upstream call.
func TestActWithoutMappingGoesToOwnList(t *testing.T) {
	f := newAgendaFixture(t)
	f.serve(agendaServer, []mcpclient.Tool{tool("list_events")}, nil, nil)
	ctx := context.Background()
	_, rerr := f.s.agendaAct(ctx, audit.Who{Identity: "owner"}, actParams(t, `{"action":"task_add","title":"Buy milk","clientId":"`+clientA+`"}`))
	if rerr != nil {
		t.Fatalf("no mapping = %+v; want the own list to take the add", rerr)
	}
	if n, err := f.st.CountOpenOwnTasks(ctx); err != nil || n != 1 {
		t.Fatalf("own open tasks = %d, %v; want 1", n, err)
	}
}

// A server that maps task_add keeps the add while its tool is off: the add is refused and the own list
// is not used instead (D-180).
func TestActDesignatedServerOffIsRefusedNotOwnList(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"off", "change"}}, &m)
	ctx := context.Background()
	_, rerr := f.s.agendaAct(ctx, audit.Who{Identity: "owner"}, actParams(t, `{"action":"task_add","title":"Buy milk","clientId":"`+clientA+`"}`))
	if rerr == nil || actErr(rerr) != "rule_off" {
		t.Fatalf("designated off = %+v; want rule_off", rerr)
	}
	if n, err := f.st.CountOpenOwnTasks(ctx); err != nil || n != 0 {
		t.Fatalf("own open tasks = %d, %v; want 0", n, err)
	}
}

func TestActSameClientIDIsOneCall(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"runs", "change"}}, &m)
	ctx := context.Background()
	p := actParams(t, `{"action":"task_add","title":"Buy milk","due":"2026-12-25","clientId":"`+clientA+`"}`)
	first, rerr := f.s.agendaAct(ctx, audit.Who{Identity: "owner"}, p)
	if rerr != nil {
		t.Fatalf("first act: %+v", rerr)
	}
	second, rerr := f.s.agendaAct(ctx, audit.Who{Identity: "owner"}, p)
	if rerr != nil {
		t.Fatalf("resend: %+v", rerr)
	}
	if len(up.calls) != 1 {
		t.Fatalf("calls = %v; one clientId is one upstream call", up.calls)
	}
	a, _ := json.Marshal(first)
	b, _ := json.Marshal(second)
	if string(a) != string(b) {
		t.Fatalf("the resend answer differs: %s vs %s", a, b)
	}
	if !strings.Contains(up.args[0], `"title":"Buy milk"`) || !strings.Contains(up.args[0], `"due":"2026-12-25"`) {
		t.Fatalf("args = %s", up.args[0])
	}
}

func TestActFailedCallIsNotRetried(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"runs", "change"}}, &m)
	up.errs["create_task"] = context.DeadlineExceeded
	ctx := context.Background()
	p := actParams(t, `{"action":"task_add","title":"Buy milk","clientId":"`+clientB+`"}`)
	_, rerr1 := f.s.agendaAct(ctx, audit.Who{Identity: "owner"}, p)
	_, rerr2 := f.s.agendaAct(ctx, audit.Who{Identity: "owner"}, p)
	if rerr1 == nil || rerr2 == nil || len(up.calls) != 1 {
		t.Fatalf("errors %+v, %+v; calls %v: a failed call must not be sent again", rerr1, rerr2, up.calls)
	}
}

func TestActUnknownItemIsRefused(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("complete_task")}, map[string][2]string{"complete_task": {"runs", "change"}}, &m)
	_, rerr := f.s.agendaAct(context.Background(), audit.Who{Identity: "owner"}, actParams(t, `{"action":"task_done","serverId":"`+agendaServer+`","itemId":"nope","clientId":"`+clientA+`"}`))
	if rerr == nil || rerr.Code != rpcInvalidParams || len(up.calls) != 0 {
		t.Fatalf("unknown item = %+v, calls %v; want -32602 and no call", rerr, up.calls)
	}
}

func TestActTitleLimits(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"runs", "change"}}, &m)
	long := strings.Repeat("é", 201)
	for _, title := range []string{"", "   ", long} {
		p := actParams(t, `{"action":"task_add","title":"`+title+`","clientId":"`+clientA+`"}`)
		if _, rerr := f.s.agendaAct(context.Background(), audit.Who{Identity: "owner"}, p); rerr == nil || rerr.Code != rpcInvalidParams {
			t.Fatalf("title %q = %+v; want -32602", title, rerr)
		}
	}
}

func TestActAuditHoldsNoTitle(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"runs", "change"}}, &m)
	if _, rerr := f.s.agendaAct(context.Background(), audit.Who{Identity: "owner"}, actParams(t, `{"action":"task_add","title":"Secret plan xyz","clientId":"`+clientA+`"}`)); rerr != nil {
		t.Fatalf("act: %+v", rerr)
	}
	if strings.Contains(f.buf.String(), "Secret plan xyz") {
		t.Fatal("a task title reached the audit log")
	}
}

func TestViewsListEmptyAsArrays(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	f.serve(agendaServer, []mcpclient.Tool{tool("list_events")}, readRules, &m)
	res, rerr := f.s.agendaToday(context.Background())
	if rerr != nil {
		t.Fatalf("today: %+v", rerr)
	}
	raw, _ := json.Marshal(res)
	for _, key := range []string{`"events":[]`, `"tasks":[]`, `"proposals":[]`, `"notes":[]`} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("today = %s; want %s", raw, key)
		}
	}
}
