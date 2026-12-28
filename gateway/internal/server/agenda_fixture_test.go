package server

// Shared fixture for the productivity read and act tests (refresh_test.go, agenda_api_test.go). The
// database is real; each gateway server is a fake upstream that records the tools it is asked to call.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/mapping"
	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/upstream"
)

// agendaUp is a fake gateway MCP server. results and errs are keyed by tool name; calls records every
// tools/call it receives, as "name args".
type agendaUp struct {
	tools    []mcpclient.Tool
	toolsErr error
	results  map[string]json.RawMessage
	errs     map[string]error
	calls    []string
	args     []string
}

func (u *agendaUp) Tools(context.Context) ([]mcpclient.Tool, error) {
	if u.toolsErr != nil {
		return nil, u.toolsErr
	}
	return u.tools, nil
}

func (u *agendaUp) Call(_ context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	u.calls = append(u.calls, name)
	u.args = append(u.args, string(args))
	if err := u.errs[name]; err != nil {
		return nil, err
	}
	return u.results[name], nil
}

const (
	agendaServer = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	agendaOther  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

var agendaSchema = json.RawMessage(`{"type":"object","properties":{}}`)

// agendaFixture is a gateway with a productivity block, two servers and a clock at 09:00 on
// 24 December 2026 in London.
type agendaFixture struct {
	t        *testing.T
	st       *store.Store
	path     string // the database file; restart reopens it
	stateDir string
	s        *Server
	buf      *bytes.Buffer
	loc      *time.Location
	now      time.Time
	ups      map[string]*agendaUp
	maps     map[string]mapping.Mapping
	pc       *config.Productivity
}

// agendaMapping maps list_events, list_tasks, create_task (task_add) and complete_task (task_done).
func agendaMapping() mapping.Mapping {
	return mapping.Mapping{
		Events: &mapping.Read{Tool: "list_events", Args: map[string]any{"start": "{from}", "end": "{to}"}, List: "events",
			Fields: map[string]string{"id": "id", "title": "summary", "start": "start", "end": "end"}},
		Tasks: &mapping.Read{Tool: "list_tasks", List: "tasks",
			Fields: map[string]string{"id": "id", "title": "title", "due": "due", "done": "done"}},
		Writes: map[string]mapping.Write{
			"task_add":  {Tool: "create_task", Args: map[string]any{"title": "{title}", "due": "{due}"}},
			"task_done": {Tool: "complete_task", Args: map[string]any{"id": "{id}"}},
		},
	}
}

func newAgendaFixture(t *testing.T) *agendaFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gateway.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	loc, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	f := &agendaFixture{t: t, st: st, path: path, stateDir: t.TempDir(), buf: &buf, loc: loc, now: time.Date(2026, 12, 24, 9, 0, 0, 0, loc),
		ups: map[string]*agendaUp{}, maps: map[string]mapping.Mapping{},
		pc: &config.Productivity{Timezone: "Europe/London", WorkingStart: "09:00", WorkingEnd: "18:00", EarlyBefore: "08:30", RefreshSeconds: 900, ProposalRetentionDays: 7}}
	f.wire()
	t.Cleanup(func() { _ = f.st.Close() })
	return f
}

// wire builds the gateway's server and refresher over the fixture's store and upstreams. It holds
// the in-memory state (the act table among it), so restart calls it again to start with none.
func (f *agendaFixture) wire() {
	f.s = &Server{store: f.st, audit: audit.New(f.buf), rand: rand.Reader, cfg: &config.Config{StateDir: f.stateDir, Productivity: f.pc}}
	f.s.agenda = &refresher{
		st: f.st, audit: f.s.audit, now: func() time.Time { return f.now }, loc: f.loc, timeout: time.Second, maxAge: 900 * time.Second,
		resolve: func(_ context.Context, id string) (proposalUpstream, bool) {
			u, ok := f.ups[id]
			if !ok {
				return nil, false
			}
			return u, true
		},
		mappings: func(context.Context) (map[string]mapping.Mapping, error) { return f.maps, nil },
		name:     func(id string) string { return "server " + id[:4] },
	}
}

// restart stops the gateway and starts it again on the same database and the same upstreams. The
// in-memory state is new; only what was stored survives, as after a crash or a restart.
func (f *agendaFixture) restart() {
	f.t.Helper()
	if err := f.st.Close(); err != nil {
		f.t.Fatal(err)
	}
	f.reopen()
}

// reopen starts the gateway on the database as it is now, without closing it first.
func (f *agendaFixture) reopen() {
	f.t.Helper()
	st, err := store.Open(f.path)
	if err != nil {
		f.t.Fatal(err)
	}
	f.st = st
	f.wire()
}

// serve sets a server up: its tools, the owner's rule for each (rule, class), and its mapping.
// Every tool with a rule other than off is reviewed for the definition it has now.
func (f *agendaFixture) serve(id string, tools []mcpclient.Tool, rules map[string][2]string, m *mapping.Mapping) *agendaUp {
	f.t.Helper()
	ctx := context.Background()
	inputs, err := upstream.ToolInputs(tools)
	if err != nil {
		f.t.Fatal(err)
	}
	at := f.now.UTC().Format(time.RFC3339)
	if _, err := f.st.UpsertTools(ctx, id, inputs, at, "test"); err != nil {
		f.t.Fatal(err)
	}
	for _, in := range inputs {
		rc, ok := rules[in.Name]
		if !ok {
			continue
		}
		rev, err := f.st.SourceRevision(ctx, id)
		if err != nil {
			f.t.Fatal(err)
		}
		reversible := true
		ch := store.RuleChange{Name: in.Name, Rule: rc[0], Class: rc[1], ReviewedHash: in.SchemaHash, Reversible: &reversible}
		if _, err := f.st.SetToolRules(ctx, id, rev, []store.RuleChange{ch}, at, "test"); err != nil {
			f.t.Fatal(err)
		}
	}
	up := &agendaUp{tools: tools, results: map[string]json.RawMessage{}, errs: map[string]error{}}
	f.ups[id] = up
	if m != nil {
		f.maps[id] = *m
	}
	return up
}

// tool is a listed tool with the default schema.
func tool(name string) mcpclient.Tool {
	return mcpclient.Tool{Name: name, Description: name + " does a thing", InputSchema: agendaSchema}
}

// eventsResult is an MCP tools/call result with one event list in structuredContent.
const eventsResult = `{"structuredContent":{"events":[{"id":"e1","summary":"Design sync","start":"2026-12-24T10:00:00Z","end":"2026-12-24T11:00:00Z"}]}}`

// tasksResult is an MCP tools/call result with one open task due today.
const tasksResult = `{"structuredContent":{"tasks":[{"id":"t1","title":"Renew passport","due":"2026-12-24","done":false}]}}`
