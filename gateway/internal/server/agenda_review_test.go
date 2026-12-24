package server

// Review cases for the productivity views and act: slow and broken servers, the app's own requests,
// and rules that change while a server is answering.

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/mapping"
	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/store"
)

var owner = audit.Who{Identity: "owner"}

// hookUp runs hooks around the fake upstream: onTools before the list, onCall before the call.
type hookUp struct {
	mu      sync.Mutex
	up      *agendaUp
	onTools func()
	onCall  func()
}

func (h *hookUp) Tools(ctx context.Context) ([]mcpclient.Tool, error) {
	if h.onTools != nil {
		h.onTools()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.up.Tools(ctx)
}

func (h *hookUp) Call(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	if h.onCall != nil {
		h.onCall()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.up.Call(ctx, name, args)
}

func (f *agendaFixture) hook(h *hookUp) {
	f.s.agenda.resolve = func(context.Context, string) (proposalUpstream, bool) { return h, true }
}

// within fails the test when fn does not return in d.
func within(t *testing.T, d time.Duration, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("still blocked after %s", d)
	}
}

func TestViewDoesNotWaitForASlowServerWhenItHasData(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("list_events"), tool("list_tasks")}, readRules, &m)
	f.seedCache(t)
	f.now = f.now.Add(time.Hour) // stale
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	f.hook(&hookUp{up: up, onTools: func() { <-release }})
	within(t, time.Second, func() {
		if _, rerr := f.s.agendaToday(context.Background()); rerr != nil {
			t.Errorf("today: %+v", rerr)
		}
	})
}

func TestViewWaitsOnlyBrieflyWhenThereIsNoData(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("list_events")}, readRules, &m)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	f.hook(&hookUp{up: up, onTools: func() { <-release }})
	within(t, 4*time.Second, func() {
		if _, rerr := f.s.agendaToday(context.Background()); rerr != nil {
			t.Errorf("today: %+v", rerr)
		}
	})
}

// The app sends task_done with no clientId (the contract has none for it).
func TestActTaskDoneNeedsNoClientID(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("complete_task")}, map[string][2]string{"complete_task": {"runs", "change"}}, &m)
	f.seedCache(t)
	p := `{"action":"task_done","serverId":"` + agendaServer + `","itemId":"t1"}`
	for i := range 2 {
		if _, rerr := f.s.agendaAct(context.Background(), owner, actParams(t, p)); rerr != nil {
			t.Fatalf("act %d: %+v", i, rerr)
		}
	}
	if len(up.calls) != 1 {
		t.Fatalf("calls = %v; a task already done is not completed again", up.calls)
	}
	rows, _ := f.st.ListItems(context.Background(), "task")
	if len(rows) != 1 || !strings.Contains(rows[0].Data, `"Done":true`) {
		t.Fatalf("cache = %+v; the completed task must read done", rows)
	}
}

func TestActToolErrorIsNotSuccess(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"runs", "change"}}, &m)
	up.results["create_task"] = json.RawMessage(`{"isError":true,"content":[{"type":"text","text":"sk-LEAK"}]}`)
	p := actParams(t, `{"action":"task_add","title":"Buy milk","clientId":"`+clientA+`"}`)
	for range 2 {
		_, rerr := f.s.agendaAct(context.Background(), owner, p)
		if rerr == nil || actErr(rerr) != "tool_error" || strings.Contains(rerr.Message, "sk-LEAK") {
			t.Fatalf("tool error = %+v; want reason tool_error", rerr)
		}
	}
	if len(up.calls) != 1 || strings.Contains(f.buf.String(), "sk-LEAK") {
		t.Fatalf("calls = %v, audit = %s", up.calls, f.buf.String())
	}
}

func TestActAddResultHasAnEmptyID(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"runs", "change"}}, &m)
	res, rerr := f.s.agendaAct(context.Background(), owner, actParams(t, `{"action":"task_add","title":"Buy milk","clientId":"`+clientA+`"}`))
	raw, _ := json.Marshal(res)
	if rerr != nil || !strings.Contains(string(raw), `"id":""`) || !strings.Contains(string(raw), `"serverId":"`+agendaServer+`"`) {
		t.Fatalf("res = %s, %+v", raw, rerr)
	}
}

func TestActConcurrentSameClientIDIsOneCall(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"runs", "change"}}, &m)
	f.hook(&hookUp{up: up, onCall: func() { time.Sleep(50 * time.Millisecond) }})
	p := actParams(t, `{"action":"task_add","title":"Buy milk","clientId":"`+clientA+`"}`)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, rerr := f.s.agendaAct(context.Background(), owner, p); rerr != nil {
				t.Errorf("act: %+v", rerr)
			}
		}()
	}
	wg.Wait()
	if len(up.calls) != 1 {
		t.Fatalf("calls = %v", up.calls)
	}
}

func TestActRuleTurnedOffWhileTheServerListsIsRefused(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"runs", "change"}}, &m)
	f.hook(&hookUp{up: up, onTools: func() {
		ctx := context.Background()
		rev, _ := f.st.SourceRevision(ctx, agendaServer)
		if _, err := f.st.SetToolRules(ctx, agendaServer, rev, []store.RuleChange{{Name: "create_task", Rule: "off", Class: "change"}}, "2026-12-24T09:00:01Z", "test"); err != nil {
			t.Error(err)
		}
	}})
	_, rerr := f.s.agendaAct(context.Background(), owner, actParams(t, `{"action":"task_add","title":"Buy milk","clientId":"`+clientA+`"}`))
	if rerr == nil || actErr(rerr) != "rule_off" || len(up.calls) != 0 {
		t.Fatalf("rerr = %+v, calls = %v; want rule_off and no call", rerr, up.calls)
	}
}

// canAddTask is true when any server may add, so the add must go to such a server.
func TestActAddPicksAServerThatMayAdd(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	first := f.serve(agendaServer, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"off", "change"}}, &m)
	second := f.serve(agendaOther, []mcpclient.Tool{tool("create_task")}, map[string][2]string{"create_task": {"runs", "change"}}, &m)
	_, rerr := f.s.agendaAct(context.Background(), owner, actParams(t, `{"action":"task_add","title":"Buy milk","clientId":"`+clientA+`"}`))
	if rerr != nil || len(first.calls) != 0 || len(second.calls) != 1 {
		t.Fatalf("rerr = %+v, calls = %v / %v", rerr, first.calls, second.calls)
	}
}

func TestViewsHideRecordsOfAMappingThatIsGone(t *testing.T) {
	f := newAgendaFixture(t)
	f.seedCache(t)
	res, rerr := f.s.agendaTasks(context.Background(), nil)
	raw, _ := json.Marshal(res)
	if rerr != nil || strings.Contains(string(raw), "Renew passport") {
		t.Fatalf("tasks = %s, %+v; a server with no mapping has no records", raw, rerr)
	}
}

func TestRefreshAlwaysSaysWhen(t *testing.T) {
	f := newAgendaFixture(t)
	res, rerr := f.s.agendaRefreshNow(context.Background())
	raw, _ := json.Marshal(res)
	if rerr != nil || !strings.Contains(string(raw), `"checkedAt":"2026-12-24T09:00:00Z"`) || !strings.Contains(string(raw), `"sources":[]`) {
		t.Fatalf("refresh = %s, %+v", raw, rerr)
	}
}

// A socket that closes must not turn into a failed source.
func TestRefreshIsNotCancelledWithTheRequest(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("list_events")}, readRules, &m)
	up.results["list_events"] = json.RawMessage(eventsResult)
	var seen error
	f.s.agenda.resolve = func(context.Context, string) (proposalUpstream, bool) { return &ctxUp{up, &seen}, true }
	ctx, cancel := context.WithCancel(context.Background())
	f.s.agenda.mappings = func(context.Context) (map[string]mapping.Mapping, error) { cancel(); return f.maps, nil }
	_, _ = f.s.agendaRefreshNow(ctx)
	if seen != nil {
		t.Fatalf("the upstream saw a cancelled context: %v", seen)
	}
}

type ctxUp struct {
	up   *agendaUp
	seen *error
}

func (c *ctxUp) Tools(ctx context.Context) ([]mcpclient.Tool, error) {
	*c.seen = ctx.Err()
	return c.up.Tools(ctx)
}

func (c *ctxUp) Call(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	return c.up.Call(ctx, name, args)
}

func TestStopWaitsForReadsAndRefusesMore(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("list_events"), tool("create_task")},
		map[string][2]string{"list_events": {"runs", "read"}, "create_task": {"runs", "change"}}, &m)
	f.seedCache(t)
	release, entered := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f.hook(&hookUp{up: up, onTools: func() { once.Do(func() { close(entered) }); <-release }})
	f.s.agenda.ensureFresh(context.Background(), f.maps)
	<-entered
	stopped := make(chan struct{})
	go func() { f.s.agenda.stop(); close(stopped) }()
	select {
	case <-stopped:
		t.Fatal("stop returned with a read in progress")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	within(t, time.Second, func() { <-stopped })
	calls := len(up.calls)
	f.s.agenda.refreshAll(context.Background(), f.maps)
	_, rerr := f.s.agendaAct(context.Background(), owner, actParams(t, `{"action":"task_add","title":"x","clientId":"`+clientA+`"}`))
	if rerr == nil || len(up.calls) != calls {
		t.Fatalf("after stop: rerr = %+v, calls = %v", rerr, up.calls)
	}
}
