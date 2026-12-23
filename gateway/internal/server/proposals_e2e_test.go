package server

// One call all the way through (D-141, FR-57): a run's Asks call goes into the proxy, is stored, is
// read and approved over the wire methods, and reaches the MCP server exactly once. The proxy, the
// server list, the upstream client and the database are the real ones; only the MCP server is fake.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/proxy"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/toolrules"
	"acpcode/gateway/internal/upstream"
)

func TestQueuedCallIsApprovedAndRunsExactlyOnce(t *testing.T) {
	var mu sync.Mutex
	var called []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Arguments json.RawMessage `json:"arguments"`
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
			result = map[string]any{"tools": []any{map[string]any{"name": sendToolDef.Name, "description": sendToolDef.Description, "inputSchema": sendToolDef.InputSchema}}}
		case "tools/call":
			mu.Lock()
			called = append(called, string(msg.Params.Arguments))
			mu.Unlock()
			result = map[string]any{"content": []any{}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
	}))
	defer fake.Close()
	calls := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), called...) }

	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	entry, err := mcpservers.Open(dir).Put(mcpservers.Input{Name: "mail", Transport: "http", URL: fake.URL + "/mcp"})
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := upstream.ToolInputs([]mcpclient.Tool{sendToolDef})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := db.UpsertTools(ctx, entry.ID, inputs, now, "t"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetToolRules(ctx, entry.ID, 0, []store.RuleChange{{Name: "send_mail", Rule: "asks", Class: "send", ReviewedHash: inputs[0].SchemaHash}}, now, "t"); err != nil {
		t.Fatal(err)
	}
	if err := db.PutRoutine(ctx, store.Routine{ID: "rt1", Name: "r", Schedule: `{}`, ServerIDs: []string{entry.ID}, Created: now, Updated: now}); err != nil {
		t.Fatal(err)
	}

	var log bytes.Buffer
	s := &Server{cfg: &config.Config{StateDir: dir, Productivity: &config.Productivity{}}, store: db, audit: audit.New(&log)}
	w := &workspaceMCP{s: s, keys: map[string]string{}, owners: map[string]*projectAgent{}, slots: map[string]*upstreamSlot{}, heldSession: map[string]heldRef{}}
	w.proxy = proxy.New(storeCatalogue{st: db}, proxy.Options{Queue: runQueue{s: s}})
	url, err := w.proxy.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.wsMCP = w
	defer s.closeWorkspaceMCP()
	s.runs.set("run-key", runContext{RunID: "run1", RoutineID: "rt1", ExpiryHours: 1, MaxActions: 5})
	token, _ := w.mintMode(nil, "run-key", []string{entry.ID}, toolrules.ModeRun)

	// The agent's call.
	const args = `{"to":"pat@example.test","n":9007199254740993}`
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+toolrules.ListedName("mail", "send_mail")+`","arguments":`+args+`}}`))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "stored for the owner's approval") {
		t.Fatalf("agent was told %s", body)
	}
	if len(calls()) != 0 {
		t.Fatalf("the queued call reached the server: %q", calls())
	}

	owner := audit.Who{Identity: "owner", Device: "phone", Scope: config.ScopeFull}
	wire := func(method, params string) string {
		t.Helper()
		res, rerr, handled := s.serveProposals(ctx, owner, method, parseJSON(t, params))
		if !handled || rerr != nil {
			t.Fatalf("%s: handled=%v %+v", method, handled, rerr)
		}
		out, err := json.Marshal(res)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	var list struct {
		Proposals []struct{ ID, ArgsHash, State string }
	}
	if err := json.Unmarshal([]byte(wire("_acpcode/proposals/list", `{}`)), &list); err != nil || len(list.Proposals) != 1 {
		t.Fatalf("list %+v %v", list, err)
	}
	p := list.Proposals[0]
	if len(p.ID) != 16 {
		t.Fatalf("id %q", p.ID)
	}
	if got := wire("_acpcode/proposals/get", `{"id":"`+p.ID+`"}`); !strings.Contains(got, `"args":`+args) {
		t.Fatalf("get %s", got)
	}
	item := `{"items":[{"id":"` + p.ID + `","argsHash":"` + p.ArgsHash + `"}]}`
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() { defer wg.Done(); wire("_acpcode/proposals/approve", item) }()
	}
	wg.Wait()
	if got := wire("_acpcode/proposals/approve", item); !strings.Contains(got, "already_decided") {
		t.Fatalf("a later approve %s", got)
	}
	if got := calls(); len(got) != 1 || got[0] != args {
		t.Fatalf("calls %q, want exactly one with the approved arguments", got)
	}
}

// A routine that narrowed the tool to off stores nothing.
func TestRunQueueRefusesANarrowedOffTool(t *testing.T) {
	key := "0123456789abcdef0123456789abcdef/send_mail"
	s, db, _ := queueFixture(t, runContext{RunID: "run-n", ExpiryHours: 1, MaxActions: 5, Narrow: map[string]string{key: "off"}})
	if _, err := (runQueue{s: s}).Queue(context.Background(), queueCall(`{"a":1}`), false); err == nil {
		t.Fatal("a narrowed-off call was stored")
	}
	if list, _ := db.ListProposals(context.Background(), "", ""); len(list) != 0 {
		t.Fatalf("stored %d rows", len(list))
	}
}
