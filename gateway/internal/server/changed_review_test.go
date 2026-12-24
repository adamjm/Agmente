package server

// What gives a productivity changed notice, and what must not (a notice makes the app read again, so
// a notice from a read, or from nothing new, would repeat without end).

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/mcpservers"
)

// No method the app may call to read the state is one that announces a change.
func TestChangedNeverFromARead(t *testing.T) {
	for m := range productivityReadMethods {
		if routineWriteMethods[m] {
			t.Errorf("%s reads and announces a change", m)
		}
	}
	if !productivityReadMethods["_acpcode/routines/run"] {
		t.Error("routines/run reads one run; its caller is told of changes")
	}
}

// A model draft is saved off the request path, so the save itself announces it.
func TestChangedOnDraftSave(t *testing.T) {
	f, d := draftFixture(t)
	c := testSocket()
	f.s.changes().subscribe(c)
	args := `{"name":"Mail","instructions":"Read the mail.","schedule":{"days":[1],"times":["07:00"]}}`
	if _, err := f.s.draftCall(d, []byte(args)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(c.out) > 0 }, "the notice of the saved draft")
	if got := drain(c)[0]; !strings.Contains(got, `"what":"routines"`) {
		t.Fatalf("got %s", got)
	}
}

// The refresh announces new records and a new failure, and nothing when a read repeats itself.
func TestChangedOnlyOnNewItems(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("list_events")}, readRules, &m)
	m.Tasks = nil
	f.maps[agendaServer] = m
	up.results["list_events"] = json.RawMessage(eventsResult)
	n := 0
	f.s.agenda.changed = func() { n++ }
	step := func(what string, want int) {
		t.Helper()
		f.now = f.now.Add(time.Hour)
		f.s.agenda.refreshAll(context.Background(), f.maps)
		if n != want {
			t.Fatalf("%s: %d notices in all, want %d", what, n, want)
		}
	}
	step("first read", 1)
	step("the same records", 1)
	up.results["list_events"] = json.RawMessage(strings.Replace(eventsResult, "Design sync", "Moved", 1))
	step("a changed record", 2)
	up.toolsErr = context.DeadlineExceeded
	step("the server goes away", 3)
	step("still away", 3)
	up.toolsErr = nil
	step("back with the same records", 4)
}

// The health loop announces a change of state once, not every check.
func TestHealthChangedOnlyOnTransition(t *testing.T) {
	conn := &fakeHealthConn{}
	h, _, _ := newTestHealth(t, conn, nil)
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return now }
	n := 0
	h.changed = func() { n++ }
	step := func(what string, want int) {
		t.Helper()
		h.runDue(context.Background())
		now = now.Add(time.Hour)
		if n != want {
			t.Fatalf("%s: %d notices in all, want %d", what, n, want)
		}
	}
	step("first check", 1)
	step("still ok", 1)
	conn.initErr = mcpclient.ErrTransport
	step("down", 2)
	step("still down", 2)
	conn.initErr = nil
	step("up again", 3)
}

// A stdio server marked sandbox "none" is never started by the checks, and an old state is dropped.
func TestHealthNeverStartsUnsandboxed(t *testing.T) {
	conn := &fakeHealthConn{}
	h, st, f := newTestHealth(t, conn, nil)
	entry := mcpservers.Full{Entry: mcpservers.Entry{ID: f.Entry.ID, Name: "mail", Transport: "stdio", Command: "/bin/cat"}}
	h.list = func() ([]mcpservers.Full, error) { return []mcpservers.Full{entry}, nil }
	ctx := context.Background()
	h.runDue(ctx) // sandboxed: checked
	if countInit(conn) != 1 {
		t.Fatalf("a sandboxed server was not checked: %v", conn.got())
	}
	entry.Entry.Sandbox = "none"
	n := 0
	h.changed = func() { n++ }
	h.runDue(ctx)
	h.runDue(ctx)
	if countInit(conn) != 1 {
		t.Fatalf("an unsandboxed server was started: %v", conn.got())
	}
	if state, _, err := st.SourceState(ctx, f.Entry.ID); err != nil || state != "unknown" || n != 1 {
		t.Fatalf("state %q, %d notices, %v; want unknown and one notice", state, n, err)
	}
}

// An edited server is checked at the next look, without waiting for the interval.
func TestHealthChecksEditedServer(t *testing.T) {
	conn := &fakeHealthConn{}
	h, _, f := newTestHealth(t, conn, nil)
	h.list = func() ([]mcpservers.Full, error) { return []mcpservers.Full{f}, nil }
	ctx := context.Background()
	h.runDue(ctx)
	h.runDue(ctx)
	f.Entry.URL = "http://127.0.0.1:2/mcp"
	h.runDue(ctx)
	if countInit(conn) != 2 {
		t.Fatalf("%d checks, want 2 (first, and after the edit)", countInit(conn))
	}
}

// A server checked between two looks of the loop is checked again after about every, not twice that.
func TestHealthDueNotDeferredAWholeInterval(t *testing.T) {
	h, _, f := newTestHealth(t, &fakeHealthConn{}, nil)
	second := f
	second.Entry.ID = "22222222222222222222222222222222"
	var mu sync.Mutex
	list := []mcpservers.Full{f}
	var at []time.Time
	h.list = func() ([]mcpservers.Full, error) { mu.Lock(); defer mu.Unlock(); return list, nil }
	h.dial = func(_ context.Context, x mcpservers.Full) (healthConn, error) {
		if x.Entry.ID == second.Entry.ID {
			mu.Lock()
			at = append(at, time.Now())
			mu.Unlock()
		}
		return &fakeHealthConn{}, nil
	}
	h.every = 2 * time.Second
	h.start()
	defer h.stop()
	time.Sleep(time.Second)
	mu.Lock()
	list = []mcpservers.Full{f, second}
	mu.Unlock()
	h.wake()
	count := func() int { mu.Lock(); defer mu.Unlock(); return len(at) }
	waitFor(t, func() bool { return count() == 1 }, "the check of the new server")
	time.Sleep(2700 * time.Millisecond)
	if count() < 2 {
		t.Fatal("the server was not checked again within 2.7 s of an interval of 2 s")
	}
}

// A task ticked off on one device is announced, so the others read again.
func TestChangedOnTaskDone(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("list_tasks"), tool("complete_task")},
		map[string][2]string{"list_tasks": {"runs", "read"}, "complete_task": {"asks", "change"}}, &m)
	up.results["list_tasks"] = json.RawMessage(tasksResult)
	up.results["complete_task"] = json.RawMessage(`{"structuredContent":{}}`)
	m.Events = nil
	f.maps[agendaServer] = m
	f.s.agenda.refreshAll(context.Background(), f.maps)
	c := testSocket()
	f.s.changes().subscribe(c)
	params, err := jsonv.Parse([]byte(`{"action":"task_done","serverId":"` + agendaServer + `","itemId":"t1"}`))
	if err != nil {
		t.Fatal(err)
	}
	who := audit.Who{Identity: "me", Device: "phone", Scope: config.ScopeFull}
	if _, rerr, _ := f.s.serveAgenda(context.Background(), who, "_acpcode/productivity/act", params); rerr != nil {
		t.Fatal(rerr.Message)
	}
	waitFor(t, func() bool { return len(c.out) > 0 }, "the notice of the done task")
	if got := drain(c)[0]; !strings.Contains(got, `"what":"items"`) {
		t.Fatalf("got %s", got)
	}
}
