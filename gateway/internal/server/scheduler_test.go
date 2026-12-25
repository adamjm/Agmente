package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/proposals"
	"acpcode/gateway/internal/proxy"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/toolrules"
)

// schedFixture is a server with a store, the productivity block and a fake workspace proxy handle.
// The scheduler's begin hook is replaced by a recorder, so no session starts.
type schedFixture struct {
	s     *Server
	db    *store.Store
	buf   *bytes.Buffer
	now   time.Time
	calls []string // slot of each begin call
	sc    *scheduler
}

func newSchedFixture(t *testing.T) *schedFixture {
	t.Helper()
	var buf bytes.Buffer
	db, err := store.Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := &Server{cfg: &config.Config{StateDir: t.TempDir(), Productivity: &config.Productivity{Runner: "assistant", ShellRunner: "assistant-shell"}}, store: db, audit: audit.New(&buf)}
	f := &schedFixture{s: s, db: db, buf: &buf, now: time.Date(2026, 12, 23, 7, 20, 0, 0, time.UTC)}
	s.wsMCP = &workspaceMCP{} // present, so the run path is not refused as "no workspace"
	f.sc = newScheduler(s, func() time.Time { return f.now })
	f.sc.begin = func(_ context.Context, routineID, trigger, slot string, rehearsal bool) (string, *rpcError) {
		f.calls = append(f.calls, trigger+" "+slot)
		return "run", nil
	}
	return f
}

const testDigest = "0000000000000000000000000000000000000000000000000000000000000001"

// addRoutine stores a routine with one version. rehearsed sets the version as rehearsed.
func (f *schedFixture) addRoutine(t *testing.T, id string, enabled, rehearsed bool, times []string, created string) {
	t.Helper()
	ctx := context.Background()
	sched, _ := json.Marshal(map[string]any{"days": []int{1, 2, 3, 4, 5, 6, 7}, "times": times})
	err := f.db.PutRoutine(ctx, store.Routine{
		ID: id, Name: "Morning", Enabled: enabled, Schedule: string(sched), Timezone: "Europe/London",
		Created: created, Updated: created,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.AddRoutineVersion(ctx, id, store.RoutineVersion{SHA256: testDigest, Created: created}); err != nil {
		t.Fatal(err)
	}
	if rehearsed {
		if err := f.db.MarkRehearsed(ctx, id, 1, created); err != nil {
			t.Fatal(err)
		}
	}
}

const routineA = "0123456789ab"

// A slot is due: the schedule runs at 07:00 London time (GMT in December), it is 07:20 UTC, and the
// routine was last checked at 08:00 the day before. 12:00 the day before was missed.
func TestSchedulerRunsDueSlotAndRecordsMissed(t *testing.T) {
	f := newSchedFixture(t)
	f.addRoutine(t, routineA, true, true, []string{"07:00", "12:00"}, "2026-12-01T00:00:00Z")
	f.sc.last[routineA] = time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)

	f.sc.tick(context.Background())

	if len(f.calls) != 1 || f.calls[0] != "catch_up 2026-12-23T07:00" {
		t.Fatalf("begin calls = %v, want one catch_up for 2026-12-23T07:00", f.calls)
	}
	runs, err := f.db.RunsByRoutine(context.Background(), routineA)
	if err != nil {
		t.Fatal(err)
	}
	var missed bool
	for _, r := range runs {
		if r.State == store.RunMissed && r.Slot == "2026-12-22T12:00" {
			missed = true
		}
	}
	if !missed {
		t.Fatalf("no missed row for 2026-12-22T12:00: %+v", runs)
	}
}

// A repeated check writes nothing new and starts nothing again (one run per slot).
func TestSchedulerSlotRunsOnce(t *testing.T) {
	f := newSchedFixture(t)
	f.addRoutine(t, routineA, true, true, []string{"07:00"}, "2026-12-01T00:00:00Z")
	f.sc.last[routineA] = time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	f.sc.tick(context.Background())
	f.now = f.now.Add(30 * time.Second)
	f.sc.tick(context.Background())
	if len(f.calls) != 1 {
		t.Fatalf("begin calls = %v, want one", f.calls)
	}
}

// A run still open for the routine means the slot is skipped and nothing starts (no overlap).
func TestSchedulerSkipsWhileARunIsOpen(t *testing.T) {
	f := newSchedFixture(t)
	ctx := context.Background()
	f.addRoutine(t, routineA, true, true, []string{"07:00"}, "2026-12-01T00:00:00Z")
	f.sc.last[routineA] = time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	if ok, err := f.db.InsertRun(ctx, store.Run{ID: "open-1", RoutineID: routineA, Slot: "manual-x", Trigger: store.TriggerManual, State: store.RunRunning, Started: "2026-12-23T06:00:00Z"}); err != nil || !ok {
		t.Fatalf("insert open run: %v %v", ok, err)
	}
	f.sc.tick(ctx)
	if len(f.calls) != 0 {
		t.Fatalf("a run started while one was open: %v", f.calls)
	}
	runs, _ := f.db.RunsByRoutine(ctx, routineA)
	var skipped bool
	for _, r := range runs {
		if r.State == store.RunSkipped && r.Slot == "2026-12-23T07:00" && r.ErrorCode == "overlap" {
			skipped = true
		}
	}
	if !skipped {
		t.Fatalf("no skipped row for the overlap: %+v", runs)
	}
}

// A version that has not passed a rehearsal does not run on schedule (D-144).
func TestSchedulerSkipsAnUnrehearsedVersion(t *testing.T) {
	f := newSchedFixture(t)
	ctx := context.Background()
	f.addRoutine(t, routineA, true, false, []string{"07:00"}, "2026-12-01T00:00:00Z")
	f.sc.last[routineA] = time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	f.sc.tick(ctx)
	if len(f.calls) != 0 {
		t.Fatalf("an unrehearsed version ran: %v", f.calls)
	}
	runs, _ := f.db.RunsByRoutine(ctx, routineA)
	if len(runs) != 1 || runs[0].State != store.RunSkipped || runs[0].ErrorCode != "not_rehearsed" {
		t.Fatalf("runs = %+v, want one skipped not_rehearsed", runs)
	}
}

// A paused routine has no slots: nothing runs and nothing is recorded.
func TestSchedulerIgnoresAPausedRoutine(t *testing.T) {
	f := newSchedFixture(t)
	ctx := context.Background()
	f.addRoutine(t, routineA, false, true, []string{"07:00", "12:00"}, "2026-12-01T00:00:00Z")
	f.sc.last[routineA] = time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	f.sc.tick(ctx)
	runs, _ := f.db.RunsByRoutine(ctx, routineA)
	if len(f.calls) != 0 || len(runs) != 0 {
		t.Fatalf("paused routine: calls %v, runs %+v", f.calls, runs)
	}
}

// A routine first seen starts from its creation: a slot before it was created never runs.
func TestSchedulerDoesNotRunSlotsBeforeCreation(t *testing.T) {
	f := newSchedFixture(t)
	f.addRoutine(t, routineA, true, true, []string{"07:00"}, "2026-12-23T07:10:00Z")
	f.sc.tick(context.Background())
	if len(f.calls) != 0 {
		t.Fatalf("a slot before creation ran: %v", f.calls)
	}
}

// A routine changed (edited or turned on) just before a restart does not run slots from before it.
func TestSchedulerDoesNotRunSlotsBeforeTheLastChange(t *testing.T) {
	f := newSchedFixture(t)
	ctx := context.Background()
	f.addRoutine(t, routineA, true, true, []string{"07:00"}, "2026-12-01T00:00:00Z")
	r, err := f.db.GetRoutine(ctx, routineA)
	if err != nil {
		t.Fatal(err)
	}
	r.Updated = "2026-12-23T07:10:00Z"
	if err := f.db.PutRoutine(ctx, *r); err != nil {
		t.Fatal(err)
	}
	f.sc.tick(ctx)
	if len(f.calls) != 0 {
		t.Fatalf("a slot before the change ran: %v", f.calls)
	}
}

// A run session is known for good once recorded, so a later load of it gets no tools.
func TestIsRunSession(t *testing.T) {
	f := newSchedFixture(t)
	ctx := context.Background()
	f.addRoutine(t, routineA, true, true, []string{"07:00"}, "2026-12-01T00:00:00Z")
	if _, err := f.db.InsertRun(ctx, store.Run{ID: "r1", RoutineID: routineA, Slot: "s", Trigger: store.TriggerManual, State: store.RunRunning, Started: "2026-12-23T06:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.SetRunSession(ctx, "r1", "sess-run"); err != nil {
		t.Fatal(err)
	}
	for sid, want := range map[string]bool{"sess-run": true, "sess-other": false} {
		if got, err := f.db.IsRunSession(ctx, sid); err != nil || got != want {
			t.Fatalf("IsRunSession(%s) = %v %v", sid, got, err)
		}
	}
}

// A routine switched off after the scheduler listed it does not run, and an unrehearsed version
// does not either: both are checked again when the run is started.
func TestStartRunSlotChecksTheRoutineAgain(t *testing.T) {
	f := newSchedFixture(t)
	ctx := context.Background()
	f.addRoutine(t, routineA, false, true, []string{"07:00"}, "2026-12-01T00:00:00Z")
	for _, trigger := range []string{store.TriggerSchedule, store.TriggerCatchUp} {
		if _, rerr := f.s.startRunSlot(ctx, routineA, trigger, "2026-12-23T07:00", false); rerr == nil || rerr.Data.(map[string]string)["reason"] != "disabled" {
			t.Fatalf("%s: %+v", trigger, rerr)
		}
	}
	other := "111111111111"
	f.addRoutine(t, other, true, false, []string{"07:00"}, "2026-12-01T00:00:00Z")
	if _, rerr := f.s.startRunSlot(ctx, other, store.TriggerSchedule, "2026-12-23T07:00", false); rerr == nil || rerr.Data.(map[string]string)["reason"] != "not_rehearsed" {
		t.Fatalf("unrehearsed: %+v", rerr)
	}
	for _, id := range []string{routineA, other} {
		if runs, err := f.db.RunsByRoutine(ctx, id); err != nil || len(runs) != 0 {
			t.Fatalf("a refusal wrote a run: %+v %v", runs, err)
		}
	}
}

// At start a run left open by a previous process is failed, and nothing is run again.
func TestRecoverOpenFailsLeftoverRuns(t *testing.T) {
	f := newSchedFixture(t)
	ctx := context.Background()
	f.addRoutine(t, routineA, true, true, []string{"07:00"}, "2026-12-01T00:00:00Z")
	if ok, err := f.db.InsertRun(ctx, store.Run{ID: "left-1", RoutineID: routineA, Slot: "manual-y", Trigger: store.TriggerManual, State: store.RunRunning, Started: "2026-12-23T06:00:00Z"}); err != nil || !ok {
		t.Fatalf("insert: %v %v", ok, err)
	}
	f.sc.recoverOpen(ctx)
	open, _ := f.db.RunningRuns(ctx)
	if len(open) != 0 {
		t.Fatalf("runs still open: %+v", open)
	}
	runs, _ := f.db.RunsByRoutine(ctx, routineA)
	if runs[0].State != store.RunFailed || runs[0].ErrorCode != "gateway_restart" {
		t.Fatalf("leftover run = %+v", runs[0])
	}
}

// startRunSlot refuses a second run of a routine that has one open, and a capacity past the cap,
// with the reasons the app shows (D-143). Nothing is written by a refusal.
func TestStartRunRefusals(t *testing.T) {
	f := newSchedFixture(t)
	ctx := context.Background()
	f.addRoutine(t, routineA, true, true, []string{"07:00"}, "2026-12-01T00:00:00Z")

	if _, rerr := f.s.startRun(ctx, "ffffffffffff", store.TriggerManual, false); rerr == nil || rerr.Data.(map[string]string)["reason"] != "unknown_routine" {
		t.Fatalf("unknown routine: %+v", rerr)
	}
	if ok, err := f.db.InsertRun(ctx, store.Run{ID: "open-2", RoutineID: routineA, Slot: "s1", Trigger: store.TriggerManual, State: store.RunRunning, Started: "2026-12-23T06:00:00Z"}); err != nil || !ok {
		t.Fatalf("insert: %v %v", ok, err)
	}
	if _, rerr := f.s.startRun(ctx, routineA, store.TriggerManual, false); rerr == nil || rerr.Code != -32001 || rerr.Data.(map[string]string)["reason"] != "run_open" {
		t.Fatalf("run_open: %+v", rerr)
	}
	if err := f.db.FinishRun(ctx, "open-2", store.RunEnd{State: store.RunDone, Ended: "2026-12-23T06:30:00Z"}); err != nil {
		t.Fatal(err)
	}
	other := "111111111111"
	f.addRoutine(t, other, true, false, []string{"07:00"}, "2026-12-01T00:00:00Z")
	if _, rerr := f.s.startRun(ctx, other, store.TriggerManual, false); rerr == nil || rerr.Data.(map[string]string)["reason"] != "not_rehearsed" {
		t.Fatalf("not_rehearsed: %+v", rerr)
	}
	for i, id := range []string{"aaaaaaaaaaaa", "bbbbbbbbbbbb"} {
		f.addRoutine(t, id, true, true, []string{"07:00"}, "2026-12-01T00:00:00Z")
		if ok, err := f.db.InsertRun(ctx, store.Run{ID: "cap-" + id, RoutineID: id, Slot: "s", Trigger: store.TriggerManual, State: store.RunRunning, Started: "2026-12-23T06:00:00Z"}); err != nil || !ok {
			t.Fatalf("cap %d: %v %v", i, ok, err)
		}
	}
	f.addRoutine(t, "cccccccccccc", true, true, []string{"07:00"}, "2026-12-01T00:00:00Z")
	if _, rerr := f.s.startRun(ctx, "cccccccccccc", store.TriggerManual, false); rerr == nil || rerr.Data.(map[string]string)["reason"] != "capacity" {
		t.Fatalf("capacity: %+v", rerr)
	}
}

// Asks calls in a run are stored as pending proposals and never reach the upstream server, while a
// Runs call is forwarded. The run's key comes from the run registry, as a real run's does.
func TestRunAsksAreStoredAndNotSentUpstream(t *testing.T) {
	f := newSchedFixture(t)
	ctx := context.Background()
	const runID, key = "run-asks", "run-key-asks"
	f.s.runs.set(key, runContext{RunID: runID, RoutineID: routineA, SessionID: "sess-1", ExpiryHours: 12, MaxActions: 5})

	up := &countingUpstream{tools: []mcpclient.Tool{
		{Name: "send_mail", Description: "send", InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "read_note", Description: "read", InputSchema: json.RawMessage(`{"type":"object"}`)},
	}}
	cat := staticCatalogue{tools: map[string]toolrules.Tool{
		"send_mail": {Name: "send_mail", Class: toolrules.ClassChange, Rule: toolrules.RuleAsks, ReviewedHash: schemaHashOf(t, up.tools[0])},
		"read_note": {Name: "read_note", Class: toolrules.ClassRead, Rule: toolrules.RuleRuns, ReviewedHash: schemaHashOf(t, up.tools[1]), Reversible: true},
	}}
	p := proxy.New(cat, proxy.Options{Queue: runQueue{s: f.s}})
	url, err := p.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	const serverID = "0123456789abcdef0123456789abcdef"
	token := p.MintMode(key, []proxy.Server{{ID: serverID, Name: "mail", Upstream: up}}, toolrules.ModeRun)

	post := func(name string) string {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":{"to":"pat@example.test"}}}`
		req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return string(b)
	}

	asked := post("mail_send_mail")
	if up.calls != 0 {
		t.Fatalf("an Asks call reached upstream %d times", up.calls)
	}
	list, err := f.db.ListProposals(ctx, string(proposals.Pending), runID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("stored proposals = %d, want 1 (reply: %s)", len(list), asked)
	}

	post("mail_read_note")
	if up.calls != 1 {
		t.Fatalf("a Runs call reached upstream %d times, want 1", up.calls)
	}
}

// countingUpstream is an upstream MCP server that counts the calls it receives.
type countingUpstream struct {
	tools []mcpclient.Tool
	calls int
}

func (u *countingUpstream) Tools(context.Context) ([]mcpclient.Tool, error) { return u.tools, nil }

func (u *countingUpstream) Call(context.Context, string, json.RawMessage) (json.RawMessage, error) {
	u.calls++
	return json.RawMessage(`{"content":[{"type":"text","text":"ok"}]}`), nil
}

// staticCatalogue gives the owner's rules for one server's tools.
type staticCatalogue struct{ tools map[string]toolrules.Tool }

func (c staticCatalogue) Rules(context.Context, string) (map[string]toolrules.Tool, error) {
	return c.tools, nil
}

func schemaHashOf(t *testing.T, tool mcpclient.Tool) string {
	t.Helper()
	h, err := mcpclient.SchemaHash(tool.Name, tool.Description, tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	return h
}
