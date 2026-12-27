package server

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/proposals"
	"acpcode/gateway/internal/proxy"
	"acpcode/gateway/internal/store"
)

// queueFixture is a server with a real store in a temp folder, and one registered run under the
// proxy key "key-1".
func queueFixture(t *testing.T, run runContext) (*Server, *store.Store, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	db, err := store.Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := &Server{cfg: &config.Config{StateDir: t.TempDir()}, store: db, audit: audit.New(&buf)}
	if run.RunID == "" {
		run = runContext{RunID: "run-1", RoutineID: "routine-1", SessionID: "sess-1", ExpiryHours: 12, MaxActions: 5}
	}
	s.runs.set("key-1", run)
	return s, db, &buf
}

func queueCall(args string) proxy.Call {
	return proxy.Call{
		SessionKey: "key-1",
		ServerID:   "0123456789abcdef0123456789abcdef",
		ServerName: "mail",
		Tool:       "send_mail",
		ListedName: "mail_send_mail",
		SchemaHash: "h",
		Args:       []byte(args),
	}
}

// Asks in a run stores a pending proposal with the exact arguments and nothing runs.
func TestRunQueueStoresPendingProposal(t *testing.T) {
	s, db, _ := queueFixture(t, runContext{})
	const args = `{"to":"pat@example.com","body":"hi"}`
	before := time.Now()
	msg, err := runQueue{s: s}.Queue(context.Background(), queueCall(args), false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "stored for the owner's approval") {
		t.Fatalf("message = %q", msg)
	}
	list, err := db.ListProposals(context.Background(), "", "run-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("stored %d proposals, want 1", len(list))
	}
	p := list[0]
	if p.SchemaHash != queueCall(args).SchemaHash {
		t.Fatalf("definition hash = %q: an approval must be bound to the definition that was called", p.SchemaHash)
	}
	if p.State != proposals.Pending || p.Rehearsal || p.Revision != 1 {
		t.Fatalf("state=%s rehearsal=%v revision=%d", p.State, p.Rehearsal, p.Revision)
	}
	if p.Tool != "send_mail" || p.ServerID != "0123456789abcdef0123456789abcdef" || p.RunID != "run-1" ||
		p.RoutineID != "routine-1" || p.SessionID != "sess-1" {
		t.Fatalf("row = %+v", p.Proposal)
	}
	if string(p.Args) != args || string(p.OriginalArgs) != args {
		t.Fatalf("args = %s, want the exact bytes sent", p.Args)
	}
	if h, _ := proposals.ArgsHash([]byte(args)); h != p.ArgsHash {
		t.Fatalf("hash %s does not match the arguments", p.ArgsHash)
	}
	if p.GroupID != proposals.GroupID("run-1", queueCall(args).ServerID, "send_mail") {
		t.Fatalf("group id = %s", p.GroupID)
	}
	if d := p.Expires.Sub(p.Created); d != 12*time.Hour {
		t.Fatalf("lifetime = %v, want 12h", d)
	}
	if p.Created.Before(before.Add(-time.Second)) {
		t.Fatalf("created %v is before the call", p.Created)
	}
	if err := proposals.CanApprove(p.Proposal, p.ArgsHash, time.Now(), "runs"); err != nil {
		t.Fatalf("a stored pending proposal should be approvable: %v", err)
	}
}

// A rehearsal row is recorded, never executable, and the message says so.
func TestRunQueueRehearsalIsNeverExecutable(t *testing.T) {
	s, db, _ := queueFixture(t, runContext{})
	msg, err := runQueue{s: s}.Queue(context.Background(), queueCall(`{"a":1}`), true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "recorded only") {
		t.Fatalf("message = %q", msg)
	}
	list, _ := db.ListProposals(context.Background(), "", "run-1")
	if len(list) != 1 || !list[0].Rehearsal {
		t.Fatalf("rows = %+v", list)
	}
	err = proposals.CanApprove(list[0].Proposal, list[0].ArgsHash, time.Now(), "runs")
	var refusal *proposals.RefusalError
	if !errors.As(err, &refusal) || refusal.Reason != proposals.ReasonRehearsal {
		t.Fatalf("CanApprove = %v, want a rehearsal refusal", err)
	}
}

// A run that is a rehearsal stores a rehearsal row even when the proxy did not say so.
func TestRunQueueRehearsalRunForcesRehearsalRow(t *testing.T) {
	s, db, _ := queueFixture(t, runContext{RunID: "run-r", RoutineID: "r", SessionID: "s", ExpiryHours: 1, MaxActions: 5, Rehearsal: true})
	if _, err := (runQueue{s: s}).Queue(context.Background(), queueCall(`{"a":1}`), false); err != nil {
		t.Fatal(err)
	}
	list, _ := db.ListProposals(context.Background(), "", "run-r")
	if len(list) != 1 || !list[0].Rehearsal {
		t.Fatalf("a rehearsal run must store a rehearsal row: %+v", list)
	}
}

// No run for the key: refused with an error, and nothing is stored.
func TestRunQueueRefusesWithoutRun(t *testing.T) {
	s, db, _ := queueFixture(t, runContext{})
	c := queueCall(`{"a":1}`)
	c.SessionKey = "not-a-run"
	if _, err := (runQueue{s: s}).Queue(context.Background(), c, false); err == nil {
		t.Fatal("a call with no run was queued")
	}
	list, _ := db.ListProposals(context.Background(), "", "")
	if len(list) != 0 {
		t.Fatalf("stored %d rows for a call with no run", len(list))
	}
}

// MaxActions is a hard cap per run. A zero cap stores nothing.
func TestRunQueueMaxActions(t *testing.T) {
	s, db, _ := queueFixture(t, runContext{RunID: "run-m", RoutineID: "r", SessionID: "s", ExpiryHours: 1, MaxActions: 2})
	q := runQueue{s: s}
	for i := 0; i < 2; i++ {
		if _, err := q.Queue(context.Background(), queueCall(`{"n":1}`), false); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if _, err := q.Queue(context.Background(), queueCall(`{"n":3}`), false); err == nil {
		t.Fatal("a third action beyond MaxActions was stored")
	}
	list, _ := db.ListProposals(context.Background(), "", "run-m")
	if len(list) != 2 {
		t.Fatalf("stored %d rows, want 2", len(list))
	}

	s0, db0, _ := queueFixture(t, runContext{RunID: "run-0", RoutineID: "r", SessionID: "s", ExpiryHours: 1, MaxActions: 0})
	if _, err := (runQueue{s: s0}).Queue(context.Background(), queueCall(`{"n":1}`), false); err == nil {
		t.Fatal("MaxActions 0 stored an action")
	}
	if list, _ := db0.ListProposals(context.Background(), "", ""); len(list) != 0 {
		t.Fatalf("stored %d rows with MaxActions 0", len(list))
	}
}

// A run with no expiry cannot store an action, because the proposal would never expire.
func TestRunQueueRefusesNoExpiry(t *testing.T) {
	s, db, _ := queueFixture(t, runContext{RunID: "run-e", RoutineID: "r", SessionID: "s", ExpiryHours: 0, MaxActions: 5})
	if _, err := (runQueue{s: s}).Queue(context.Background(), queueCall(`{"n":1}`), false); err == nil {
		t.Fatal("an action with no expiry was stored")
	}
	if list, _ := db.ListProposals(context.Background(), "", ""); len(list) != 0 {
		t.Fatalf("stored %d rows", len(list))
	}
}

// Arguments that are not one JSON object, or that repeat a key, are refused and nothing is stored.
func TestRunQueueRefusesBadArguments(t *testing.T) {
	cases := map[string]string{
		"array":         `[1,2]`,
		"string":        `"x"`,
		"duplicate key": `{"a":1,"a":2}`,
		"invalid":       `{"a":`,
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			s, db, _ := queueFixture(t, runContext{})
			if _, err := (runQueue{s: s}).Queue(context.Background(), queueCall(args), false); err == nil {
				t.Fatalf("%s arguments were stored", name)
			}
			if list, _ := db.ListProposals(context.Background(), "", ""); len(list) != 0 {
				t.Fatalf("stored %d rows", len(list))
			}
		})
	}
}

// The audit names the server and the tool, never the arguments.
func TestRunQueueAuditHasNamesOnly(t *testing.T) {
	s, _, buf := queueFixture(t, runContext{})
	const secret = "SECRET-BODY-TEXT-41"
	if _, err := (runQueue{s: s}).Queue(context.Background(), queueCall(`{"body":"`+secret+`"}`), false); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if strings.Contains(out, secret) {
		t.Fatalf("audit holds an argument value: %s", out)
	}
	if !strings.Contains(out, "proposal_stored") || !strings.Contains(out, "mail/send_mail") {
		t.Fatalf("audit = %s", out)
	}
}

// A narrowing of runs narrows nothing: a tool that has since become asks (irreversible, D-160) is
// still stored for approval, and any other value but asks stores nothing.
func TestRunQueueNarrowingOfRunsStillStores(t *testing.T) {
	id := queueCall("{}").ServerID
	for narrow, want := range map[string]int{"runs": 1, "asks": 1, "off": 0, "bogus": 0} {
		s, db, _ := queueFixture(t, runContext{RunID: "run-n", RoutineID: "r", SessionID: "s", ExpiryHours: 1, MaxActions: 5,
			Narrow: map[string]string{id + "/send_mail": narrow}})
		_, _ = runQueue{s: s}.Queue(context.Background(), queueCall(`{"a":1}`), false)
		list, err := db.ListProposals(context.Background(), "", "run-n")
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != want {
			t.Errorf("narrow %q stored %d rows, want %d", narrow, len(list), want)
		}
	}
}
