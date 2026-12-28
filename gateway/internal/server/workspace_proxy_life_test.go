package server

import (
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/mcpservers"
)

func startTestProxy(t *testing.T, e *workspaceEnv) {
	t.Helper()
	e.s.cfg.Productivity.ProxyPort = 0
	if err := e.s.startWorkspaceMCP(); err != nil || e.s.wsMCP == nil {
		t.Fatalf("proxy did not start: %v", err)
	}
	t.Cleanup(e.s.closeWorkspaceMCP)
}

// tokenOf checks the list is exactly the proxy entry and returns its bearer token.
func assertProxyOnly(t *testing.T, list *jsonv.Value) string {
	t.Helper()
	if list.Kind != jsonv.Array || len(list.Arr) != 1 {
		t.Fatalf("want only the proxy, got %s", list.Marshal())
	}
	if name, _ := list.Arr[0].Get("name").StringValue(); name != proxyServerName {
		t.Fatalf("want only the proxy, got %s", list.Marshal())
	}
	v, _ := list.Arr[0].Get("headers").Arr[0].Get("value").StringValue()
	return strings.TrimPrefix(v, "Bearer ")
}

func proxyStatus(t *testing.T, e *workspaceEnv, token string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, e.s.wsMCP.url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

// FR-54: every way a session ends refuses its token, and only its token.
func TestWorkspaceTokensEndWithTheirSession(t *testing.T) {
	e := newWorkspaceEnv(t)
	startTestProxy(t, e)
	w := e.s.wsMCP
	a, other := e.s.agentFor(e.id, ""), e.s.agentFor(e.id, "assistant-shell")

	mint := func(agent *projectAgent, sid string) string {
		return assertProxyOnly(t, e.s.workspaceLoadList(agent, sid))
	}
	one, two, shell := mint(a, "s1"), mint(a, "s2"), mint(other, "s3")
	key := w.newKey() // a session/new the agent has not answered yet
	pendingToken, _ := w.mint(a, key, nil)

	again := mint(a, "s1") // a reload replaces the token
	if proxyStatus(t, e, one) != 401 || proxyStatus(t, e, again) != 200 {
		t.Fatal("a reload must replace the session's token")
	}
	w.revoke("s1")
	if proxyStatus(t, e, again) != 401 || proxyStatus(t, e, two) != 200 {
		t.Fatal("revoking one session must end its token only")
	}
	w.revokeAgent(a)
	if proxyStatus(t, e, two) != 401 || proxyStatus(t, e, pendingToken) != 401 {
		t.Fatal("an agent's exit must end every token it held")
	}
	if proxyStatus(t, e, shell) != 200 {
		t.Fatal("another agent's token must live")
	}

	// A second key bound to a session ends the first.
	k2 := w.newKey()
	replacement, _ := w.mint(other, k2, nil)
	w.bind("s3", k2)
	if proxyStatus(t, e, shell) != 401 || proxyStatus(t, e, replacement) != 200 {
		t.Fatal("bind must end the session's earlier token")
	}
}

// The agent's answers that end or refuse a session end its token.
func TestWorkspaceTokenFollowsTheAgentsAnswer(t *testing.T) {
	e := newWorkspaceEnv(t)
	startTestProxy(t, e)
	a := e.s.agentFor(e.id, "")
	answer := func(p *pendingRequest, body string) {
		a.mu.Lock()
		a.nextID++
		n := a.nextID
		a.pending[n] = p
		a.mu.Unlock()
		msg := wsJSON(t, `{"jsonrpc":"2.0",`+body+`}`)
		id := wsJSON(t, strconv.FormatInt(n, 10))
		a.agentResponse(msg, id)
	}
	newKey := func() (string, string) {
		k := e.s.wsMCP.newKey()
		tok, _ := e.s.wsMCP.mint(a, k, nil)
		return k, tok
	}

	k, tok := newKey()
	answer(&pendingRequest{method: "session/new", mcpKey: k}, `"error":{"code":-32000,"message":"no"}`)
	if proxyStatus(t, e, tok) != 401 {
		t.Fatal("a refused session/new must end its token")
	}
	k, tok = newKey()
	answer(&pendingRequest{method: "session/new", mcpKey: k}, `"result":{}`)
	if proxyStatus(t, e, tok) != 401 {
		t.Fatal("a session/new with no session must end its token")
	}
	tok = assertProxyOnly(t, e.s.workspaceLoadList(a, "gone"))
	answer(&pendingRequest{method: "session/load", session: "gone", reload: &reload{done: make(chan struct{})}}, `"error":{"code":-32000,"message":"no"}`)
	if proxyStatus(t, e, tok) != 401 {
		t.Fatal("a refused load must end its token")
	}
}

// An entry that changes or goes is not reached with its old address or secrets by a session that
// was opened before.
func TestWorkspaceRemovedServerIsNotReached(t *testing.T) {
	e := newWorkspaceEnv(t)
	startTestProxy(t, e)
	lib := e.s.library()
	entry, err := lib.Put(mcpservers.Input{Name: "mail", Transport: "http", URL: "http://127.0.0.1:1/mcp"})
	if err != nil {
		t.Fatal(err)
	}
	servers, _ := e.s.wsMCP.servers([]string{entry.ID})
	var sl *upstreamSlot
	for _, sv := range servers {
		if sv.ID == entry.ID { // the own list is in the same list and is not a library slot (D-180)
			sl = sv.Upstream.(*upstreamSlot)
		}
	}
	if sl == nil {
		t.Fatal("the library entry is not in the proxy")
	}
	if _, err := lib.Delete(entry.ID); err != nil {
		t.Fatal(err)
	}
	sl.mu.Lock()
	_, err = sl.conn(t.Context())
	sl.mu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "no longer configured") {
		t.Fatalf("a removed server must be refused before any connection: %v", err)
	}
}

// A taken port leaves the proxy off: the gateway starts, and no workspace agent can.
func TestWorkspaceProxyListenFailure(t *testing.T) {
	e := newWorkspaceEnv(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	e.s.cfg.Productivity.ProxyPort = ln.Addr().(*net.TCPAddr).Port
	if err := e.s.startWorkspaceMCP(); err != nil || e.s.wsMCP != nil {
		t.Fatalf("a listen failure must leave the proxy off and the gateway up: %v", err)
	}
	p, err := e.db.ProjectByID(t.Context(), e.id)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.workspaceAgentFiles(*p); err == nil {
		t.Fatal("no proxy, no workspace agent")
	}
	a := e.s.agentFor(e.id, "")
	a.mu.Lock()
	params := jsonv.Obj()
	e.s.mcpForRequest(a, "session/new", "", params)
	a.mu.Unlock()
	if list := params.Get("mcpServers"); list.Kind != jsonv.Array || len(list.Arr) != 0 {
		t.Fatalf("no proxy, no MCP server: %s", list.Marshal())
	}
}

// The workspace command names omp by the path that was version-checked, and refuses an omp that an
// agent could replace.
func TestWorkspaceAgentFilesPinOmp(t *testing.T) {
	e := newWorkspaceEnv(t)
	startTestProxy(t, e)
	e.s.cfg.StateDir = t.TempDir()
	omp := fakeOmp(t, "omp/19.8.11")
	t.Setenv("PATH", filepath.Dir(omp)+string(os.PathListSeparator)+os.Getenv("PATH"))
	p, err := e.db.ProjectByID(t.Context(), e.id)
	if err != nil {
		t.Fatal(err)
	}
	argv, read, err := e.s.workspaceAgentFiles(*p)
	if err != nil {
		t.Fatal(err)
	}
	if argv[0] != omp || argv[1] != "acp" || argv[2] != "--no-tools" || argv[len(argv)-1] != read[0] {
		t.Fatalf("command: %q read %q", argv, read)
	}
	inside := filepath.Join(e.ws, "omp")
	if err := os.WriteFile(inside, []byte("#!/bin/sh\necho 19.8.11\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.resolveOmp(inside); err == nil {
		t.Fatal("an omp inside a project root must be refused")
	}
}

// The held-writes mark is stored when the agent accepts the session, so a later load, also after the
// token is gone, holds writes again.
func TestAskWritesSurvivesAReload(t *testing.T) {
	e := newWorkspaceEnv(t)
	startTestProxy(t, e)
	a := e.s.agentFor(e.id, "")
	w := e.s.wsMCP
	params := wsJSON(t, `{"_meta":{"acpcode/askWrites":true}}`)
	a.mu.Lock()
	e.s.workspaceMCPForRequest(a, "session/new", "", params)
	key := a.wsKey
	a.wsKey = ""
	a.mu.Unlock()
	if !w.proxy.AsksWrites(key) || !params.Get("_meta").Get(askWritesMetaKey).IsNull() {
		t.Fatalf("the new session must hold writes and keep the key from the agent: %s", params.Marshal())
	}
	e.s.bindSession("planned", key)
	w.revokeAgent(a) // an idle stop: nothing in memory is left
	assertProxyOnly(t, e.s.workspaceLoadList(a, "planned"))
	if !w.proxy.AsksWrites(w.keyFor("planned")) {
		t.Fatal("the reload lost the mark")
	}
	assertProxyOnly(t, e.s.workspaceLoadList(a, "other"))
	if w.proxy.AsksWrites(w.keyFor("other")) {
		t.Fatal("an ordinary session must not hold reads and writes alike")
	}
}
