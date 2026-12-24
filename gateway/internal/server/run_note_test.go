package server

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"acpcode/gateway/internal/agenda"
	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/mapping"
	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/overlay"
	"acpcode/gateway/internal/proxy"
	"acpcode/gateway/internal/store"
)

const noteServer = "0123456789abcdef0123456789abcdef"

// noteFixture is a server with a real store, one routine run that may note items of noteServer, and
// that has read task "t1" of that server.
func noteFixture(t *testing.T) (*Server, *store.Store, *strings.Builder, runContext) {
	t.Helper()
	var sb strings.Builder
	db, err := store.Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx := context.Background()
	if err := db.PutRoutine(ctx, store.Routine{ID: "routine-1", Name: "Morning", Schedule: `{"days":[1],"times":["07:00"]}`,
		Timezone: "UTC", Runner: "omp", ServerIDs: []string{noteServer}, Narrow: map[string]string{}, Limits: "{}",
		Created: "2026-12-24T06:00:00Z", Updated: "2026-12-24T06:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.InsertRun(ctx, store.Run{ID: "run-1", RoutineID: "routine-1", Slot: "s1", Trigger: "schedule",
		Version: 1, State: store.RunRunning, Started: "2026-12-24T07:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	s := &Server{cfg: &config.Config{StateDir: t.TempDir()}, store: db, audit: audit.New(&sb)}
	run := runContext{RunID: "run-1", RoutineID: "routine-1", SessionID: "sess-1", Reads: &runReads{}}
	run.Reads.add(returnedItem{noteServer, "task", "t1"}, "mail")
	return s, db, &sb, run
}

func noteArgs(kind, id, note string) json.RawMessage {
	b, _ := json.Marshal(map[string]string{"itemKind": kind, "itemId": id, "note": note})
	return b
}

// Only an id returned to this run by its own reads can be noted: not an unknown one, not the
// wrong kind, and not an item that is only in the cache from another read.
func TestNoteRefusesItemNotReturnedToRun(t *testing.T) {
	s, db, _, run := noteFixture(t)
	ctx := context.Background()
	if err := db.ReplaceItems(ctx, store.ItemSource{ServerID: noteServer, Kind: "task", FetchedAt: "2026-12-24T07:00:00Z", Checked: "2026-12-24T07:00:00Z", OK: true},
		[]store.Item{{ServerID: noteServer, Kind: "task", ItemID: "cached-only", Data: `{}`}}); err != nil {
		t.Fatal(err)
	}
	for _, args := range []json.RawMessage{
		noteArgs("task", "cached-only", "x"), noteArgs("task", "nope", "x"), noteArgs("event", "t1", "x"),
		noteArgs("message", "t1", "x"), json.RawMessage(`{"itemKind":"task","itemId":"t1","note":"x","server":"other"}`),
	} {
		if _, err := s.noteCall(ctx, run, args); err != errNoteItem {
			t.Errorf("%s: err = %v", args, err)
		}
	}
	rehearsal := run
	rehearsal.Reads = nil
	if _, err := s.noteCall(ctx, rehearsal, noteArgs("task", "t1", "x")); err != errNoteItem {
		t.Errorf("a run with no record of reads: err = %v", err)
	}
	if list, _ := db.ListRunNotes(ctx, "", "task"); len(list) != 0 {
		t.Fatalf("refused notes were stored: %+v", list)
	}
}

// Two servers may use one id: the note then needs the server's name, and lands on that one.
func TestNoteSameIDOnTwoServers(t *testing.T) {
	s, db, _, run := noteFixture(t)
	ctx := context.Background()
	other := "ffffffffffffffffffffffffffffffff"
	run.Reads.add(returnedItem{other, "task", "t1"}, "todo")
	if _, err := s.noteCall(ctx, run, noteArgs("task", "t1", "x")); err != errNoteTwice {
		t.Fatalf("ambiguous id: err = %v", err)
	}
	if _, err := s.noteCall(ctx, run, json.RawMessage(`{"itemKind":"task","itemId":"t1","note":"x","server":"todo"}`)); err != nil {
		t.Fatal(err)
	}
	if list, _ := db.ListRunNotes(ctx, "", "task"); len(list) != 1 || list[0].ServerID != other {
		t.Fatalf("stored = %+v", list)
	}
}

type fixedUpstream struct{ result string }

func (f fixedUpstream) Tools(context.Context) ([]mcpclient.Tool, error) { return nil, nil }
func (f fixedUpstream) Call(context.Context, string, json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(f.result), nil
}

// The run remembers what the mapped read tools returned, and nothing else.
func TestRecordReads(t *testing.T) {
	s, _, _, _ := noteFixture(t)
	mapped := `{"tasks":{"tool":"list_tasks","list":"tasks","fields":{"id":"id","title":"title"}},` +
		`"events":{"tool":"list_events","list":"events","fields":{"id":"id","title":"title","start":"start"}}}`
	if err := mapping.Save(mapping.Dir(s.cfg.StateDir), noteServer, []byte(mapped)); err != nil {
		t.Fatal(err)
	}
	result := `{"structuredContent":{"tasks":[{"id":"t9","title":"Renew"}],"events":[{"id":"e9","title":"Sync","start":"2026-12-24T10:00:00Z"}]}}`
	reads := &runReads{}
	servers := []proxy.Server{{ID: noteServer, Name: "mail", Upstream: fixedUpstream{result}}}
	s.recordReads(servers, reads)
	call := func(tool string) {
		got, err := servers[0].Upstream.Call(context.Background(), tool, nil)
		if err != nil || string(got) != result {
			t.Fatalf("the result changed: %s, %v", got, err)
		}
	}
	call("search_tasks")
	if len(reads.servers("task", "t9", "")) != 0 {
		t.Fatal("a tool that is not mapped was recorded")
	}
	call("list_tasks")
	if len(reads.servers("task", "t9", "mail")) != 1 || len(reads.servers("event", "e9", "")) != 0 {
		t.Fatalf("after the task read: %+v", reads.seen)
	}
	call("list_events")
	if len(reads.servers("event", "e9", "")) != 1 {
		t.Fatalf("after the event read: %+v", reads.seen)
	}
}

// The overlay allows the note tool for both runners, so omp does not ask before a note.
func TestOverlayNamesHoldNoteTool(t *testing.T) {
	names := noteOverlayNames(noteOverlayNames([]string{"mcp__gw_mail_read_mail"}))
	for _, shell := range []bool{false, true} {
		content, err := overlay.Content(shell, names)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(content), "    mcp__gw_gateway_note: allow\n") {
			t.Fatalf("shell=%v:\n%s", shell, content)
		}
	}
}

// Length, plain text and shape are checked: empty, 201 characters, a line break, a control character,
// an unknown argument and a non-string are all refused.
func TestNoteCapsAndPlainText(t *testing.T) {
	s, db, _, run := noteFixture(t)
	ctx := context.Background()
	bad := map[string]json.RawMessage{
		"empty":         noteArgs("task", "t1", ""),
		"too long":      noteArgs("task", "t1", strings.Repeat("a", 201)),
		"line break":    noteArgs("task", "t1", "line one\nline two"),
		"control":       noteArgs("task", "t1", "bell\x07"),
		"separator":     noteArgs("task", "t1", "a\u2028b"),
		"unknown key":   json.RawMessage(`{"itemKind":"task","itemId":"t1","note":"x","flag":"missing"}`),
		"not a string":  json.RawMessage(`{"itemKind":"task","itemId":"t1","note":5}`),
		"only spaces":   noteArgs("task", "t1", "   "),
		"bidi override": noteArgs("task", "t1", "Pay \u202eeurt"),
		"bidi isolate":  noteArgs("task", "t1", "a\u2066b"),
		"zero width":    noteArgs("task", "t1", "a\u200bb"),
		"tag character": noteArgs("task", "t1", "a\U000e0041"),
		"not an object": json.RawMessage(`["x"]`),
		"empty item id": noteArgs("task", "", "x"),
	}
	for name, args := range bad {
		if _, err := s.noteCall(ctx, run, args); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if list, _ := db.ListRunNotes(ctx, noteServer, "task"); len(list) != 0 {
		t.Fatalf("refused notes were stored: %+v", list)
	}
	// 200 characters (multi-byte) is the most allowed.
	if _, err := s.noteCall(ctx, run, noteArgs("task", "t1", "\U0001F469\u200d\U0001F4BB")); err != nil {
		t.Fatalf("a joined emoji refused: %v", err)
	}
	long := strings.Repeat("é", 200)
	if _, err := s.noteCall(ctx, run, noteArgs("task", "t1", long)); err != nil {
		t.Fatalf("200 characters refused: %v", err)
	}
}

// At most maxRunNotes notes per run: the one past the cap is refused, and another run is not affected.
func TestNoteCountCap(t *testing.T) {
	s, db, _, run := noteFixture(t)
	ctx := context.Background()
	for i := 0; i < maxRunNotes; i++ {
		if _, err := s.noteCall(ctx, run, noteArgs("task", "t1", "note")); err != nil {
			t.Fatalf("note %d refused: %v", i+1, err)
		}
	}
	if _, err := s.noteCall(ctx, run, noteArgs("task", "t1", "one too many")); err == nil {
		t.Fatal("a note past the cap was accepted")
	}
	list, _ := db.ListRunNotes(ctx, noteServer, "task")
	if len(list) != maxRunNotes {
		t.Fatalf("stored %d notes, want %d", len(list), maxRunNotes)
	}
	for _, n := range list {
		if n.RunID != "run-1" || n.RoutineID != "routine-1" {
			t.Fatalf("note row = %+v", n)
		}
	}
}

// A good note is stored with its run and reads back; the audit line has no note text.
func TestNoteStoredWithRunAndNoTextInAudit(t *testing.T) {
	s, db, sb, run := noteFixture(t)
	ctx := context.Background()
	text, err := s.noteCall(ctx, run, noteArgs("task", "t1", "Best before 11:00"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "stored") {
		t.Fatalf("tool text = %q", text)
	}
	list, _ := db.ListRunNotes(ctx, noteServer, "task")
	if len(list) != 1 || list[0].Note != "Best before 11:00" || list[0].RunID != "run-1" || list[0].ItemID != "t1" {
		t.Fatalf("stored = %+v", list)
	}
	if strings.Contains(sb.String(), "Best before") {
		t.Fatalf("the audit log holds the note text: %s", sb.String())
	}
}

// A task with a run's note carries it marked as the assistant's; a task without one carries none.
func TestAgendaTaskCarriesAssistantNote(t *testing.T) {
	tasks := []agenda.Task{{ServerID: noteServer, Task: mapping.Task{ID: "t1", Title: "Renew"}}, {ServerID: noteServer, Task: mapping.Task{ID: "t2", Title: "Other"}}}
	notes := map[string]wireNote{noteKey(noteServer, "task", "t1"): {Text: "Before noon", RunID: "run-1", Created: "2026-12-24T07:01:00Z", By: "assistant"}}
	out := wireTasks(tasks, map[string]bool{noteServer: true}, notes)
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	n, ok := got[0]["assistantNote"].(map[string]any)
	if !ok || n["text"] != "Before noon" || n["by"] != "assistant" || n["runId"] != "run-1" {
		t.Fatalf("task 1 note = %v", got[0]["assistantNote"])
	}
	if _, has := got[1]["assistantNote"]; has {
		t.Fatalf("task 2 has a note it does not own: %v", got[1])
	}
}
