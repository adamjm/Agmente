package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/toolrules"
)

// fakeGate records each Hold and answers with a fixed decision.
type fakeGate struct {
	mu      sync.Mutex
	approve bool
	block   chan struct{} // when set, Hold waits here, or until its context ends
	calls   []Call
	onHold  func()
	holding chan struct{}
}

func (g *fakeGate) Hold(ctx context.Context, c Call) bool {
	g.mu.Lock()
	g.calls = append(g.calls, c)
	onHold := g.onHold
	block := g.block
	holding := g.holding
	approve := g.approve
	g.mu.Unlock()
	if onHold != nil {
		onHold()
	}
	if holding != nil {
		select {
		case holding <- struct{}{}:
		default:
		}
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return false
		}
	}
	return approve
}

func (g *fakeGate) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.calls)
}

// fakeQueue records each Queue call.
type fakeQueue struct {
	mu    sync.Mutex
	err   error
	calls []Call
	flags []bool
}

func (q *fakeQueue) Queue(_ context.Context, c Call, rehearsal bool) (string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.calls = append(q.calls, c)
	q.flags = append(q.flags, rehearsal)
	if q.err != nil {
		return "", q.err
	}
	return "queued:" + c.ListedName, nil
}

func (q *fakeQueue) count() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.calls)
}

// modeSetup has one server with four reviewed tools: a read Runs, a read Asks, a change Runs and a
// send Runs (which acts as Asks).
func modeSetup(t *testing.T, cat Catalogue, mode toolrules.Mode, gate Gate, queue Queue) (*harness, *fakeUp, string) {
	t.Helper()
	read := liveTool(t, "list_items", "list items")
	asks := liveTool(t, "read_asks", "asks")
	change := liveTool(t, "write_item", "writes")
	send := liveTool(t, "send_mail", "sends")
	up := &fakeUp{
		tools:  []mcpclient.Tool{read, asks, change, send},
		result: json.RawMessage(`{"content":[{"type":"text","text":"ok"}]}`),
	}
	c := cat.(*fakeCat)
	c.set("m1", "list_items", reviewed(t, read, toolrules.ClassRead, toolrules.RuleRuns))
	c.set("m1", "read_asks", reviewed(t, asks, toolrules.ClassRead, toolrules.RuleAsks))
	c.set("m1", "write_item", reviewed(t, change, toolrules.ClassChange, toolrules.RuleRuns))
	c.set("m1", "send_mail", reviewed(t, send, toolrules.ClassSend, toolrules.RuleRuns))
	h := newHarnessWith(t, cat, Options{Gate: gate, Queue: queue})
	token := h.p.MintMode("s1", []Server{{ID: "m1", Name: "mail", Upstream: up}}, mode)
	return h, up, token
}

func newHarnessWith(t *testing.T, cat Catalogue, opts Options) *harness {
	t.Helper()
	var mu sync.Mutex
	var lines []string
	opts.Audit = func(event, server, tool string) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, event+" "+server+" "+tool)
	}
	p := New(cat, opts)
	url, err := p.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return &harness{p: p, url: url, audit: &lines, mu: &mu}
}

func newCat() *fakeCat { return &fakeCat{rules: map[string]map[string]toolrules.Tool{}} }

func listed(t *testing.T, h *harness, token string) []string {
	t.Helper()
	res, rpcErr := h.rpc(t, token, "tools/list", "{}")
	if rpcErr != nil {
		t.Fatalf("tools/list: %v", rpcErr)
	}
	return toolNames(t, res)
}

func TestSessionListsAnyClassRunsAndHeldToolsWithAGate(t *testing.T) {
	h, _, token := modeSetup(t, newCat(), toolrules.ModeSession, &fakeGate{}, nil)
	got := listed(t, h, token)
	want := map[string]bool{"mail_list_items": true, "mail_write_item": true, "mail_read_asks": true, "mail_send_mail": true}
	if len(got) != len(want) {
		t.Fatalf("listed %v", got)
	}
	for _, n := range got {
		if !want[n] {
			t.Errorf("unexpected listed tool %s", n)
		}
	}
}

func TestSessionWithoutGateHidesHeldTools(t *testing.T) {
	h, _, token := modeSetup(t, newCat(), toolrules.ModeSession, nil, nil)
	got := listed(t, h, token)
	if len(got) != 2 {
		t.Fatalf("listed %v, want list_items and write_item only", got)
	}
	for _, name := range []string{"mail_read_asks", "mail_send_mail"} {
		res, _ := h.rpc(t, token, "tools/call", `{"name":"`+name+`","arguments":{}}`)
		if res["isError"] != true {
			t.Errorf("%s ran with no gate: %v", name, res)
		}
	}
}

func TestSessionRunsChangeToolWithNoPrompt(t *testing.T) {
	gate := &fakeGate{}
	h, up, token := modeSetup(t, newCat(), toolrules.ModeSession, gate, nil)
	res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_write_item","arguments":{"q":"x"}}`)
	if res["isError"] == true || up.callCount() != 1 || gate.count() != 0 {
		t.Errorf("runs change tool: res=%v calls=%d holds=%d", res, up.callCount(), gate.count())
	}
}

func TestHeldCallRunsOnceWithTheHeldBytes(t *testing.T) {
	gate := &fakeGate{approve: true}
	h, up, token := modeSetup(t, newCat(), toolrules.ModeSession, gate, nil)
	res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_send_mail","arguments":{"to":"a","n":1}}`)
	if res["isError"] == true {
		t.Fatalf("approved call refused: %v", res)
	}
	if gate.count() != 1 || up.callCount() != 1 {
		t.Fatalf("holds=%d calls=%d", gate.count(), up.callCount())
	}
	want := `send_mail|{"to":"a","n":1}`
	if up.calls[0] != want || string(gate.calls[0].Args) != `{"to":"a","n":1}` {
		t.Errorf("ran %q, held %q, want %q", up.calls[0], gate.calls[0].Args, want)
	}
	if gate.calls[0].ListedName != "mail_send_mail" || gate.calls[0].ServerName != "mail" || gate.calls[0].Tool != "send_mail" {
		t.Errorf("call fields = %+v", gate.calls[0])
	}
	if gate.calls[0].SchemaHash == "" || gate.calls[0].SessionKey != "s1" {
		t.Errorf("call fields missing: %+v", gate.calls[0])
	}
}

func TestHeldCallDeclinedRunsNothing(t *testing.T) {
	gate := &fakeGate{approve: false}
	h, up, token := modeSetup(t, newCat(), toolrules.ModeSession, gate, nil)
	res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_read_asks","arguments":{}}`)
	if res["isError"] != true || up.callCount() != 0 {
		t.Errorf("declined call ran: %v calls=%d", res, up.callCount())
	}
}

func TestHeldCallRefusedWhenRuleTurnsOff(t *testing.T) {
	cat := newCat()
	gate := &fakeGate{approve: true, onHold: func() {
		// The owner switches the tool off while it waits.
		cat.set("m1", "send_mail", toolrules.Tool{Class: toolrules.ClassSend, Rule: toolrules.RuleOff})
	}}
	// modeSetup lists send_mail as Runs (held, since it is a send tool); the hook turns it off mid-hold.
	h, up, token := modeSetup(t, cat, toolrules.ModeSession, gate, nil)
	res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_send_mail","arguments":{}}`)
	if res["isError"] != true || up.callCount() != 0 || gate.count() != 1 {
		t.Errorf("rule Off during hold: res=%v calls=%d holds=%d", res, up.callCount(), gate.count())
	}
}

func TestHeldCallRefusedWhenDefinitionChanges(t *testing.T) {
	gate := &fakeGate{approve: true}
	h, up, token := modeSetup(t, newCat(), toolrules.ModeSession, gate, nil)
	gate.onHold = func() {
		up.mu.Lock()
		up.tools[3] = liveTool(t, "send_mail", "a new description")
		up.mu.Unlock()
	}
	res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_send_mail","arguments":{}}`)
	if res["isError"] != true || up.callCount() != 0 {
		t.Errorf("changed definition during hold ran: %v calls=%d", res, up.callCount())
	}
}

func TestRevokeCancelsHoldAndRunsNothing(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	gate := &fakeGate{approve: true, block: block, holding: make(chan struct{}, 1)}
	h, up, token := modeSetup(t, newCat(), toolrules.ModeSession, gate, nil)
	done := make(chan map[string]any, 1)
	go func() {
		req, _ := newPost(context.Background(), h.url, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"mail_send_mail","arguments":{}}}`, token)
		resp, err := doReq(req)
		if err != nil {
			done <- nil
			return
		}
		defer resp.Body.Close()
		var env struct {
			Result map[string]any `json:"result"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&env)
		done <- env.Result
	}()
	<-gate.holding
	h.p.Revoke("s1")
	select {
	case res := <-done:
		if res["isError"] != true {
			t.Errorf("revoked hold answered %v", res)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hold not cancelled by Revoke")
	}
	if up.callCount() != 0 {
		t.Errorf("upstream calls = %d after Revoke", up.callCount())
	}
}

func TestAgentHangUpCancelsHoldAndRunsNothing(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	gate := &fakeGate{approve: true, block: block, holding: make(chan struct{}, 1)}
	h, up, token := modeSetup(t, newCat(), toolrules.ModeSession, gate, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"mail_send_mail","arguments":{}}}`
		req, _ := newPost(ctx, h.url, body, token)
		if resp, err := doReq(req); err == nil {
			resp.Body.Close()
		}
	}()
	<-gate.holding
	cancel()
	<-finished
	// Give the server a moment to observe the cancelled request; the hold must not run.
	time.Sleep(100 * time.Millisecond)
	if up.callCount() != 0 {
		t.Errorf("upstream calls = %d after the agent hung up", up.callCount())
	}
}

func TestHoldsCappedPerSession(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	gate := &fakeGate{approve: true, block: block, holding: make(chan struct{}, 16)}
	h, _, token := modeSetup(t, newCat(), toolrules.ModeSession, gate, nil)
	for i := 0; i < maxHoldsPerSession; i++ {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"mail_send_mail","arguments":{"n":%d}}}`, i, i)
		go func() {
			req, _ := newPost(context.Background(), h.url, body, token)
			if resp, err := doReq(req); err == nil {
				resp.Body.Close()
			}
		}()
	}
	for i := 0; i < maxHoldsPerSession; i++ {
		<-gate.holding
	}
	res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_send_mail","arguments":{}}`)
	if res["isError"] != true || gate.count() != maxHoldsPerSession {
		t.Errorf("fifth hold not refused: %v holds=%d", res, gate.count())
	}
}

func TestRunModeRunsReadsAndQueuesAsks(t *testing.T) {
	q := &fakeQueue{}
	h, up, token := modeSetup(t, newCat(), toolrules.ModeRun, nil, q)
	got := listed(t, h, token)
	if len(got) != 4 {
		t.Fatalf("run mode listed %v", got)
	}
	res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_list_items","arguments":{}}`)
	if res["isError"] == true || up.callCount() != 1 {
		t.Errorf("runs read in a run: %v", res)
	}
	res, _ = h.rpc(t, token, "tools/call", `{"name":"mail_read_asks","arguments":{"a":1}}`)
	if res["isError"] == true || !strings.Contains(textOf(res), "queued") {
		t.Errorf("asks in a run not queued: %v", res)
	}
	if q.count() != 1 || q.flags[0] != false || up.callCount() != 1 {
		t.Errorf("queue calls=%d flags=%v upstream=%d", q.count(), q.flags, up.callCount())
	}
	// A send tool acts as Asks in a run: queued, never run now.
	h.rpc(t, token, "tools/call", `{"name":"mail_send_mail","arguments":{}}`)
	if q.count() != 2 || up.callCount() != 1 {
		t.Errorf("send in a run: queue=%d upstream=%d", q.count(), up.callCount())
	}
}

func TestRunModeWithoutQueueHidesAndRefusesAsks(t *testing.T) {
	h, up, token := modeSetup(t, newCat(), toolrules.ModeRun, nil, nil)
	if got := listed(t, h, token); len(got) != 2 {
		t.Fatalf("listed %v", got)
	}
	res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_read_asks","arguments":{}}`)
	if res["isError"] != true || up.callCount() != 0 {
		t.Errorf("asks ran without a queue: %v", res)
	}
}

func TestRehearsalRunsOnlyReadAndRecordsTheRest(t *testing.T) {
	q := &fakeQueue{}
	h, up, token := modeSetup(t, newCat(), toolrules.ModeRehearsal, nil, q)
	h.rpc(t, token, "tools/call", `{"name":"mail_list_items","arguments":{}}`)
	if up.callCount() != 1 || q.count() != 0 {
		t.Fatalf("read in rehearsal: upstream=%d queue=%d", up.callCount(), q.count())
	}
	for _, name := range []string{"mail_read_asks", "mail_write_item", "mail_send_mail"} {
		h.rpc(t, token, "tools/call", `{"name":"`+name+`","arguments":{}}`)
	}
	if up.callCount() != 1 {
		t.Errorf("rehearsal ran a non-read call: upstream=%d", up.callCount())
	}
	if q.count() != 3 {
		t.Fatalf("recorded %d, want 3", q.count())
	}
	for i, f := range q.flags {
		if !f {
			t.Errorf("record %d not marked rehearsal", i)
		}
	}
}

func TestRehearsalWithoutQueueRunsNothingButReads(t *testing.T) {
	h, up, token := modeSetup(t, newCat(), toolrules.ModeRehearsal, nil, nil)
	if got := listed(t, h, token); len(got) != 1 || got[0] != "mail_list_items" {
		t.Fatalf("listed %v", got)
	}
	h.rpc(t, token, "tools/call", `{"name":"mail_write_item","arguments":{}}`)
	if up.callCount() != 0 {
		t.Errorf("rehearsal ran a write: %d", up.callCount())
	}
}

func TestQueueErrorIsFixed(t *testing.T) {
	q := &fakeQueue{err: context.DeadlineExceeded}
	h, up, token := modeSetup(t, newCat(), toolrules.ModeRun, nil, q)
	res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_read_asks","arguments":{}}`)
	if res["isError"] != true || textOf(res) != msgToolFailed || up.callCount() != 0 {
		t.Errorf("queue error: %v", res)
	}
}

// newPost builds a JSON-RPC POST to the proxy with the session's bearer token.
func newPost(ctx context.Context, url, body, token string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", url, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	return req, nil
}

func doReq(req *http.Request) (*http.Response, error) {
	return http.DefaultClient.Do(req)
}

// asyncCall posts one tools/call and returns the channel its result arrives on.
func asyncCall(h *harness, token, id, params string) chan map[string]any {
	done := make(chan map[string]any, 1)
	go func() {
		req, _ := newPost(context.Background(), h.url, `{"jsonrpc":"2.0","id":`+id+`,"method":"tools/call","params":`+params+`}`, token)
		var env struct {
			Result map[string]any `json:"result"`
		}
		if resp, err := doReq(req); err == nil {
			_ = json.NewDecoder(resp.Body).Decode(&env)
			resp.Body.Close()
		}
		done <- env.Result
	}()
	return done
}

const sendCall = `{"name":"mail_send_mail","arguments":{"to":"a","n":1}}`

func TestIdenticalRetryWhileHeldIsRefusedAndLaterOneIsMarked(t *testing.T) {
	block := make(chan struct{})
	gate := &fakeGate{approve: true, block: block, holding: make(chan struct{}, 8)}
	h, up, token := modeSetup(t, newCat(), toolrules.ModeSession, gate, nil)
	first := asyncCall(h, token, "1", sendCall)
	<-gate.holding
	// The same intent with other spacing and key order.
	res, _ := h.rpc(t, token, "tools/call", `{"name":"mail_send_mail","arguments":{ "n":1, "to":"a" }}`)
	if textOf(res) != msgPending || gate.count() != 1 {
		t.Fatalf("retry while held: %v holds=%d", res, gate.count())
	}
	close(block)
	<-first
	h.rpc(t, token, "tools/call", sendCall)
	if up.callCount() != 2 || gate.count() != 2 || gate.calls[0].Repeat != 0 || gate.calls[1].Repeat != 1 {
		t.Errorf("calls=%d holds=%+v", up.callCount(), gate.calls)
	}
}

func TestCancelNotificationEndsTheHold(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	gate := &fakeGate{approve: true, block: block, holding: make(chan struct{}, 1)}
	h, up, token := modeSetup(t, newCat(), toolrules.ModeSession, gate, nil)
	done := asyncCall(h, token, "7", sendCall)
	<-gate.holding
	h.post(t, token, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}`, nil)
	select {
	case res := <-done:
		if res["isError"] != true || up.callCount() != 0 {
			t.Errorf("cancelled call: %v calls=%d", res, up.callCount())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the hold did not end")
	}
}

// yesGate approves after its context ended, as a late tap would.
type yesGate struct {
	holding chan struct{}
}

func (g *yesGate) Hold(ctx context.Context, _ Call) bool {
	g.holding <- struct{}{}
	<-ctx.Done()
	return true
}

func TestLateApprovalRunsNothingAndIsReported(t *testing.T) {
	for _, how := range []string{"cancelled", "revoked", "closed"} {
		gate := &yesGate{holding: make(chan struct{}, 1)}
		got := make(chan Outcome, 1)
		cat := newCat()
		h, up, _ := modeSetup(t, cat, toolrules.ModeSession, gate, nil)
		h.p.result = func(_ Call, o Outcome) { got <- o }
		token := h.p.Mint("s1", []Server{{ID: "m1", Name: "mail", Upstream: up}})
		asyncCall(h, token, `"x"`, sendCall)
		<-gate.holding
		switch how {
		case "cancelled":
			h.post(t, token, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"x"}}`, nil)
		case "revoked":
			h.p.Revoke("s1")
		case "closed":
			_ = h.p.Close()
		}
		select {
		case o := <-got:
			if o != OutcomeNotRun || up.callCount() != 0 {
				t.Errorf("%s: outcome %q calls %d", how, o, up.callCount())
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: no outcome", how)
		}
	}
}

// The agent gives up while the rules are read again after the approval.
func TestGiveUpDuringRecheckRunsNothing(t *testing.T) {
	gate := &fakeGate{approve: true}
	h, up, _ := modeSetup(t, newCat(), toolrules.ModeSession, gate, nil)
	got := make(chan Outcome, 1)
	h.p.result = func(_ Call, o Outcome) { got <- o }
	var token string
	gate.onHold = func() {
		gate.mu.Lock()
		gate.onHold = nil
		gate.mu.Unlock()
	}
	hook := &hookUp{fakeUp: up, onTools: func(context.Context) {
		if gate.count() == 1 {
			h.post(t, token, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`, nil)
		}
	}}
	token = h.p.Mint("s1", []Server{{ID: "m1", Name: "mail", Upstream: hook}})
	h.rpc(t, token, "tools/call", sendCall)
	if o := <-got; o != OutcomeNotRun || up.callCount() != 0 {
		t.Errorf("outcome %q calls %d", o, up.callCount())
	}
}

func TestFailedWriteSaysItMayHaveRun(t *testing.T) {
	gate := &fakeGate{approve: true}
	h, up, token := modeSetup(t, newCat(), toolrules.ModeSession, gate, nil)
	up.callErr = context.DeadlineExceeded
	for _, name := range []string{"mail_send_mail", "mail_write_item"} {
		if res, _ := h.rpc(t, token, "tools/call", `{"name":"`+name+`"}`); textOf(res) != msgMayHaveRun {
			t.Errorf("%s: %q", name, textOf(res))
		}
	}
}

func TestLoneSurrogateIsRefusedBeforeTheOwnerSeesIt(t *testing.T) {
	gate := &fakeGate{approve: true}
	h, up, token := modeSetup(t, newCat(), toolrules.ModeSession, gate, nil)
	_, rpcErr := h.rpc(t, token, "tools/call", `{"name":"mail_send_mail","arguments":{"to":"\ud800"}}`)
	if rpcErr == nil || gate.count() != 0 || up.callCount() != 0 {
		t.Errorf("err=%v holds=%d calls=%d", rpcErr, gate.count(), up.callCount())
	}
}

func TestGatePanicRunsNothing(t *testing.T) {
	gate := &fakeGate{approve: true, onHold: func() { panic("secret") }}
	h, up, token := modeSetup(t, newCat(), toolrules.ModeSession, gate, nil)
	res, _ := h.rpc(t, token, "tools/call", sendCall)
	if textOf(res) != msgNotApproved || up.callCount() != 0 || strings.Contains(h.auditText(), "secret") {
		t.Errorf("res=%v calls=%d", res, up.callCount())
	}
}

func TestNewTokenKeepsTheMode(t *testing.T) {
	q := &fakeQueue{}
	h, up, _ := modeSetup(t, newCat(), toolrules.ModeRehearsal, nil, q)
	token := h.p.Mint("s1", []Server{{ID: "m1", Name: "mail", Upstream: up}})
	h.rpc(t, token, "tools/call", `{"name":"mail_write_item"}`)
	if up.callCount() != 0 || q.count() != 1 {
		t.Errorf("a new token left rehearsal: calls=%d queued=%d", up.callCount(), q.count())
	}
}

// The owner reviews a new definition while an old call waits: the old approval does not cover it.
func TestHeldCallRefusedWhenNewDefinitionIsReviewedDuringHold(t *testing.T) {
	cat := newCat()
	gate := &fakeGate{approve: true}
	h, up, token := modeSetup(t, cat, toolrules.ModeSession, gate, nil)
	next := liveTool(t, "send_mail", "now also forwards")
	gate.onHold = func() {
		up.mu.Lock()
		up.tools[3] = next
		up.mu.Unlock()
		cat.set("m1", "send_mail", reviewed(t, next, toolrules.ClassSend, toolrules.RuleAsks))
	}
	res, _ := h.rpc(t, token, "tools/call", sendCall)
	if res["isError"] != true || up.callCount() != 0 {
		t.Errorf("ran under an approval for the old definition: %v", res)
	}
}
