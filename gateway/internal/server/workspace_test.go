package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/store"
)

// workspaceEnv is a host-runner server with one root, the productivity config (runners assistant and
// assistant-shell, both omp; runner "default" is Bob's), and the workspace created at start.
type workspaceEnv struct {
	s    *Server
	db   *store.Store
	root string
	ws   string // the workspace folder, real path
	id   string // the workspace project id
}

func newWorkspaceEnv(t *testing.T) *workspaceEnv {
	t.Helper()
	s, db, root, _ := folderTestServer(t)
	ws := filepath.Join(root, "assistant")
	if err := os.Mkdir(ws, 0o700); err != nil {
		t.Fatal(err)
	}
	ws, err := filepath.EvalSymlinks(ws)
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.Runner = config.Runner{Kind: "srt", AllowLocalBinding: true}
	s.cfg.Runners = []config.AgentRunner{
		{ID: "default", Name: "Bob", Command: []string{"/bin/false"}},
		{ID: "assistant", Name: "Assistant", Command: []string{"omp", "acp"}},
		{ID: "assistant-shell", Name: "Assistant shell", Command: []string{"omp", "acp"}},
	}
	s.cfg.DefaultRunner = "default"
	s.cfg.Productivity = &config.Productivity{Workspace: ws, Runner: "assistant", ShellRunner: "assistant-shell", ProxyPort: 8790}
	s.audit = audit.New(&strings.Builder{})
	if err := s.ensureWorkspace(context.Background()); err != nil {
		t.Fatal(err)
	}
	p, err := db.WorkspaceProject(context.Background())
	if err != nil || p == nil {
		t.Fatalf("workspace not created: %v", err)
	}
	return &workspaceEnv{s: s, db: db, root: root, ws: ws, id: p.ID}
}

func TestWorkspaceCreatedOnce(t *testing.T) {
	e := newWorkspaceEnv(t)
	if err := e.s.ensureWorkspace(context.Background()); err != nil {
		t.Fatalf("second start: %v", err)
	}
	ps, err := e.db.Projects(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 {
		t.Fatalf("want one project after two starts, got %d", len(ps))
	}
	p := ps[0]
	if p.Kind != store.KindProductivity || p.Path != e.ws || p.Runner != "assistant" {
		t.Fatalf("workspace stored as kind=%q path=%q runner=%q", p.Kind, p.Path, p.Runner)
	}
}

func TestWorkspaceMovedPathRefusesStart(t *testing.T) {
	e := newWorkspaceEnv(t)
	other := filepath.Join(e.root, "other")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	e.s.cfg.Productivity.Workspace = other
	if err := e.s.ensureWorkspace(context.Background()); err == nil {
		t.Fatal("a configured workspace with another path must refuse to start")
	}
}

func TestStoredWorkspaceWithoutConfigStartsNoAgent(t *testing.T) {
	e := newWorkspaceEnv(t)
	e.s.cfg.Productivity = nil
	if rerr := e.s.workspaceStartRefusal(context.Background(), e.id, "assistant"); rerr == nil {
		t.Fatal("a stored workspace with the block removed must start no agent")
	}
	if rerr := e.s.workspaceStartRefusal(context.Background(), e.id, "default"); rerr == nil {
		t.Fatal("a stored workspace must refuse Bob's runner")
	}
}

func TestWorkspaceRunnersOnly(t *testing.T) {
	e := newWorkspaceEnv(t)
	ctx := context.Background()
	for _, r := range []string{"default", "missing", ""} {
		if rerr := e.s.workspaceStartRefusal(ctx, e.id, r); rerr == nil {
			t.Errorf("runner %q must be refused in the workspace", r)
		}
	}
	for _, r := range []string{"assistant", "assistant-shell"} {
		if rerr := e.s.workspaceStartRefusal(ctx, e.id, r); rerr != nil {
			t.Errorf("runner %q must be allowed in the workspace: %v", r, rerr)
		}
	}
	// A code project never gets the workspace rule.
	if rerr := e.s.workspaceStartRefusal(ctx, "not-a-project", "default"); rerr != nil {
		t.Errorf("a non-workspace project is not refused here: %v", rerr)
	}
}

func TestWorkspaceGate(t *testing.T) {
	e := newWorkspaceEnv(t)
	ctx := context.Background()
	full := audit.Who{Identity: "owner", Scope: config.ScopeFull}
	intent := audit.Who{Identity: "owner", Scope: config.ScopeIntent}
	empty := func() *jsonv.Value { return jsonv.Obj() }
	withMCP := func(raw string) *jsonv.Value { return wsJSON(t, `{"mcpServers":`+raw+`}`) }
	meta := func(raw string) *jsonv.Value { return wsJSON(t, `{"_meta":{"acpcode/autoApprove":`+raw+`}}`) }

	cases := []struct {
		name   string
		who    audit.Who
		runner string
		method string
		params *jsonv.Value
		refuse bool
	}{
		{"intent token refused", intent, "", "session/new", empty(), true},
		{"connector token refused", audit.Who{Scope: config.ScopeConnector}, "", "session/prompt", empty(), true},
		{"Bob runner refused", full, "default", "session/new", empty(), true},
		// The phone's list is removed before routing and only counted (D-178), so the gate never sees it.
		{"phone MCP entry ignored", full, "", "session/new", withMCP(`[{"name":"x","command":"y","args":[],"env":[]}]`), false},
		{"empty MCP list allowed", full, "", "session/new", withMCP(`[]`), false},
		{"auto-approve true refused", full, "", "session/new", meta(`true`), true},
		{"auto-approve false refused", full, "", "session/new", meta(`false`), true},
		{"auto-approve null is inherit", full, "", "session/new", meta(`null`), false},
		{"omp runner allowed", full, "assistant", "session/new", empty(), false},
		{"shell runner allowed", full, "assistant-shell", "session/prompt", empty(), false},
	}
	for _, c := range cases {
		a := e.s.agentFor(e.id, c.runner)
		rerr := e.s.workspaceGate(ctx, c.who, a, c.method, c.params)
		if (rerr != nil) != c.refuse {
			t.Errorf("%s: refused=%v, want %v (%v)", c.name, rerr != nil, c.refuse, rerr)
		}
	}
}

func TestWorkspaceAutoApproveNever(t *testing.T) {
	e := newWorkspaceEnv(t)
	ctx := context.Background()
	if err := e.db.RecordSession(ctx, "ws-session", e.id); err != nil {
		t.Fatal(err)
	}
	on := true
	if err := e.db.SetSessionAutoApprove(ctx, "ws-session", &on); err != nil {
		t.Fatal(err)
	}
	if e.s.autoApproves(ctx, e.id, "ws-session") {
		t.Fatal("a stored session setting must not make the workspace auto-approve")
	}
	if _, err := e.db.SetAutoApprove(ctx, e.id, true); err != nil {
		t.Fatal(err)
	}
	if e.s.autoApproves(ctx, e.id, "") {
		t.Fatal("a workspace must never auto-approve, even with the stored switch on")
	}
	if _, rerr := e.s.setAutoApprove(ctx, audit.Who{Scope: config.ScopeFull}, wsJSON(t, `{"projectId":"`+e.id+`","enabled":false}`)); rerr == nil {
		t.Fatal("setAutoApprove must refuse the workspace")
	}
}

func TestWorkspaceOverlapRefused(t *testing.T) {
	e := newWorkspaceEnv(t)
	ctx := context.Background()
	inside := filepath.Join(e.ws, "sub")
	if err := os.Mkdir(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"nested": inside, "containing": e.root} {
		body, _ := json.Marshal(map[string]any{"name": "P " + name, "path": path})
		params, err := jsonv.Parse(body)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, rerr := e.s.createProject(ctx, params); rerr == nil {
			t.Errorf("%s project must be refused", name)
		}
	}
}

func TestWorkspaceWorktreeRefused(t *testing.T) {
	e := newWorkspaceEnv(t)
	_, rerr := callWorktree(t, e.s, `{"projectId":"`+e.id+`"}`)
	if rerr == nil {
		t.Fatal("a worktree of the workspace must be refused")
	}
}

func TestWorkspaceHiddenFromConnector(t *testing.T) {
	e := newWorkspaceEnv(t)
	b := &connectorBridge{s: e.s}
	ps, err := b.Projects(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.ID == e.id {
			t.Fatal("the connector must not list the workspace")
		}
	}
}

func TestWorkspaceProjectsListKind(t *testing.T) {
	e := newWorkspaceEnv(t)
	result, rerr := e.s.handleExtension(context.Background(), audit.Who{Scope: config.ScopeFull}, "_acpcode/projects/list", nil)
	if rerr != nil {
		t.Fatal(rerr)
	}
	raw, _ := json.Marshal(result)
	if !strings.Contains(string(raw), `"kind":"productivity"`) {
		t.Fatalf("projects/list must return the workspace kind: %s", raw)
	}
	if code, _ := json.Marshal(toProjectJSON(store.Project{ID: "x"})); strings.Contains(string(code), `"kind"`) {
		t.Fatalf("a code project carries no kind: %s", code)
	}
}

// FR-53: with the proxy on, a workspace session/new gets the gateway entry and nothing else.
func TestWorkspaceMCPResolutionIsProxyOnly(t *testing.T) {
	e := newWorkspaceEnv(t)
	startTestProxy(t, e)
	a := e.s.agentFor(e.id, "")
	a.mu.Lock()
	params := jsonv.Obj()
	params.Set("mcpServers", wsJSON(t, `[]`))
	ids, record := e.s.mcpForRequest(a, "session/new", "", params)
	a.mu.Unlock()
	if !record || len(ids) != 0 {
		t.Fatalf("an empty list records an empty set: %v %v", ids, record)
	}
	assertProxyOnly(t, params.Get("mcpServers"))
}

func wsJSON(t *testing.T, raw string) *jsonv.Value {
	t.Helper()
	v, err := jsonv.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// The gateway's own load (after an idle stop) carries the proxy, never the list the phone kept.
func TestWorkspaceReloadCarriesOnlyTheProxy(t *testing.T) {
	e := newWorkspaceEnv(t)
	startTestProxy(t, e)
	a := e.s.agentFor(e.id, "")
	kept := wsJSON(t, `[{"name":"x","command":"y","args":[],"env":[]}]`)
	a.mu.Lock()
	_ = kept // the phone's list is ignored before routing (D-178); the reload never reads it
	got := e.s.loadMCPList(a, "ws-session")
	a.mu.Unlock()
	assertProxyOnly(t, got)
}

func TestWorkspaceAgentStartRefusedForOtherRunner(t *testing.T) {
	e := newWorkspaceEnv(t)
	if _, rerr := e.s.agentFor(e.id, "default").ensure(context.Background()); rerr == nil || rerr.Code != rpcInvalidParams {
		t.Fatalf("ensure must refuse Bob's runner in the workspace: %v", rerr)
	}
}

func TestWorkspaceChangedRunnerRefusesStart(t *testing.T) {
	e := newWorkspaceEnv(t)
	p := e.s.cfg.Productivity
	p.Runner, p.ShellRunner = p.ShellRunner, p.Runner
	if err := e.s.ensureWorkspace(context.Background()); err == nil {
		t.Fatal("a swapped runner would make the shell runner the default: it must refuse to start")
	}
}

func TestWorkspaceOverOlderProjectRefusesStart(t *testing.T) {
	e := newWorkspaceEnv(t)
	inside := filepath.Join(e.ws, "old")
	if err := os.Mkdir(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := e.db.CreateProject(context.Background(), store.Project{ID: "aaaaaaaaaaaa", Name: "old", Path: inside, Runner: "default", Created: "2026-01-01T00:00:00.000Z"}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.ensureWorkspace(context.Background()); err == nil {
		t.Fatal("a project inside the workspace must refuse the start")
	}
}

// A Mac's file system ignores case: the same folder under another spelling is still the workspace.
func TestWorkspaceOverlapIgnoresCaseWhereTheFileSystemDoes(t *testing.T) {
	e := newWorkspaceEnv(t)
	variant := filepath.Join(e.root, "ASSISTANT")
	if _, err := os.Stat(variant); err != nil {
		t.Skip("case-sensitive file system")
	}
	for _, path := range []string{variant, filepath.Join(variant, "new")} {
		if overlap, err := e.s.workspaceOverlap(context.Background(), path); err != nil || !overlap {
			t.Errorf("%s must overlap the workspace (%v)", path, err)
		}
	}
}

func TestWorkspaceWritesRefused(t *testing.T) {
	e := newWorkspaceEnv(t)
	ctx := context.Background()
	if err := e.db.RecordSession(ctx, "ws-session", e.id); err != nil {
		t.Fatal(err)
	}
	for method, key := range workspaceWrites {
		id := e.id
		if key == "sessionId" {
			id = "ws-session"
		}
		_, rerr := e.s.handleExtension(ctx, audit.Who{Scope: config.ScopeFull}, method, wsJSON(t, `{"`+key+`":"`+id+`"}`))
		if rerr == nil || rerr.Code != rpcRefused {
			t.Errorf("%s must be refused in the workspace: %v", method, rerr)
		}
	}
}
