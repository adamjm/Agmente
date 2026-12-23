package proxy

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

// localSetup mints one local session with a tool named draft_routine that records its calls.
type localRec struct {
	mu    sync.Mutex
	calls []string
	reply string
	err   error
}

func (r *localRec) handler(_ context.Context, args json.RawMessage) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, string(args))
	return r.reply, r.err
}

func (r *localRec) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func localSetup(t *testing.T, callCap int) (*harness, *localRec, string) {
	t.Helper()
	h := newHarness(t, nil, callCap)
	rec := &localRec{reply: "saved"}
	token, err := h.p.MintLocal("draft-1", LocalTool{
		Name:        "draft_routine",
		Description: "Saves one routine.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}}}`),
	}, rec.handler)
	if err != nil {
		t.Fatal(err)
	}
	return h, rec, token
}

func TestLocalNoTokenNoHandler(t *testing.T) {
	h, rec, _ := localSetup(t, 0)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"draft_routine","arguments":{}}}`
	if st, _ := h.post(t, "", body, nil); st != 401 {
		t.Errorf("no token: status %d, want 401", st)
	}
	if st, _ := h.post(t, "not-the-token", body, nil); st != 401 {
		t.Errorf("wrong token: status %d, want 401", st)
	}
	if n := rec.count(); n != 0 {
		t.Errorf("handler ran %d times without a valid token", n)
	}
}

func TestLocalRevokedTokenRefused(t *testing.T) {
	h, rec, token := localSetup(t, 0)
	h.p.Revoke("draft-1")
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if st, _ := h.post(t, token, body, nil); st != 401 {
		t.Errorf("revoked token: status %d, want 401", st)
	}
	if rec.count() != 0 {
		t.Error("handler ran after revoke")
	}
}

func TestLocalToolsListHasOnlyTheTool(t *testing.T) {
	h, _, token := localSetup(t, 0)
	res, perr := h.rpc(t, token, "tools/list", `{}`)
	if perr != nil {
		t.Fatalf("tools/list error: %v", perr)
	}
	names := toolNames(t, res)
	if len(names) != 1 || names[0] != "draft_routine" {
		t.Fatalf("tools/list = %v, want only draft_routine", names)
	}
	list := res["tools"].([]any)
	tool := list[0].(map[string]any)
	if tool["description"] != "Saves one routine." {
		t.Errorf("description = %v", tool["description"])
	}
	schema := tool["inputSchema"].(map[string]any)
	if schema["type"] != "object" {
		t.Errorf("inputSchema = %v", schema)
	}
}

func TestLocalCallRunsHandlerWithExactArgs(t *testing.T) {
	h, rec, token := localSetup(t, 0)
	res, perr := h.rpc(t, token, "tools/call", `{"name":"draft_routine","arguments":{"name": "Morning", "x": 1}}`)
	if perr != nil {
		t.Fatalf("tools/call error: %v", perr)
	}
	if got := rec.calls; len(got) != 1 || got[0] != `{"name": "Morning", "x": 1}` {
		t.Fatalf("handler got %q, want the exact argument bytes", got)
	}
	if textOf(res) != "saved" || res["isError"] == true {
		t.Fatalf("result = %v", res)
	}
}

func TestLocalOtherNamesRefused(t *testing.T) {
	h, rec, token := localSetup(t, 0)
	for _, name := range []string{"other", "draft_routine_x", "mail_list", "gateway_draft_routine"} {
		res, perr := h.rpc(t, token, "tools/call", `{"name":"`+name+`","arguments":{}}`)
		if perr != nil {
			t.Fatalf("%s: JSON-RPC error %v; a refusal is a tool error", name, perr)
		}
		if res["isError"] != true {
			t.Errorf("%s: not refused: %v", name, res)
		}
	}
	if rec.count() != 0 {
		t.Errorf("handler ran for another name: %d", rec.count())
	}
}

func TestLocalArgumentsMustBeObject(t *testing.T) {
	h, rec, token := localSetup(t, 0)
	_, perr := h.rpc(t, token, "tools/call", `{"name":"draft_routine","arguments":[1]}`)
	if perr == nil {
		t.Fatal("array arguments accepted")
	}
	if rec.count() != 0 {
		t.Error("handler ran with array arguments")
	}
}

func TestLocalHandlerErrorIsToolError(t *testing.T) {
	h, rec, token := localSetup(t, 0)
	rec.err = errLocal("servers: each name must be a server the owner chose")
	res, perr := h.rpc(t, token, "tools/call", `{"name":"draft_routine","arguments":{}}`)
	if perr != nil {
		t.Fatalf("JSON-RPC error %v; a handler error is a tool error", perr)
	}
	if res["isError"] != true || !strings.Contains(textOf(res), "servers:") {
		t.Fatalf("handler error not returned as tool error: %v", res)
	}
}

type errLocal string

func (e errLocal) Error() string { return string(e) }

func TestLocalResultOverLimitRefused(t *testing.T) {
	h, rec, token := localSetup(t, 0)
	rec.reply = strings.Repeat("r", maxResultBytes+1)
	res, _ := h.rpc(t, token, "tools/call", `{"name":"draft_routine","arguments":{}}`)
	if res["isError"] != true || textOf(res) != msgResultTooLarge {
		t.Fatalf("oversize result not refused: %.80v", textOf(res))
	}
}

func TestLocalCallCapRefusesAfterLimit(t *testing.T) {
	h, rec, token := localSetup(t, 2)
	for i := 0; i < 3; i++ {
		_, _ = h.rpc(t, token, "tools/call", `{"name":"draft_routine","arguments":{}}`)
	}
	if rec.count() != 2 {
		t.Fatalf("handler ran %d times with cap 2, want 2", rec.count())
	}
}

func TestLocalRemintDropsOldToken(t *testing.T) {
	h, _, old := localSetup(t, 0)
	fresh, err := h.p.MintLocal("draft-1", LocalTool{Name: "draft_routine"}, func(context.Context, json.RawMessage) (string, error) {
		return "new", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if st, _ := h.post(t, old, body, nil); st != 401 {
		t.Errorf("old token: status %d, want 401", st)
	}
	if st, _ := h.post(t, fresh, body, nil); st != 200 {
		t.Errorf("new token: status %d, want 200", st)
	}
}

func TestLocalRevokeEndsRunningHandler(t *testing.T) {
	h := newHarness(t, nil, 0)
	started := make(chan struct{})
	ended := make(chan error, 1)
	token, err := h.p.MintLocal("draft-2", LocalTool{Name: "draft_routine"}, func(ctx context.Context, _ json.RawMessage) (string, error) {
		close(started)
		select {
		case <-ctx.Done():
			ended <- ctx.Err()
		case <-time.After(10 * time.Second):
			ended <- nil
		}
		return "", ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		<-started
		h.p.Revoke("draft-2")
	}()
	_, _ = h.rpc(t, token, "tools/call", `{"name":"draft_routine","arguments":{}}`)
	select {
	case e := <-ended:
		if e == nil {
			t.Fatal("handler was not cancelled by revoke")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("handler still running after revoke")
	}
}

func TestLocalMintRefusesBadInput(t *testing.T) {
	p := New(nil, Options{})
	ok := func(context.Context, json.RawMessage) (string, error) { return "", nil }
	bad := map[string]struct {
		tool    LocalTool
		handler LocalHandler
	}{
		"empty name":    {LocalTool{Name: ""}, ok},
		"name control":  {LocalTool{Name: "a\nb"}, ok},
		"name too long": {LocalTool{Name: strings.Repeat("n", 101)}, ok},
		"schema array":  {LocalTool{Name: "t", InputSchema: json.RawMessage(`[]`)}, ok},
		"schema bad":    {LocalTool{Name: "t", InputSchema: json.RawMessage(`{`)}, ok},
		"nil handler":   {LocalTool{Name: "t"}, nil},
	}
	for name, c := range bad {
		if _, err := p.MintLocal("k", c.tool, c.handler); err == nil {
			t.Errorf("%s: minted", name)
		}
	}
	if _, err := p.MintLocal("k", LocalTool{Name: "t"}, ok); err != nil {
		t.Errorf("valid local tool refused: %v", err)
	}
}
