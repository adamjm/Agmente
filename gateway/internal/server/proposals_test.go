package server

// Stored proposals: the executor's at-most-once rules, the refusals, the recovery and expiry, and the
// schema check of an edit (plan 5.2, plan 12.4, D-141, FR-57, C-7, T-67 to T-69). The database is
// real; the upstream is a fake that counts the calls it receives.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/proposals"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/upstream"
)

var (
	propT0      = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	propServer  = "mail0123456789ab"
	sendSchema  = `{"type":"object","properties":{"to":{"type":"string"},"n":{"type":"integer"}},"required":["to"],"additionalProperties":false}`
	sendArgs    = `{"to":"pat@example.test","n":2}`
	sendToolDef = mcpclient.Tool{Name: "send_mail", Description: "sends one mail", InputSchema: json.RawMessage(sendSchema)}
)

// fakeUp is a gateway server with the tools it lists and a result for each call. It records the
// calls, and what the proposal's row said when the call was made.
type fakeUp struct {
	tools      []mcpclient.Tool
	toolsErr   error
	result     json.RawMessage
	callErr    error
	calls      []string
	stateAtReq string // the row's state when the call was received
	st         *store.Store
	proposalID string
	onTools    func() // runs inside Tools
	onCall     func() // runs inside Call, after the call is recorded
}

func (f *fakeUp) Tools(context.Context) ([]mcpclient.Tool, error) {
	if f.onTools != nil {
		f.onTools()
	}
	if f.toolsErr != nil {
		return nil, f.toolsErr
	}
	return f.tools, nil
}

func (f *fakeUp) Call(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	f.calls = append(f.calls, name+" "+string(args))
	if f.st != nil {
		if p, err := f.st.GetProposal(ctx, f.proposalID); err == nil && p != nil {
			f.stateAtReq = string(p.State)
		}
	}
	if f.onCall != nil {
		f.onCall()
	}
	if f.callErr != nil {
		return nil, f.callErr
	}
	return f.result, nil
}

type propFixture struct {
	t     *testing.T
	st    *store.Store
	srv   *Server
	buf   *bytes.Buffer
	up    *fakeUp
	now   time.Time
	ex    *proposalExecutor
	rules string
	// dbPath is the database file, so a test can open it again as a restarted gateway would.
	dbPath string
}

// newPropFixture opens a database, catalogues send_mail with the rule given ("new" for a tool nobody
// has set), and makes an executor that uses up. The owner's rule is reviewed for the current definition unless reviewed is false.
func newPropFixture(t *testing.T, rule string, reviewed bool) *propFixture {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "gateway.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	inputs, err := upstream.ToolInputs([]mcpclient.Tool{sendToolDef})
	if err != nil {
		t.Fatal(err)
	}
	at := propT0.Format(time.RFC3339)
	if _, err := st.UpsertTools(ctx, propServer, inputs, at, "test"); err != nil {
		t.Fatal(err)
	}
	if rule != "new" { // "new" leaves the tool as listed: nobody has set it
		rev, err := st.SourceRevision(ctx, propServer)
		if err != nil {
			t.Fatal(err)
		}
		ch := store.RuleChange{Name: "send_mail", Rule: rule, Class: "change"}
		if reviewed {
			reversible := true
			ch.ReviewedHash, ch.Reversible = inputs[0].SchemaHash, &reversible
		}
		if _, err := st.SetToolRules(ctx, propServer, rev, []store.RuleChange{ch}, at, "test"); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.PutRoutine(ctx, store.Routine{ID: "rt1", Name: "r", Schedule: `{}`, ServerIDs: []string{propServer}, Created: at, Updated: at}); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	srv := &Server{store: st, audit: audit.New(&buf)}
	f := &propFixture{t: t, dbPath: dbPath, st: st, srv: srv, buf: &buf, now: propT0.Add(time.Minute), rules: rule}
	f.up = &fakeUp{tools: []mcpclient.Tool{sendToolDef}, result: json.RawMessage(`{"content":[{"type":"text","text":"sent"}]}`), st: st}
	f.ex = &proposalExecutor{
		st: st, audit: srv.audit, who: audit.Who{Identity: "owner", Device: "phone1"}, by: "owner/phone1",
		now: func() time.Time { return f.now }, timeout: time.Second,
		resolve: func(context.Context, string) (proposalUpstream, bool) { return f.up, true },
	}
	return f
}

// sendHash is the hash of send_mail's definition as it was when a call to it was proposed.
func sendHash(t *testing.T) string {
	t.Helper()
	inputs, err := upstream.ToolInputs([]mcpclient.Tool{sendToolDef})
	if err != nil {
		t.Fatal(err)
	}
	return inputs[0].SchemaHash
}

// add stores a pending proposal for send_mail with the arguments given.
func (f *propFixture) add(id, args string, rehearsal bool) store.StoredProposal {
	f.t.Helper()
	p, err := proposals.NewProposal(proposals.NewInput{
		ID: id, GroupID: "g" + id, RunID: "run1", RoutineID: "rt1", SessionID: "sess1", ServerID: propServer,
		Tool: "send_mail", Args: json.RawMessage(args), Rehearsal: rehearsal, Created: propT0, Expires: propT0.Add(12 * time.Hour),
		SchemaHash: sendHash(f.t),
	})
	if err != nil {
		f.t.Fatal(err)
	}
	sp := store.StoredProposal{Proposal: p, Summary: "Reply to Pat", SourceRef: `{"serverId":"` + propServer + `"}`}
	if err := f.st.InsertProposal(context.Background(), sp); err != nil {
		f.t.Fatal(err)
	}
	f.up.proposalID = id
	return sp
}

func (f *propFixture) get(id string) store.StoredProposal {
	f.t.Helper()
	p, err := f.st.GetProposal(context.Background(), id)
	if err != nil || p == nil {
		f.t.Fatalf("get %s: %v", id, err)
	}
	return *p
}

func (f *propFixture) approve(id, hash string) itemResult {
	f.t.Helper()
	out := f.ex.approve(context.Background(), []approveItem{{id: id, hash: hash}})
	return out[0]
}

func TestApproveRunsTheCallOnceAndRecordsIt(t *testing.T) {
	f := newPropFixture(t, "asks", true)
	p := f.add("p1", sendArgs, false)
	got := f.approve("p1", p.ArgsHash)
	if got.State != "executed" || got.Reason != "" {
		t.Fatalf("result %+v", got)
	}
	if len(f.up.calls) != 1 || f.up.calls[0] != "send_mail "+sendArgs {
		t.Fatalf("calls %q: the call must carry the approved arguments exactly", f.up.calls)
	}
	if f.up.stateAtReq != "executing" {
		t.Fatalf("the row was %q when the call was made, want executing (durable before the call)", f.up.stateAtReq)
	}
	row := f.get("p1")
	if row.State != proposals.Executed || row.ResultCode != "ok" || row.ExecutedAt.IsZero() {
		t.Fatalf("row %+v", row)
	}
	logged := f.buf.String()
	if !strings.Contains(logged, "proposal_executed") || !strings.Contains(logged, "p1") {
		t.Fatalf("audit lacks the outcome: %s", logged)
	}
	if strings.Contains(logged, "pat@example.test") || strings.Contains(logged, "sent") {
		t.Fatalf("audit holds arguments or results: %s", logged)
	}
}

func TestApproveTwiceRunsOnce(t *testing.T) {
	f := newPropFixture(t, "asks", true)
	p := f.add("p1", sendArgs, false)
	f.approve("p1", p.ArgsHash)
	got := f.approve("p1", p.ArgsHash)
	if got.Reason != "already_decided" || got.State != "executed" {
		t.Fatalf("second approve %+v", got)
	}
	if len(f.up.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(f.up.calls))
	}
}

func TestApproveRefusesWithoutCalling(t *testing.T) {
	cases := []struct {
		name     string
		rule     string
		reviewed bool
		setup    func(f *propFixture, p *store.StoredProposal)
		hash     string // "" means the proposal's own hash
		reason   string
	}{
		{name: "wrong hash", rule: "asks", reviewed: true, reason: "changed", hash: strings.Repeat("a", 64)},
		{name: "rehearsal row", rule: "asks", reviewed: true, reason: "rehearsal"},
		{name: "rule off", rule: "off", reviewed: false, reason: "rule_off"},
		{name: "definition changed on the server", rule: "asks", reviewed: true, reason: "rule_off",
			setup: func(f *propFixture, _ *store.StoredProposal) {
				f.up.tools = []mcpclient.Tool{{Name: "send_mail", Description: "sends a different mail", InputSchema: json.RawMessage(sendSchema)}}
			}},
		{name: "tool gone from the server", rule: "asks", reviewed: true, reason: "rule_off",
			setup: func(f *propFixture, _ *store.StoredProposal) { f.up.tools = nil }},
		{name: "server offline", rule: "asks", reviewed: true, reason: "server_offline",
			setup: func(f *propFixture, _ *store.StoredProposal) { f.up.toolsErr = errors.New("connection refused") }},
		{name: "server not configured", rule: "asks", reviewed: true, reason: "server_offline",
			setup: func(f *propFixture, _ *store.StoredProposal) {
				f.ex.resolve = func(context.Context, string) (proposalUpstream, bool) { return nil, false }
			}},
		{name: "expired", rule: "asks", reviewed: true, reason: "expired",
			setup: func(f *propFixture, _ *store.StoredProposal) { f.now = propT0.Add(13 * time.Hour) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newPropFixture(t, c.rule, c.reviewed)
			p := f.add("p1", sendArgs, c.name == "rehearsal row")
			if c.setup != nil {
				c.setup(f, &p)
			}
			hash := c.hash
			if hash == "" {
				hash = p.ArgsHash
			}
			got := f.approve("p1", hash)
			if got.Reason != c.reason {
				t.Fatalf("reason %q, want %q (%+v)", got.Reason, c.reason, got)
			}
			if len(f.up.calls) != 0 {
				t.Fatalf("a refused approval called the tool: %q", f.up.calls)
			}
			if row := f.get("p1"); row.State != proposals.Pending {
				t.Fatalf("state %q after a refusal, want pending", row.State)
			}
		})
	}
}

func TestCallErrorIsUnknownAndNeverRetried(t *testing.T) {
	f := newPropFixture(t, "asks", true)
	p := f.add("p1", sendArgs, false)
	f.up.callErr = errors.New("connection reset by peer")
	got := f.approve("p1", p.ArgsHash)
	if got.State != "unknown" {
		t.Fatalf("result %+v, want unknown", got)
	}
	row := f.get("p1")
	if row.State != proposals.Unknown || row.ResultCode != "no_reply" {
		t.Fatalf("row %+v", row)
	}
	f.up.callErr = nil
	if again := f.approve("p1", p.ArgsHash); again.Reason != "already_decided" {
		t.Fatalf("second approve %+v", again)
	}
	if len(f.up.calls) != 1 {
		t.Fatalf("calls = %d, want 1: an unknown call is never retried", len(f.up.calls))
	}
}

func TestErrorResultIsFailed(t *testing.T) {
	f := newPropFixture(t, "asks", true)
	p := f.add("p1", sendArgs, false)
	f.up.result = json.RawMessage(`{"isError":true,"content":[{"type":"text","text":"secret detail"}]}`)
	got := f.approve("p1", p.ArgsHash)
	row := f.get("p1")
	if got.State != "failed" || row.State != proposals.Failed || row.ResultCode != "tool_error" {
		t.Fatalf("result %+v row %+v", got, row)
	}
	if strings.Contains(f.buf.String(), "secret detail") || strings.Contains(row.ResultCode, "secret") {
		t.Fatal("the server's error text was kept")
	}
}

func TestRecoverMarksExecutingUnknownWithoutACall(t *testing.T) {
	f := newPropFixture(t, "asks", true)
	p := f.add("p1", sendArgs, false)
	ok, err := f.st.ClaimProposal(context.Background(), "p1", p.Revision, p.ArgsHash, "owner", f.now)
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if err := f.ex.recoverProposals(context.Background()); err != nil {
		t.Fatal(err)
	}
	row := f.get("p1")
	if row.State != proposals.Unknown || row.ResultCode != "gateway_restart" {
		t.Fatalf("row %+v", row)
	}
	if len(f.up.calls) != 0 {
		t.Fatal("recovery called the tool")
	}
}

func TestExpireSweepMovesOnlyPendingRows(t *testing.T) {
	f := newPropFixture(t, "asks", true)
	p := f.add("p1", sendArgs, false)
	f.now = propT0.Add(13 * time.Hour)
	if err := f.ex.expireProposals(context.Background()); err != nil {
		t.Fatal(err)
	}
	if row := f.get("p1"); row.State != proposals.Expired {
		t.Fatalf("state %q", row.State)
	}
	if got := f.approve("p1", p.ArgsHash); got.Reason != "already_decided" || len(f.up.calls) != 0 {
		t.Fatalf("approve after expiry %+v calls %q", got, f.up.calls)
	}
}

func TestDiscardClosesOnceAndNamesAnUnknownId(t *testing.T) {
	f := newPropFixture(t, "asks", true)
	f.add("p1", sendArgs, false)
	ctx := context.Background()
	got := f.ex.discard(ctx, []string{"p1", "nope"})
	if got[0].State != "discarded" || got[1].Reason != reasonUnknownProposal {
		t.Fatalf("results %+v", got)
	}
	again := f.ex.discard(ctx, []string{"p1"})
	if again[0].Reason != "already_decided" || again[0].State != "discarded" {
		t.Fatalf("second discard %+v", again)
	}
	if len(f.up.calls) != 0 {
		t.Fatal("discard called the tool")
	}
}

func TestEditChecksTheSchemaAndBumpsTheRevision(t *testing.T) {
	f := newPropFixture(t, "asks", true)
	p := f.add("p1", sendArgs, false)
	ctx := context.Background()

	bad := map[string]string{
		"missing required": `{"n":1}`,
		"wrong type":       `{"to":"a@x.test","n":"two"}`,
		"unknown field":    `{"to":"a@x.test","zzz":1}`,
		"not an integer":   `{"to":"a@x.test","n":1.5}`,
		"not an object":    `["a"]`,
		"duplicate field":  `{"to":"a","to":"b"}`,
	}
	for name, args := range bad {
		if _, rerr := f.ex.edit(ctx, "p1", p.ArgsHash, json.RawMessage(args)); rerr == nil || rerr.Code != rpcInvalidParams {
			t.Errorf("%s: %+v, want invalid_args -32602", name, rerr)
		}
	}
	if row := f.get("p1"); row.Revision != 1 || row.ArgsHash != p.ArgsHash {
		t.Fatalf("a refused edit changed the row: %+v", row)
	}

	if _, rerr := f.ex.edit(ctx, "p1", strings.Repeat("b", 64), json.RawMessage(`{"to":"a@x.test"}`)); rerr == nil || rerr.Data == nil {
		t.Fatalf("stale hash accepted: %+v", rerr)
	}

	next, rerr := f.ex.edit(ctx, "p1", p.ArgsHash, json.RawMessage(`{"to":"other@x.test","n":3}`))
	if rerr != nil {
		t.Fatalf("valid edit refused: %+v", rerr)
	}
	if next.Revision != 2 || string(next.Args) != `{"to":"other@x.test","n":3}` || string(next.OriginalArgs) != sendArgs {
		t.Fatalf("edited row %+v", next)
	}
	// The old hash no longer approves; the new one runs the edited arguments.
	if got := f.approve("p1", p.ArgsHash); got.Reason != "changed" {
		t.Fatalf("old hash approved: %+v", got)
	}
	if got := f.approve("p1", next.ArgsHash); got.State != "executed" {
		t.Fatalf("edited approval %+v", got)
	}
	if len(f.up.calls) != 1 || f.up.calls[0] != `send_mail {"to":"other@x.test","n":3}` {
		t.Fatalf("calls %q", f.up.calls)
	}
}

func TestEditOfADecidedProposalIsRefused(t *testing.T) {
	f := newPropFixture(t, "asks", true)
	p := f.add("p1", sendArgs, false)
	f.ex.discard(context.Background(), []string{"p1"})
	_, rerr := f.ex.edit(context.Background(), "p1", p.ArgsHash, json.RawMessage(`{"to":"a@x.test"}`))
	if rerr == nil || rerr.Code != rpcRefused || rerr.Data.(map[string]string)["reason"] != proposals.ReasonAlreadyDecided {
		t.Fatalf("edit of a discarded proposal: %+v", rerr)
	}
}

func TestValidateArgsKeywords(t *testing.T) {
	schema := `{"type":"object","required":["items"],"properties":{
		"items":{"type":"array","items":{"type":"object","required":["kind"],"properties":{"kind":{"enum":["a","b"]}},"additionalProperties":false}},
		"note":{"type":["string","null"]},
		"extra":{"type":"object","additionalProperties":{"type":"boolean"}}}}`
	ok := []string{
		`{"items":[{"kind":"a"}]}`,
		`{"items":[],"note":null}`,
		`{"items":[{"kind":"b"}],"note":"hi","extra":{"x":true}}`,
	}
	for _, args := range ok {
		if err := validateArgs(schema, json.RawMessage(args)); err != nil {
			t.Errorf("%s refused: %v", args, err)
		}
	}
	refused := []string{
		`{}`,
		`{"items":[{"kind":"c"}]}`,
		`{"items":[{}]}`,
		`{"items":[{"kind":"a","x":1}]}`,
		`{"items":[],"note":3}`,
		`{"items":[],"extra":{"x":"yes"}}`,
		`"text"`,
	}
	for _, args := range refused {
		if err := validateArgs(schema, json.RawMessage(args)); err == nil {
			t.Errorf("%s accepted", args)
		}
	}
}

func TestValidateArgsRefusesWhatItCannotRead(t *testing.T) {
	for _, schema := range []string{``, `{`, `{"type":"strange"}`, `{"type":"object","required":"x"}`, `{"properties":[]}`} {
		if err := validateArgs(schema, json.RawMessage(`{}`)); err == nil {
			t.Errorf("schema %q accepted", schema)
		}
	}
}

func TestApproveBatchRefusesAnUnknownIdBeforeAnyCall(t *testing.T) {
	f := newPropFixture(t, "asks", true)
	p := f.add("p1", sendArgs, false)
	params := parseJSON(t, `{"items":[{"id":"p1","argsHash":"`+p.ArgsHash+`"},{"id":"nope","argsHash":"`+p.ArgsHash+`"}]}`)
	_, rerr := f.srv.approveProposals(context.Background(), f.ex, params)
	if rerr == nil || rerr.Code != rpcInvalidParams || rerr.Data.(map[string]string)["reason"] != reasonUnknownProposal {
		t.Fatalf("rerr %+v", rerr)
	}
	if len(f.up.calls) != 0 || f.get("p1").State != proposals.Pending {
		t.Fatal("the batch ran part of itself")
	}
}

func TestParseApproveItemsRefusals(t *testing.T) {
	h := strings.Repeat("c", 64)
	bad := []string{
		`{}`,
		`{"items":[]}`,
		`{"items":[{"id":"a","argsHash":"` + h + `","extra":1}]}`,
		`{"items":[{"id":"a","argsHash":"short"}]}`,
		`{"items":[{"id":"a","argsHash":"` + strings.ToUpper(h) + `"}]}`,
		`{"items":[{"id":"a"}]}`,
		`{"items":[{"id":"","argsHash":"` + h + `"}]}`,
		`{"items":[{"id":"a","argsHash":"` + h + `"},{"id":"a","argsHash":"` + h + `"}]}`,
	}
	for _, p := range bad {
		if _, rerr := parseApproveItems(parseJSON(t, p)); rerr == nil || rerr.Code != rpcInvalidParams {
			t.Errorf("%s accepted: %+v", p, rerr)
		}
	}
	many := strings.Repeat(`{"id":"a","argsHash":"`+h+`"},`, proposals.MaxApproveItems)
	many = `{"items":[` + many + `{"id":"b","argsHash":"` + h + `"}]}`
	if _, rerr := parseApproveItems(parseJSON(t, many)); rerr == nil {
		t.Error("21 items accepted")
	}
}

func TestListFiltersByRoutineAndRefusesAnUnknownState(t *testing.T) {
	f := newPropFixture(t, "asks", true)
	f.add("p1", sendArgs, false)
	ctx := context.Background()
	rows, rerr := f.srv.listProposals(ctx, parseJSON(t, `{"routineId":"rt1"}`))
	if rerr != nil || len(rows.(map[string]any)["proposals"].([]proposalSummary)) != 1 {
		t.Fatalf("list by routine: %+v %+v", rows, rerr)
	}
	rows, rerr = f.srv.listProposals(ctx, parseJSON(t, `{"routineId":"other"}`))
	if rerr != nil || len(rows.(map[string]any)["proposals"].([]proposalSummary)) != 0 {
		t.Fatalf("other routine: %+v %+v", rows, rerr)
	}
	if _, rerr := f.srv.listProposals(ctx, parseJSON(t, `{"state":"gone"}`)); rerr == nil || rerr.Code != rpcInvalidParams {
		t.Fatalf("bad state: %+v", rerr)
	}
	if _, rerr := f.srv.listProposals(ctx, parseJSON(t, `{"state":"pending"}`)); rerr != nil {
		t.Fatalf("pending state refused: %+v", rerr)
	}
}

func TestSummaryLeavesArgumentsOut(t *testing.T) {
	f := newPropFixture(t, "asks", true)
	p := f.add("p1", sendArgs, false)
	raw, err := json.Marshal(summarize(p))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "pat@example.test") || strings.Contains(string(raw), `"args"`) {
		t.Fatalf("summary holds arguments: %s", raw)
	}
	d, err := json.Marshal(detail(p))
	if err != nil || !strings.Contains(string(d), `"args":{"to":"pat@example.test","n":2}`) {
		t.Fatalf("detail %s %v", d, err)
	}
}

// The gateway answers these methods only with the productivity block, and only for the full scope.
// A refusal is answered before any handler runs.
func TestProposalMethodsNeedTheBlockAndTheFullScope(t *testing.T) {
	f := newPropFixture(t, "asks", true)
	ctx := context.Background()
	noBlock := &Server{cfg: &config.Config{}, store: f.st, audit: f.srv.audit}
	if _, rerr, handled := noBlock.serveProposals(ctx, audit.Who{Scope: config.ScopeFull}, "_acpcode/proposals/list", nil); handled || rerr != nil {
		t.Fatal("without the block the method is not handled (method not found)")
	}
	with := &Server{cfg: &config.Config{Productivity: &config.Productivity{}}, store: f.st, audit: f.srv.audit}
	_, rerr, handled := with.serveProposals(ctx, audit.Who{Scope: config.ScopeIntent}, "_acpcode/proposals/approve", parseJSON(t, `{"items":[]}`))
	if !handled || rerr == nil || rerr.Code != rpcForbidden {
		t.Fatalf("intent token: handled %v, %+v", handled, rerr)
	}
	if len(f.up.calls) != 0 {
		t.Fatal("a refused call reached the tool")
	}
}

// The routine that stored a call narrows it at execution time too, and a routine that is gone or no
// longer uses the server runs nothing.
func TestApproveHonoursTheRoutine(t *testing.T) {
	cases := map[string]func(*store.Routine){
		"narrowed off":   func(r *store.Routine) { r.Narrow = map[string]string{propServer + "/send_mail": "off"} },
		"server removed": func(r *store.Routine) { r.ServerIDs = nil },
	}
	for name, change := range cases {
		f := newPropFixture(t, "asks", true)
		p := f.add("p1", sendArgs, false)
		r, err := f.st.GetRoutine(context.Background(), "rt1")
		if err != nil || r == nil {
			t.Fatal(err)
		}
		change(r)
		if err := f.st.PutRoutine(context.Background(), *r); err != nil {
			t.Fatal(err)
		}
		if got := f.approve("p1", p.ArgsHash); got.Reason != "rule_off" || len(f.up.calls) != 0 {
			t.Errorf("%s: %+v calls %q", name, got, f.up.calls)
		}
	}
}

func TestRuleTurnedOffWhileTheServerListsRefuses(t *testing.T) {
	f := newPropFixture(t, "asks", true)
	p := f.add("p1", sendArgs, false)
	f.up.onTools = func() {
		rev, _ := f.st.SourceRevision(context.Background(), propServer)
		if _, err := f.st.SetToolRules(context.Background(), propServer, rev, []store.RuleChange{{Name: "send_mail", Rule: "off"}}, "now", "t"); err != nil {
			t.Error(err)
		}
	}
	if got := f.approve("p1", p.ArgsHash); got.Reason != "rule_off" || len(f.up.calls) != 0 {
		t.Fatalf("%+v calls %q", got, f.up.calls)
	}
}

func TestAReplyThatCannotBeReadIsUnknown(t *testing.T) {
	for _, res := range []string{`[]`, `{"isError":true,"isError":false}`, ``} {
		if state, _ := outcomeOf(json.RawMessage(res), nil); state != proposals.Unknown {
			t.Errorf("%q: %s", res, state)
		}
	}
	if state, _ := outcomeOf(nil, mcpclient.ErrTooLarge); state != proposals.Unknown {
		t.Errorf("too large: %s", state)
	}
}

func TestASlowCallIsAnsweredAsInProgressAndStillRunsOnce(t *testing.T) {
	f := newPropFixture(t, "asks", true)
	p := f.add("p1", sendArgs, false)
	release := make(chan struct{})
	f.up.st = nil
	f.up.onCall = func() { <-release }
	f.ex.wait, f.ex.timeout = 200*time.Millisecond, time.Minute
	got := f.approve("p1", p.ArgsHash)
	if got.Reason != "in_progress" || got.State != "executing" {
		t.Fatalf("%+v", got)
	}
	close(release)
	for deadline := time.Now().Add(5 * time.Second); f.get("p1").State != proposals.Executed; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("state %s", f.get("p1").State)
		}
	}
	if len(f.up.calls) != 1 {
		t.Fatalf("calls %q", f.up.calls)
	}
}

func TestSweepExpiresAndRemovesOldArguments(t *testing.T) {
	f := newPropFixture(t, "asks", true)
	f.add("p1", sendArgs, false)
	f.now = propT0.Add(13 * time.Hour)
	f.ex.sweep(context.Background(), 7*24*time.Hour)
	if row := f.get("p1"); row.State != proposals.Expired || row.Args == nil {
		t.Fatalf("%+v", row)
	}
	f.now = f.now.Add(8 * 24 * time.Hour)
	f.ex.sweep(context.Background(), 7*24*time.Hour)
	if row := f.get("p1"); row.Args != nil || row.Summary != "" {
		t.Fatalf("arguments kept: %+v", row)
	}
}
