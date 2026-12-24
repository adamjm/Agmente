package server

// The refresher (plan 13.2): only mapped read tools that the owner has set to runs are called, one
// server's failure leaves the others, error words are fixed, and the window is today to today+15.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/store"
)

// readRules: list_events and list_tasks are read tools; list_tasks is left at off.
var readRules = map[string][2]string{
	"list_events": {"runs", "read"},
	"list_tasks":  {"off", "read"},
	"create_task": {"asks", "change"},
}

func TestRefreshCallsOnlyReadRunsTools(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("list_events"), tool("list_tasks"), tool("create_task"), tool("complete_task")},
		readRules, &m)
	up.results["list_events"] = json.RawMessage(eventsResult)
	up.results["list_tasks"] = json.RawMessage(tasksResult)

	f.s.agenda.refreshAll(context.Background(), f.maps)

	if len(up.calls) != 1 || up.calls[0] != "list_events" {
		t.Fatalf("calls = %v; only list_events (read, runs) may be called", up.calls)
	}
	srcs, err := f.st.ListItemSources(context.Background())
	if err != nil || len(srcs) != 2 {
		t.Fatalf("sources = %+v, %v", srcs, err)
	}
	for _, s := range srcs {
		if s.Kind == "event" && !s.OK {
			t.Fatalf("events source = %+v; want ok", s)
		}
		if s.Kind == "task" && (s.OK || s.ErrorCode != "rule_off") {
			t.Fatalf("tasks source = %+v; want rule_off", s)
		}
	}
	items, _ := f.st.ListItems(context.Background(), "event")
	if len(items) != 1 || items[0].ItemID != "e1" {
		t.Fatalf("cached events = %+v", items)
	}
}

func TestRefreshOneServerDownLeavesOthers(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("list_events")}, readRules, &m)
	up.results["list_events"] = json.RawMessage(eventsResult)
	// The second server is not reachable: the resolver finds no upstream for it.
	f.maps[agendaOther] = m
	f.s.agenda.refreshAll(context.Background(), f.maps)

	ctx := context.Background()
	items, _ := f.st.ListItems(ctx, "event")
	if len(items) != 1 || items[0].ServerID != agendaServer {
		t.Fatalf("the reachable server's events = %+v", items)
	}
	src, err := f.st.ItemSourceOf(ctx, agendaOther, "event")
	if err != nil || src == nil || src.OK || src.ErrorCode != "server_offline" {
		t.Fatalf("the down server's source = %+v, %v", src, err)
	}
	if ok, _ := f.st.ItemSourceOf(ctx, agendaServer, "event"); ok == nil || !ok.OK {
		t.Fatalf("the reachable server's source = %+v", ok)
	}
}

func TestRefreshErrorWordsAreFixed(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("list_events"), tool("list_tasks")},
		map[string][2]string{"list_events": {"runs", "read"}, "list_tasks": {"runs", "read"}}, &m)
	secret := "upstream says: token sk-ABC123 leaked"
	up.errs["list_events"] = errors.New(secret)
	up.results["list_tasks"] = json.RawMessage(`{"isError":true,"content":[{"type":"text","text":"` + secret + `"}]}`)

	f.s.agenda.refreshAll(context.Background(), f.maps)

	ctx := context.Background()
	ev, _ := f.st.ItemSourceOf(ctx, agendaServer, "event")
	tk, _ := f.st.ItemSourceOf(ctx, agendaServer, "task")
	if ev == nil || ev.ErrorCode != "no_reply" || tk == nil || tk.ErrorCode != "tool_error" {
		t.Fatalf("sources = %+v / %+v", ev, tk)
	}
	for _, s := range []*store.ItemSource{ev, tk} {
		if strings.Contains(s.ErrorCode, "sk-") {
			t.Fatal("an error word carries upstream text")
		}
	}
	if strings.Contains(f.buf.String(), "sk-ABC123") {
		t.Fatal("upstream text reached the audit log")
	}
}

func TestRefreshWindowIsTodayToFifteenDays(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("list_events")}, readRules, &m)
	up.results["list_events"] = json.RawMessage(eventsResult)

	f.s.agenda.refreshAll(context.Background(), f.maps)

	if len(up.args) != 1 {
		t.Fatalf("calls = %v", up.calls)
	}
	var got map[string]string
	if err := json.Unmarshal([]byte(up.args[0]), &got); err != nil {
		t.Fatalf("args %q: %v", up.args[0], err)
	}
	if got["start"] != "2026-12-24T00:00:00Z" && got["start"] != "2026-12-24T00:00:00+00:00" {
		// The local midnight in London in December is UTC midnight.
		t.Fatalf("start = %q", got["start"])
	}
	if got["end"] != "2027-01-08T00:00:00Z" && got["end"] != "2027-01-08T00:00:00+00:00" {
		t.Fatalf("end = %q; want today plus 15 days", got["end"])
	}
}

func TestRefreshTooSoonIsRefused(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	f.serve(agendaServer, []mcpclient.Tool{tool("list_events")}, readRules, &m)
	ctx := context.Background()
	if _, rerr := f.s.agendaRefreshNow(ctx); rerr != nil {
		t.Fatalf("first refresh: %+v", rerr)
	}
	if _, rerr := f.s.agendaRefreshNow(ctx); rerr == nil || rerr.Code != rpcRefused {
		t.Fatalf("a second refresh within 30 s = %+v; want -32001", rerr)
	}
	f.now = f.now.Add(31e9)
	if _, rerr := f.s.agendaRefreshNow(ctx); rerr != nil {
		t.Fatalf("a refresh after 30 s: %+v", rerr)
	}
}

func TestRefreshSkipsFreshSources(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("list_events")}, readRules, &m)
	up.results["list_events"] = json.RawMessage(eventsResult)
	ctx := context.Background()
	f.s.agenda.ensureFresh(ctx, f.maps)
	f.s.agenda.wg.Wait()
	f.s.agenda.ensureFresh(ctx, f.maps)
	f.s.agenda.wg.Wait()
	if len(up.calls) != 1 {
		t.Fatalf("calls = %v; a fresh source must not be read again", up.calls)
	}
	f.now = f.now.Add(16 * 60 * 1e9) // past refreshSeconds (900)
	f.s.agenda.ensureFresh(ctx, f.maps)
	f.s.agenda.wg.Wait()
	if len(up.calls) != 2 {
		t.Fatalf("calls = %v; a stale source must be read", up.calls)
	}
}
