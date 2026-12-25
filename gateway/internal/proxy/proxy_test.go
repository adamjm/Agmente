package proxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/toolrules"
)

// fakeUp is an upstream MCP server with a fixed tool list.
type fakeUp struct {
	mu      sync.Mutex
	tools   []mcpclient.Tool
	result  json.RawMessage
	callErr error
	calls   []string // "name|args" for each Call
	listErr error
}

func (f *fakeUp) Tools(_ context.Context) ([]mcpclient.Tool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	return append([]mcpclient.Tool(nil), f.tools...), nil
}

func (f *fakeUp) Call(_ context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name+"|"+string(args))
	if f.callErr != nil {
		return nil, f.callErr
	}
	return f.result, nil
}

func (f *fakeUp) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// fakeCat is the catalogue: rules by server id, then tool name.
type fakeCat struct {
	mu    sync.Mutex
	rules map[string]map[string]toolrules.Tool
}

func (c *fakeCat) Rules(_ context.Context, serverID string) (map[string]toolrules.Tool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]toolrules.Tool{}
	for k, v := range c.rules[serverID] {
		out[k] = v
	}
	return out, nil
}

func (c *fakeCat) set(serverID, name string, t toolrules.Tool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rules[serverID] == nil {
		c.rules[serverID] = map[string]toolrules.Tool{}
	}
	c.rules[serverID][name] = t
}

func liveTool(t *testing.T, name, desc string) mcpclient.Tool {
	t.Helper()
	schema := json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)
	return mcpclient.Tool{Name: name, Description: desc, InputSchema: schema}
}

// reviewed returns the catalogue row for a tool as the owner reviewed it.
func reviewed(t *testing.T, tool mcpclient.Tool, class toolrules.Class, rule toolrules.Rule) toolrules.Tool {
	t.Helper()
	h, err := mcpclient.SchemaHash(tool.Name, tool.Description, tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	return toolrules.Tool{Class: class, Rule: rule, ReviewedHash: h, Reversible: true}
}

type harness struct {
	p     *Proxy
	url   string
	audit *[]string
	mu    *sync.Mutex
}

func newHarness(t *testing.T, cat Catalogue, callCap int) *harness {
	t.Helper()
	var mu sync.Mutex
	var lines []string
	p := New(cat, Options{CallCap: callCap, Audit: func(event, server, tool string) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, event+" "+server+" "+tool)
	}})
	url, err := p.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return &harness{p: p, url: url, audit: &lines, mu: &mu}
}

func (h *harness) auditText() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(*h.audit, "\n")
}

func (h *harness) post(t *testing.T, token, body string, hdr map[string]string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest("POST", h.url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data
}

// rpc posts a request and returns the decoded "result" (or nil) and "error" (or nil).
func (h *harness) rpc(t *testing.T, token, method string, params string) (map[string]any, map[string]any) {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":` + params + `}`
	status, data := h.post(t, token, body, nil)
	if status != 200 {
		t.Fatalf("%s: status %d body %s", method, status, data)
	}
	var env struct {
		Result map[string]any `json:"result"`
		Error  map[string]any `json:"error"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		t.Fatal(err)
	}
	return env.Result, env.Error
}

func toolNames(t *testing.T, res map[string]any) []string {
	t.Helper()
	list, _ := res["tools"].([]any)
	var out []string
	for _, x := range list {
		out = append(out, x.(map[string]any)["name"].(string))
	}
	return out
}

func textOf(res map[string]any) string {
	list, _ := res["content"].([]any)
	if len(list) == 0 {
		return ""
	}
	return list[0].(map[string]any)["text"].(string)
}

// setup builds one server "mail" with a listable read tool and several tools that must not be listed.
func setup(t *testing.T) (*harness, *fakeUp, *fakeCat, string) {
	t.Helper()
	ok := liveTool(t, "list_items", "list items")
	asks := liveTool(t, "read_asks", "asks")
	change := liveTool(t, "write_item", "writes")
	send := liveTool(t, "send_mail", "sends")
	drift := liveTool(t, "list_drift", "drifting")
	off := liveTool(t, "list_off", "off")
	unknown := liveTool(t, "list_unknown", "no row")

	up := &fakeUp{
		tools:  []mcpclient.Tool{ok, asks, change, send, drift, off, unknown},
		result: json.RawMessage(`{"content":[{"type":"text","text":"ok"}]}`),
	}
	cat := &fakeCat{rules: map[string]map[string]toolrules.Tool{}}
	cat.set("m1", "list_items", reviewed(t, ok, toolrules.ClassRead, toolrules.RuleRuns))
	cat.set("m1", "read_asks", reviewed(t, asks, toolrules.ClassRead, toolrules.RuleAsks))
	cat.set("m1", "write_item", reviewed(t, change, toolrules.ClassChange, toolrules.RuleRuns))
	cat.set("m1", "send_mail", reviewed(t, send, toolrules.ClassSend, toolrules.RuleRuns))
	cat.set("m1", "list_off", reviewed(t, off, toolrules.ClassRead, toolrules.RuleOff))
	// The owner reviewed an older schema for list_drift.
	cat.set("m1", "list_drift", toolrules.Tool{Class: toolrules.ClassRead, Rule: toolrules.RuleRuns, ReviewedHash: "0000", Reversible: true})
	h := newHarness(t, cat, 0)
	token := h.p.Mint("s1", []Server{{ID: "m1", Name: "mail", Upstream: up}})
	return h, up, cat, token
}

func TestStartRefusesNonLoopback(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:0", ":0", "192.168.1.1:0", "example.com:0", "localhost:0"} {
		p := New(&fakeCat{rules: map[string]map[string]toolrules.Tool{}}, Options{})
		if _, err := p.Start(addr); err == nil {
			_ = p.Close()
			t.Errorf("Start(%q) accepted a non-loopback address", addr)
		}
	}
	p := New(&fakeCat{rules: map[string]map[string]toolrules.Tool{}}, Options{})
	url, err := p.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if !strings.HasPrefix(url, "http://127.0.0.1:") || !strings.HasSuffix(url, "/mcp") {
		t.Errorf("url = %q", url)
	}
}

func TestNoTokenOrWrongTokenNoUpstream(t *testing.T) {
	h, up, _, token := setup(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if st, _ := h.post(t, "", body, nil); st != 401 {
		t.Errorf("no token: status %d, want 401", st)
	}
	if st, _ := h.post(t, "not-the-token", body, nil); st != 401 {
		t.Errorf("wrong token: status %d, want 401", st)
	}
	if st, _ := h.post(t, token, body, nil); st != 200 {
		t.Errorf("right token: status %d, want 200", st)
	}
	if n := up.callCount(); n != 0 {
		t.Errorf("upstream calls = %d, want 0", n)
	}
}

func TestRevokedTokenRefused(t *testing.T) {
	h, _, _, token := setup(t)
	h.p.Revoke("s1")
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if st, _ := h.post(t, token, body, nil); st != 401 {
		t.Errorf("revoked token: status %d, want 401", st)
	}
}

func TestOriginAndHostRefused(t *testing.T) {
	h, up, _, token := setup(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if st, _ := h.post(t, token, body, map[string]string{"Origin": "https://evil.example"}); st != 403 {
		t.Errorf("Origin: status %d, want 403", st)
	}
	if st, _ := h.post(t, token, body, map[string]string{"Host": "evil.example"}); st != 403 {
		t.Errorf("Host: status %d, want 403", st)
	}
	if st, _ := h.post(t, token, body, map[string]string{"Host": "127.0.0.1:8790"}); st != 200 {
		t.Errorf("loopback Host: status %d, want 200", st)
	}
	if n := up.callCount(); n != 0 {
		t.Errorf("upstream calls = %d, want 0", n)
	}
}

func TestToolsListReturnsOnlyRunsReadCurrentTools(t *testing.T) {
	h, _, _, token := setup(t)
	res, rpcErr := h.rpc(t, token, "tools/list", "{}")
	if rpcErr != nil {
		t.Fatalf("error: %v", rpcErr)
	}
	got := toolNames(t, res)
	// A Runs change tool is listed now (D-140, any class); it was hidden under the old read-only scope.
	if len(got) != 2 || got[0] != "mail_list_items" || got[1] != "mail_write_item" {
		t.Errorf("tools/list = %v, want [mail_list_items mail_write_item]", got)
	}
}

func TestDuplicateListedNameRefused(t *testing.T) {
	ok := liveTool(t, "list", "one")
	cat := &fakeCat{rules: map[string]map[string]toolrules.Tool{}}
	cat.set("a", "list", reviewed(t, ok, toolrules.ClassRead, toolrules.RuleRuns))
	cat.set("b", "list", reviewed(t, ok, toolrules.ClassRead, toolrules.RuleRuns))
	h := newHarness(t, cat, 0)
	upA := &fakeUp{tools: []mcpclient.Tool{ok}}
	upB := &fakeUp{tools: []mcpclient.Tool{ok}}
	token := h.p.Mint("s", []Server{{ID: "a", Name: "mail", Upstream: upA}, {ID: "b", Name: "mail", Upstream: upB}})
	_, rpcErr := h.rpc(t, token, "tools/list", "{}")
	if rpcErr == nil {
		t.Fatal("two servers with one listed name: tools/list did not refuse")
	}
}

func TestCallForwardsListedTool(t *testing.T) {
	h, up, _, token := setup(t)
	res, rpcErr := h.rpc(t, token, "tools/call", `{"name":"mail_list_items","arguments":{"q":"x"}}`)
	if rpcErr != nil {
		t.Fatalf("error: %v", rpcErr)
	}
	if textOf(res) != "ok" {
		t.Errorf("result text = %q, want ok", textOf(res))
	}
	if len(up.calls) != 1 || up.calls[0] != `list_items|{"q":"x"}` {
		t.Errorf("upstream calls = %v", up.calls)
	}
}

func TestCallRefusesUnlisted(t *testing.T) {
	h, up, _, token := setup(t)
	for _, name := range []string{"mail_send_mail", "mail_read_asks", "mail_list_off", "mail_list_drift", "mail_list_unknown", "nope"} {
		res, rpcErr := h.rpc(t, token, "tools/call", `{"name":"`+name+`","arguments":{}}`)
		if rpcErr != nil {
			t.Fatalf("%s: protocol error %v", name, rpcErr)
		}
		if res["isError"] != true {
			t.Errorf("%s: not refused: %v", name, res)
		}
	}
	if n := up.callCount(); n != 0 {
		t.Errorf("upstream calls = %d, want 0", n)
	}
}

func TestRuleChangeAfterListingRefusesCall(t *testing.T) {
	h, up, cat, token := setup(t)
	ok := liveTool(t, "list_items", "list items")
	cat.set("m1", "list_items", reviewed(t, ok, toolrules.ClassRead, toolrules.RuleAsks))
	res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_list_items","arguments":{}}`)
	if res["isError"] != true {
		t.Errorf("call after rule became Asks was not refused: %v", res)
	}
	if n := up.callCount(); n != 0 {
		t.Errorf("upstream calls = %d, want 0", n)
	}
}

func TestChangedSchemaRefusesCall(t *testing.T) {
	h, up, _, token := setup(t)
	// The server changed the description after the owner reviewed it.
	up.mu.Lock()
	up.tools[0] = liveTool(t, "list_items", "a new description")
	up.mu.Unlock()
	res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_list_items","arguments":{}}`)
	if res["isError"] != true {
		t.Errorf("changed tool was not refused: %v", res)
	}
	if n := up.callCount(); n != 0 {
		t.Errorf("upstream calls = %d, want 0", n)
	}
}

func TestCallCapRefusesAfterLimit(t *testing.T) {
	ok := liveTool(t, "list_items", "list items")
	cat := &fakeCat{rules: map[string]map[string]toolrules.Tool{}}
	cat.set("m1", "list_items", reviewed(t, ok, toolrules.ClassRead, toolrules.RuleRuns))
	h := newHarness(t, cat, 2)
	up := &fakeUp{tools: []mcpclient.Tool{ok}, result: json.RawMessage(`{"content":[]}`)}
	token := h.p.Mint("s", []Server{{ID: "m1", Name: "mail", Upstream: up}})
	for i := 1; i <= 3; i++ {
		res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_list_items","arguments":{}}`)
		if i <= 2 && res["isError"] == true {
			t.Errorf("call %d refused before the cap", i)
		}
		if i == 3 && res["isError"] != true {
			t.Errorf("call 3 not refused at cap 2")
		}
	}
	if n := up.callCount(); n != 2 {
		t.Errorf("upstream calls = %d, want 2", n)
	}
}

func TestResultOverLimitRefused(t *testing.T) {
	ok := liveTool(t, "list_items", "list items")
	cat := &fakeCat{rules: map[string]map[string]toolrules.Tool{}}
	cat.set("m1", "list_items", reviewed(t, ok, toolrules.ClassRead, toolrules.RuleRuns))
	h := newHarness(t, cat, 0)
	big := `{"content":[{"type":"text","text":"` + strings.Repeat("a", 1<<20) + `"}]}`
	up := &fakeUp{tools: []mcpclient.Tool{ok}, result: json.RawMessage(big)}
	token := h.p.Mint("s", []Server{{ID: "m1", Name: "mail", Upstream: up}})
	res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_list_items","arguments":{}}`)
	if res["isError"] != true {
		t.Fatal("result over 1 MiB was returned")
	}
	if strings.Contains(textOf(res), "aaaa") {
		t.Error("the oversize result leaked into the reply")
	}
}

func TestUpstreamErrorIsFixed(t *testing.T) {
	ok := liveTool(t, "list_items", "list items")
	cat := &fakeCat{rules: map[string]map[string]toolrules.Tool{}}
	cat.set("m1", "list_items", reviewed(t, ok, toolrules.ClassRead, toolrules.RuleRuns))
	h := newHarness(t, cat, 0)
	up := &fakeUp{tools: []mcpclient.Tool{ok}, callErr: io.ErrUnexpectedEOF}
	up.callErr = &mcpclient.Error{Kind: mcpclient.KindServer, Code: -1}
	token := h.p.Mint("s", []Server{{ID: "m1", Name: "mail", Upstream: up}})
	res, rpcErr := h.rpc(t, token, "tools/call", `{"name":"mail_list_items","arguments":{}}`)
	if rpcErr != nil || res["isError"] != true {
		t.Fatalf("upstream failure: res=%v err=%v", res, rpcErr)
	}
	if textOf(res) != "The tool could not be run." {
		t.Errorf("text = %q", textOf(res))
	}
}

func TestBodyTooLargeNoUpstream(t *testing.T) {
	h, up, _, token := setup(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"` + strings.Repeat("a", 1<<20) + `"}}`
	if st, _ := h.post(t, token, body, nil); st != 413 {
		t.Errorf("status %d, want 413", st)
	}
	if n := up.callCount(); n != 0 {
		t.Errorf("upstream calls = %d", n)
	}
}

func TestMethodsAndBatch(t *testing.T) {
	h, _, _, token := setup(t)
	if st, _ := h.post(t, token, `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, nil); st != 400 {
		t.Errorf("batch: status %d, want 400", st)
	}
	req, _ := http.NewRequest("GET", h.url, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 405 {
		t.Errorf("GET: status %d, want 405", resp.StatusCode)
	}
	if st, _ := h.post(t, token, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil); st != 202 {
		t.Errorf("notification: status %d, want 202", st)
	}
	if st, _ := h.post(t, token, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{"MCP-Protocol-Version": "1999-01-01"}); st != 400 {
		t.Errorf("bad version: status %d, want 400", st)
	}
	res, _ := h.rpc(t, token, "ping", "{}")
	if res == nil {
		t.Error("ping returned no result")
	}
	_, rpcErr := h.rpc(t, token, "resources/list", "{}")
	if rpcErr == nil {
		t.Error("unknown method was not refused")
	}
}

func TestAuditNamesOnly(t *testing.T) {
	h, _, _, token := setup(t)
	h.rpc(t, token, "tools/call", `{"name":"mail_list_items","arguments":{"q":"TOPSECRET-ARG"}}`)
	h.rpc(t, token, "tools/call", `{"name":"mail_send_mail","arguments":{"q":"TOPSECRET-ARG"}}`)
	text := h.auditText()
	if strings.Contains(text, "TOPSECRET-ARG") {
		t.Errorf("audit holds an argument value: %s", text)
	}
	if !strings.Contains(text, "proxy_call mail mail_list_items") {
		t.Errorf("audit lacks the call name: %s", text)
	}
}

func TestSessionsAreSeparate(t *testing.T) {
	ok := liveTool(t, "list_items", "list items")
	other := liveTool(t, "list_other", "other")
	cat := &fakeCat{rules: map[string]map[string]toolrules.Tool{}}
	cat.set("a", "list_items", reviewed(t, ok, toolrules.ClassRead, toolrules.RuleRuns))
	cat.set("b", "list_other", reviewed(t, other, toolrules.ClassRead, toolrules.RuleRuns))
	h := newHarness(t, cat, 0)
	upA := &fakeUp{tools: []mcpclient.Tool{ok}}
	upB := &fakeUp{tools: []mcpclient.Tool{other}}
	tokA := h.p.Mint("a", []Server{{ID: "a", Name: "mail", Upstream: upA}})
	tokB := h.p.Mint("b", []Server{{ID: "b", Name: "cal", Upstream: upB}})
	resA, _ := h.rpc(t, tokA, "tools/list", "{}")
	resB, _ := h.rpc(t, tokB, "tools/list", "{}")
	if got := toolNames(t, resA); len(got) != 1 || got[0] != "mail_list_items" {
		t.Errorf("session a lists %v", got)
	}
	if got := toolNames(t, resB); len(got) != 1 || got[0] != "cal_list_other" {
		t.Errorf("session b lists %v", got)
	}
	// Session a's token cannot call session b's tool.
	res, _ := h.rpc(t, tokA, "tools/call", `{"name":"cal_list_other","arguments":{}}`)
	if res["isError"] != true || upB.callCount() != 0 {
		t.Errorf("cross-session call not refused: %v", res)
	}
}

func TestAmbiguousRequestsRunNothing(t *testing.T) {
	h, up, _, token := setup(t)
	call := `"params":{"name":"mail_list_items","arguments":{}}`
	bad := []string{
		`{"jsonrpc":"2.0","id":1,"method":"ping","method":"tools/call",` + call + `}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"nope","name":"mail_list_items"}}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"mail_list_items","arguments":{"q":"a","q":"b"}}}`,
		`{"jsonrpc":"2.0","id":null,"method":"tools/call",` + call + `}`,
		`{"jsonrpc":"2.0","id":{},"method":"tools/call",` + call + `}`,
		`{"JSONRPC":"2.0","ID":1,"Method":"tools/call",` + call + `}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call",` + call + `}{}`,
	}
	for _, body := range bad {
		if st, data := h.post(t, token, body, nil); st != 400 {
			t.Errorf("%s: status %d %s", body, st, data)
		}
	}
	if st, _ := h.post(t, token, `{"jsonrpc":"2.0","method":"tools/call",`+call+`}`, nil); st != 202 {
		t.Errorf("notification: status %d", st)
	}
	// A key in another case is not the key.
	if _, rpcErr := h.rpc(t, token, "tools/call", `{"Name":"mail_list_items"}`); rpcErr == nil {
		t.Error("Name was read as name")
	}
	if n := up.callCount(); n != 0 {
		t.Fatalf("upstream calls = %d, want 0", n)
	}
	h.rpc(t, token, "tools/call", `{"name":"mail_list_items","arguments":{"q":"a"},"Arguments":{"q":"b"}}`)
	if len(up.calls) != 1 || up.calls[0] != `list_items|{"q":"a"}` {
		t.Errorf("forwarded = %v", up.calls)
	}
}

func TestRemintKeepsCallCountAndDropsOldToken(t *testing.T) {
	ok := liveTool(t, "list_items", "list items")
	cat := &fakeCat{rules: map[string]map[string]toolrules.Tool{}}
	cat.set("m1", "list_items", reviewed(t, ok, toolrules.ClassRead, toolrules.RuleRuns))
	h := newHarness(t, cat, 1)
	up := &fakeUp{tools: []mcpclient.Tool{ok}, result: json.RawMessage(`{"content":[]}`)}
	servers := []Server{{ID: "m1", Name: "mail", Upstream: up}}
	old := h.p.Mint("s", servers)
	h.rpc(t, old, "tools/call", `{"name":"mail_list_items"}`)
	token := h.p.Mint("s", servers)
	if st, _ := h.post(t, old, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, nil); st != 401 {
		t.Errorf("old token: status %d", st)
	}
	res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_list_items"}`)
	if res["isError"] != true || up.callCount() != 1 {
		t.Errorf("a new token reset the call cap: %v, calls %d", res, up.callCount())
	}
}

// hookUp runs a function while the proxy reads the tool list, and records the call's context.
type hookUp struct {
	*fakeUp
	onTools func(context.Context)
}

func (u *hookUp) Tools(ctx context.Context) ([]mcpclient.Tool, error) {
	u.onTools(ctx)
	return u.fakeUp.Tools(ctx)
}

func TestRevokeDuringCallAndHangUp(t *testing.T) {
	h, up, _, _ := setup(t)
	hook := &hookUp{fakeUp: up, onTools: func(context.Context) { h.p.Revoke("s2") }}
	token := h.p.Mint("s2", []Server{{ID: "m1", Name: "mail", Upstream: hook}})
	res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_list_items"}`)
	if res["isError"] != true || up.callCount() != 0 {
		t.Errorf("call ran after Revoke: %v", res)
	}

	// The agent hanging up does not cancel the upstream request.
	entered, done := make(chan struct{}), make(chan error, 1)
	hang, cancel := context.WithCancel(context.Background())
	hook = &hookUp{fakeUp: up, onTools: func(ctx context.Context) {
		close(entered)
		select {
		case <-ctx.Done():
		case <-time.After(300 * time.Millisecond):
		}
		done <- ctx.Err()
	}}
	token = h.p.Mint("s3", []Server{{ID: "m1", Name: "mail", Upstream: hook}})
	req, _ := http.NewRequestWithContext(hang, "POST", h.url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	go func() {
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	<-entered
	cancel()
	if err := <-done; err != nil {
		t.Errorf("upstream context = %v", err)
	}
}

func TestUpstreamResultIsNotPassedWhenUnsafe(t *testing.T) {
	h, up, _, token := setup(t)
	for _, result := range []string{
		`{"isError":true,"content":[{"type":"text","text":"SECRET https://u/x"}]}`,
		`{"isError":"yes","content":[{"type":"text","text":"SECRET"}]}`,
		`{"isError":false,"isError":true,"content":[{"type":"text","text":"SECRET"}]}`,
	} {
		up.mu.Lock()
		up.result = json.RawMessage(result)
		up.mu.Unlock()
		res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_list_items"}`)
		if res["isError"] != true || textOf(res) != msgToolFailed {
			t.Errorf("%s: passed on as %v", result, res)
		}
	}
	up.mu.Lock()
	up.callErr = mcpclient.ErrTooLarge
	up.mu.Unlock()
	res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_list_items"}`)
	if textOf(res) != msgResultTooLarge {
		t.Errorf("oversize at the client: %q", textOf(res))
	}
}

func TestSameServerNameCollidesWhenOneFails(t *testing.T) {
	h, up, _, _ := setup(t)
	token := h.p.Mint("s", []Server{
		{ID: "m1", Name: "mail", Upstream: up},
		{ID: "m2", Name: "mail", Upstream: &fakeUp{listErr: io.EOF}},
	})
	res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_list_items"}`)
	if res["isError"] != true || up.callCount() != 0 {
		t.Errorf("colliding server names ran a call: %v", res)
	}
}
