package server

// The review of the own task list and the agenda sources (simplify-build-plan section 6, D-180): who
// sees the own tools, that a run's stored add can be approved, that a library server called "gateway"
// from before the name was reserved neither mixes with the own list nor hides every tool, and the
// smaller faults of act and refresh.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/mapping"
	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/proxy"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/toolrules"
	"acpcode/gateway/internal/upstream"
)

// ownFixture is a gateway with the own tools in its catalogue, one library server answered by a fake
// MCP server, and a running proxy.
type ownFixture struct {
	t    *testing.T
	s    *Server
	w    *workspaceMCP
	db   *store.Store
	url  string
	log  *bytes.Buffer
	id   string // the library server
	fake *fakeMCP
}

// fakeMCP answers tools/list and tools/call for the tools it holds.
type fakeMCP struct {
	mu     sync.Mutex
	tools  []mcpclient.Tool
	called []string
	onCall func(name string)
	srv    *httptest.Server
}

func newFakeMCP(t *testing.T, tools ...mcpclient.Tool) *fakeMCP {
	f := &fakeMCP{tools: tools}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&msg)
		if msg.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch msg.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "serverInfo": map[string]string{"name": "f", "version": "1"}}
		case "tools/list":
			var list []any
			for _, tool := range f.tools {
				list = append(list, map[string]any{"name": tool.Name, "description": tool.Description, "inputSchema": tool.InputSchema})
			}
			result = map[string]any{"tools": list}
		case "tools/call":
			f.mu.Lock()
			f.called = append(f.called, msg.Params.Name)
			hook := f.onCall
			f.mu.Unlock()
			if hook != nil {
				hook(msg.Params.Name)
			}
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": `{"tasks":[{"id":"1","title":"From the server"}]}`}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func newOwnFixture(t *testing.T, serverName string) *ownFixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	fake := newFakeMCP(t, sendToolDef)
	entry, err := mcpservers.Open(dir).Put(mcpservers.Input{Name: "mail", Transport: "http", URL: fake.srv.URL + "/mcp"})
	if err != nil {
		t.Fatal(err)
	}
	if serverName != "mail" {
		// A server added before the name was reserved: the file holds it, and put would refuse it now.
		path := filepath.Join(dir, "mcp-servers.json")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, bytes.Replace(data, []byte(`"mail"`), []byte(`"`+serverName+`"`), 1), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	inputs, err := upstream.ToolInputs([]mcpclient.Tool{sendToolDef})
	if err != nil {
		t.Fatal(err)
	}
	now := actStamp(time.Now())
	if _, err := db.UpsertTools(ctx, entry.ID, inputs, now, "t"); err != nil {
		t.Fatal(err)
	}
	reviewed := store.RuleChange{Name: "send_mail", Rule: "asks", Class: "send", ReviewedHash: inputs[0].SchemaHash}
	if _, err := db.SetToolRules(ctx, entry.ID, 0, []store.RuleChange{reviewed}, now, "t"); err != nil {
		t.Fatal(err)
	}
	log := &bytes.Buffer{}
	s := &Server{cfg: &config.Config{StateDir: dir, Productivity: &config.Productivity{Timezone: "UTC"}}, store: db, audit: audit.New(log), rand: rand.Reader}
	if err := s.ensureOwnTools(ctx); err != nil {
		t.Fatal(err)
	}
	w := &workspaceMCP{s: s, keys: map[string]string{}, owners: map[string]*projectAgent{}, slots: map[string]*upstreamSlot{}, heldSession: map[string]heldRef{}}
	w.proxy = proxy.New(storeCatalogue{st: db}, proxy.Options{Gate: heldGate{w: w}, Queue: runQueue{s: s}})
	url, err := w.proxy.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.wsMCP = w
	t.Cleanup(s.closeWorkspaceMCP)
	return &ownFixture{t: t, s: s, w: w, db: db, url: url, log: log, id: entry.ID, fake: fake}
}

// post sends one request to the proxy with a session's token and returns the answer's body.
func (f *ownFixture) post(token, body string) string {
	f.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, f.url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return string(out)
}

func (f *ownFixture) listed(token string) []string {
	f.t.Helper()
	var out struct {
		Result struct {
			Tools []struct{ Name string } `json:"tools"`
		} `json:"result"`
	}
	body := f.post(token, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		f.t.Fatalf("tools/list answered %s", body)
	}
	names := []string{}
	for _, tool := range out.Result.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	return names
}

// run mints a routine run's token, as routine_runs.go does, for a routine that uses the library server.
func (f *ownFixture) run() string {
	f.t.Helper()
	now := actStamp(time.Now())
	if err := f.db.PutRoutine(context.Background(), store.Routine{ID: "rt1", Name: "r", Schedule: `{}`, ServerIDs: []string{f.id}, Created: now, Updated: now}); err != nil {
		f.t.Fatal(err)
	}
	f.s.runs.set("run-key", runContext{RunID: "run1", RoutineID: "rt1", ExpiryHours: 1, MaxActions: 5})
	return f.w.mintRun(nil, "run-key", []string{f.id}, toolrules.ModeRun, nil, 5, &runReads{})
}

// A run queues gateway_task_add as a proposal, and the owner's approval runs it, once (section 6). The
// own list is not one of the routine's servers, so the routine's list cannot be what allows it.
func TestARunsQueuedTaskAddCanBeApprovedAndRunsOnce(t *testing.T) {
	f := newOwnFixture(t, "mail")
	ctx := context.Background()
	body := f.post(f.run(), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gateway_task_add","arguments":{"title":"Call the bank"}}}`)
	if !strings.Contains(body, "stored for the owner's approval") {
		t.Fatalf("the agent was told %s", body)
	}
	list, err := f.db.ListProposals(ctx, "", "run1")
	if err != nil || len(list) != 1 {
		t.Fatalf("proposals = %+v %v", list, err)
	}
	p := list[0]
	exec := f.s.proposalExecutor(audit.Who{Identity: "owner", Device: "phone", Scope: config.ScopeFull})
	out := exec.approve(ctx, []approveItem{{id: p.ID, hash: p.ArgsHash}})
	if len(out) != 1 || out[0].State != "executed" {
		t.Fatalf("approve = %+v; want executed", out)
	}
	again := exec.approve(ctx, []approveItem{{id: p.ID, hash: p.ArgsHash}})
	if again[0].Reason == "" {
		t.Fatalf("a second approval ran: %+v", again)
	}
	tasks, err := f.db.OwnTasks(ctx)
	if err != nil || len(tasks) != 1 || tasks[0].Title != "Call the bank" {
		t.Fatalf("tasks = %+v %v", tasks, err)
	}
}

// The own tools are the workspace's: a coding session with a gateway server does not get them.
func TestACodingSessionGetsNoOwnTools(t *testing.T) {
	f := newOwnFixture(t, "mail")
	token, kept := f.w.mintSession(nil, "code-key", []string{f.id})
	if len(kept) != 1 {
		t.Fatalf("kept = %v", kept)
	}
	want := []string{toolrules.ListedName("mail", "send_mail")}
	if got := f.listed(token); !slices.Equal(got, want) {
		t.Fatalf("a coding session lists %v; want %v", got, want)
	}
	workspace, _ := f.w.mint(nil, "ws-key", []string{f.id})
	for _, name := range []string{"gateway_tasks_list", "gateway_task_add", want[0]} {
		if got := f.listed(workspace); !slices.Contains(got, name) {
			t.Fatalf("a workspace session lists %v; %s is missing", got, name)
		}
	}
	planning, _ := f.w.mintAskWrites(nil, "plan-key", []string{f.id})
	if got := f.listed(planning); !slices.Contains(got, "gateway_task_add") {
		t.Fatalf("a planning session lists %v", got)
	}
}

// A library server called "gateway" from before the name was reserved: its tools and the own list are
// both there under different names, and the overlay allows the same names the proxy lists.
func TestAnOldServerCalledGatewayDoesNotClashWithTheOwnList(t *testing.T) {
	f := newOwnFixture(t, ownServerID)
	token, kept := f.w.mint(nil, "ws-key", []string{f.id})
	if len(kept) != 1 {
		t.Fatalf("kept = %v", kept)
	}
	got := f.listed(token)
	if len(got) != 3 || !slices.Contains(got, "gateway_task_add") || !slices.Contains(got, "gateway_tasks_list") {
		t.Fatalf("listed = %v; want the two own tools and the server's one", got)
	}
	if slices.Contains(got, toolrules.ListedName(ownServerID, "send_mail")) {
		t.Fatalf("the server's tool is listed as if it were the gateway's own: %v", got)
	}
	names, err := f.s.workspaceProxyNames()
	if err != nil {
		t.Fatal(err)
	}
	for _, listed := range got {
		if !slices.Contains(names, "mcp__gw_"+listed) {
			t.Fatalf("the overlay allows %v, which misses %s", names, listed)
		}
	}
	// A coding session has no own list, so the server keeps its name there.
	code, _ := f.w.mintSession(nil, "code-key", []string{f.id})
	if got := f.listed(code); !slices.Equal(got, []string{toolrules.ListedName(ownServerID, "send_mail")}) {
		t.Fatalf("a coding session lists %v", got)
	}
}

// A run records what its reads return for its notes. The own list has no mapping, which is no fault.
func TestARunDoesNotAuditAStoreErrorForTheOwnList(t *testing.T) {
	f := newOwnFixture(t, "mail")
	f.run()
	if strings.Contains(f.log.String(), "run_note_mapping") {
		t.Fatalf("audit = %s", f.log.String())
	}
}

// Nothing can change the own tools' choice, so a later version of the gateway that words them
// differently must not leave them unreviewed for ever.
func TestOwnToolsAreReviewedAgainWhenTheirDefinitionChanges(t *testing.T) {
	f := newOwnFixture(t, "mail")
	ctx := context.Background()
	old := ownToolDefs()
	for i := range old {
		old[i].Description = "An older wording."
	}
	inputs, err := upstream.ToolInputs(old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.UpsertTools(ctx, ownServerID, inputs, actStamp(time.Now()), "gateway"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.ensureOwnTools(ctx); err != nil {
		t.Fatal(err)
	}
	list, err := f.db.ListTools(ctx, ownServerID)
	if err != nil {
		t.Fatal(err)
	}
	for name, rule := range map[string]string{ownTasksList: "runs", ownTaskAdd: "asks"} {
		row := findTool(list, name)
		if row == nil || !storeUsable(row, rule) || !row.Reversible {
			t.Fatalf("%s = %+v; want reviewed and %s", name, row, rule)
		}
	}
}

// A source is checked again when the answer has arrived: a tool set off while the server was
// answering is not stored.
func TestASourceWhoseToolIsSetOffDuringTheCheckIsRefused(t *testing.T) {
	f := newOwnFixture(t, "mail")
	ctx := context.Background()
	inputs, err := upstream.ToolInputs([]mcpclient.Tool{sendToolDef})
	if err != nil {
		t.Fatal(err)
	}
	set := func(rule, class string) {
		rev, err := f.db.SourceRevision(ctx, f.id)
		if err != nil {
			t.Error(err)
		}
		reversible := true
		change := store.RuleChange{Name: "send_mail", Rule: rule, Class: class, ReviewedHash: inputs[0].SchemaHash, Reversible: &reversible}
		if _, err := f.db.SetToolRules(ctx, f.id, rev, []store.RuleChange{change}, actStamp(time.Now()), "t"); err != nil {
			t.Error(err)
		}
	}
	m := mapping.Mapping{Tasks: &mapping.Read{Tool: "send_mail", List: "tasks", Fields: map[string]string{"id": "id", "title": "title"}}}
	set("runs", "read")
	if rerr := f.s.checkSourceAgainstLive(ctx, f.id, "tasks", m); rerr != nil {
		t.Fatalf("a tool that reads was refused: %+v", rerr)
	}
	f.fake.onCall = func(string) { set("off", "read") }
	rerr := f.s.checkSourceAgainstLive(ctx, f.id, "tasks", m)
	if rerr == nil || actErr(rerr) != "rule_off" {
		t.Fatalf("a tool set off during the check = %+v; want rule_off", rerr)
	}
}

// Changes of the sources that arrive at once (two sockets) end as if they had arrived one by one:
// two uses of one server both stay, and of two servers chosen for one kind exactly one stays.
func TestSourceChangesAtOnceEndAsIfOneByOne(t *testing.T) {
	f := newOwnFixture(t, "mail")
	ctx := context.Background()
	other, err := mcpservers.Open(f.s.cfg.StateDir).Put(mcpservers.Input{Name: "work", Transport: "http", URL: f.fake.srv.URL + "/mcp"})
	if err != nil {
		t.Fatal(err)
	}
	m := agendaMapping()
	dir := mapping.Dir(f.s.cfg.StateDir)
	atOnce := func(changes ...func() *rpcError) {
		var wg sync.WaitGroup
		for _, change := range changes {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if rerr := change(); rerr != nil {
					t.Error(rerr.Message)
				}
			}()
		}
		wg.Wait()
	}
	use := func(id, kind string) func() *rpcError {
		return func() *rpcError {
			_, rerr := f.s.useSource(ctx, id, kind, m)
			return rerr
		}
	}
	for i := range 50 {
		atOnce(use(f.id, "events"), use(f.id, "tasks"))
		got, found, err := mapping.Load(dir, f.id)
		if err != nil || !found || got.Events == nil || got.Tasks == nil {
			t.Fatalf("round %d: two uses of one server: found=%v %+v %v", i, found, got, err)
		}
		atOnce(use(f.id, "tasks"), use(other.ID, "tasks"))
		maps, err := f.s.agendaMappings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		used := 0
		for _, mm := range maps {
			if mm.Tasks != nil {
				used++
			}
		}
		if used != 1 {
			t.Fatalf("round %d: %d servers are used for tasks after two choices; want 1", i, used)
		}
		atOnce(func() *rpcError { return f.s.stopSource(ctx, f.id, "events") },
			func() *rpcError { return f.s.stopSource(ctx, f.id, "tasks") })
		if got, found, _ := mapping.Load(dir, f.id); found {
			t.Fatalf("round %d: two stops left %+v", i, got)
		}
		if rerr := f.s.stopSource(ctx, other.ID, "tasks"); rerr != nil {
			t.Fatal(rerr.Message)
		}
	}
}

// An undo that arrives while a finish of the same item runs is its own request, not the finish's answer.
func TestAnUndoDoesNotTakeTheAnswerOfAFinishInFlight(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	up := f.serve(agendaServer, []mcpclient.Tool{tool("list_events"), tool("complete_task")},
		map[string][2]string{"complete_task": {"runs", "change"}}, &m)
	f.seedCache(t)
	entered, release := make(chan struct{}), make(chan struct{})
	f.s.agenda.resolve = func(context.Context, string) (proposalUpstream, bool) {
		return blockingUp{agendaUp: up, entered: entered, release: release}, true
	}
	who := audit.Who{Identity: "owner"}
	params := func(action string) string {
		return `{"action":"` + action + `","serverId":"` + agendaServer + `","itemId":"t1"}`
	}
	first := make(chan *rpcError, 1)
	go func() {
		_, rerr := f.s.agendaAct(context.Background(), who, actParams(t, params("task_done")))
		first <- rerr
	}()
	<-entered
	second := make(chan *rpcError, 1)
	go func() {
		_, rerr := f.s.agendaAct(context.Background(), who, actParams(t, params("task_undo")))
		second <- rerr
	}()
	select {
	case rerr := <-second:
		if rerr == nil || rerr.Code != rpcInvalidParams {
			t.Errorf("undo of a server's task = %+v; want invalid params", rerr)
		}
	case <-time.After(2 * time.Second):
		t.Error("the undo waited for the finish and would take its answer")
	}
	close(release)
	<-first
}

// blockingUp holds tools/call until it is released.
type blockingUp struct {
	*agendaUp
	entered, release chan struct{}
}

func (b blockingUp) Call(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	close(b.entered)
	<-b.release
	return b.agendaUp.Call(ctx, name, args)
}

// canAddTask says what a tap would get: a server used for tasks whose add is off refuses it.
func TestCanAddTaskIsFalseWhenTheUsedServersAddIsOff(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	f.serve(agendaServer, []mcpclient.Tool{tool("list_events"), tool("list_tasks"), tool("create_task")},
		map[string][2]string{"create_task": {"off", "change"}}, &m)
	res, rerr, _ := f.s.serveAgenda(context.Background(), audit.Who{Identity: "owner", Scope: config.ScopeFull}, "_acpcode/productivity/tasks", actParams(t, `{}`))
	if rerr != nil {
		t.Fatal(rerr.Message)
	}
	out, _ := json.Marshal(res)
	if !strings.Contains(string(out), `"canAddTask":false`) {
		t.Fatalf("tasks = %s; an add would be refused, so canAddTask is false", out)
	}
	_, rerr = f.s.agendaAct(context.Background(), audit.Who{Identity: "owner"}, actParams(t, `{"action":"task_add","title":"x","clientId":"`+clientA+`"}`))
	if actErr(rerr) != "rule_off" {
		t.Fatalf("add = %+v", rerr)
	}
}

// A read that is already running with the old mapping does not stand in for the read a new use asked for.
func TestARefreshWithANewMappingIsNotSwallowedByTheOneInFlight(t *testing.T) {
	f := newAgendaFixture(t)
	m := agendaMapping()
	m.Events = nil
	up := f.serve(agendaServer, []mcpclient.Tool{tool("list_tasks"), tool("search_tasks")},
		map[string][2]string{"list_tasks": {"runs", "read"}, "search_tasks": {"runs", "read"}}, &m)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f.s.agenda.resolve = func(context.Context, string) (proposalUpstream, bool) {
		return holdFirst{agendaUp: up, once: &once, entered: entered, release: release}, true
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); f.s.agenda.run(context.Background(), agendaServer, m) }()
	<-entered
	next := m
	read := *m.Tasks
	read.Tool = "search_tasks"
	next.Tasks = &read
	f.maps[agendaServer] = next
	started := make(chan struct{})
	go func() { defer wg.Done(); close(started); f.s.agenda.run(context.Background(), agendaServer, next) }()
	<-started
	time.Sleep(50 * time.Millisecond) // let it find the first read in flight
	close(release)
	wg.Wait()
	if !slices.Contains(up.calls, "search_tasks") {
		t.Fatalf("calls = %v; the new mapping's tool was never read", up.calls)
	}
}

// holdFirst holds the first tools/call until it is released.
type holdFirst struct {
	*agendaUp
	once             *sync.Once
	entered, release chan struct{}
}

func (h holdFirst) Call(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	h.once.Do(func() {
		close(h.entered)
		<-h.release
	})
	return h.agendaUp.Call(ctx, name, args)
}

// A title on the own list shows as a server's title does: no character that reorders or breaks the line.
func TestAnOwnTitleIsShownAsPlainText(t *testing.T) {
	got := ownAgenda(store.OwnTask{ID: "1", Title: "Pay \u202eeciovni\u2028now"}, time.UTC)
	if strings.ContainsAny(got.Title, "\u202e\u2028") {
		t.Fatalf("title = %q", got.Title)
	}
}

// "Plan it" is offered for a task of the own list too (Upcoming's "worth planning"), so it must find it.
func TestPlanningFindsATaskOfTheOwnList(t *testing.T) {
	f := newOwnFixture(t, "mail")
	ctx := context.Background()
	at := actStamp(time.Now())
	if err := f.db.AddOwnTask(ctx, store.OwnTask{ID: "own1", Title: "Book the dentist", Due: "2026-12-30", Created: at, Updated: at}); err != nil {
		t.Fatal(err)
	}
	prompt, rerr := f.s.planPrompt(ctx, parseJSON(t, `{"serverId":"gateway","itemId":"own1"}`))
	if rerr != nil {
		t.Fatalf("plan = %+v", rerr)
	}
	if !strings.Contains(prompt, `Task title: "Book the dentist"`) || !strings.Contains(prompt, "due 2026-12-30") {
		t.Fatalf("prompt = %s", prompt)
	}
	if _, rerr := f.s.planPrompt(ctx, parseJSON(t, `{"serverId":"gateway","itemId":"nothing"}`)); rerr == nil || rerr.Code != rpcInvalidParams {
		t.Fatalf("an unknown own task = %+v", rerr)
	}
}

// A due date is a day. Where the clock skips midnight, the day must not become the day before.
func TestAnOwnDueDateStaysItsDayWhereMidnightIsSkipped(t *testing.T) {
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	got := ownAgenda(store.OwnTask{ID: "1", Title: "x", Due: "2026-09-06"}, loc)
	if got.Due == nil || got.Due.Format("2006-01-02") != "2026-09-06" {
		t.Fatalf("due = %v", got.Due)
	}
}
