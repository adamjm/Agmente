package server

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"acpcode/gateway/internal/agenda"
	"acpcode/gateway/internal/mapping"
	"acpcode/gateway/internal/proposals"
	"acpcode/gateway/internal/store"
)

// A missing-preparation note reaches the item it is about as "missingPreparation", marked as the
// assistant's, and adds the flag "missing_preparation". An item without one carries neither.
func TestMissingPreparationReachesEventsAndTasks(t *testing.T) {
	events := []wireEvent{{ServerID: noteServer, ID: "e1", Title: "Design sync", Flags: []string{}}, {ServerID: noteServer, ID: "e2", Flags: []string{}}}
	tasks := []wireTask{{ServerID: noteServer, ID: "t1", Flags: []string{}}, {ServerID: noteServer, ID: "t2", Flags: []string{}}}
	missing := map[string]wireNote{
		noteKey(noteServer, "event", "e1"): {Text: "Needs an agenda", RunID: "run-1", Created: "2026-12-24T07:01:00Z", By: "assistant"},
		noteKey(noteServer, "task", "t1"):  {Text: "Passport photo needed", RunID: "run-1", Created: "2026-12-24T07:02:00Z", By: "assistant"},
	}
	markMissing(events, tasks, missing)
	b, err := json.Marshal(map[string]any{"events": events, "tasks": tasks})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Events []map[string]any `json:"events"`
		Tasks  []map[string]any `json:"tasks"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	mp, ok := got.Events[0]["missingPreparation"].(map[string]any)
	if !ok || mp["text"] != "Needs an agenda" || mp["by"] != "assistant" || mp["runId"] != "run-1" {
		t.Fatalf("event e1 missingPreparation = %v", got.Events[0])
	}
	if !hasWireFlag(got.Events[0]["flags"], "missing_preparation") {
		t.Fatalf("event e1 flags = %v", got.Events[0]["flags"])
	}
	if _, has := got.Events[1]["missingPreparation"]; has {
		t.Fatalf("event e2 has a note it does not own: %v", got.Events[1])
	}
	if !hasWireFlag(got.Tasks[0]["flags"], "missing_preparation") {
		t.Fatalf("task t1 flags = %v", got.Tasks[0]["flags"])
	}
	if _, has := got.Tasks[1]["missingPreparation"]; has {
		t.Fatalf("task t2 has a note it does not own: %v", got.Tasks[1])
	}
	if f, ok := got.Tasks[1]["flags"].([]any); !ok || len(f) != 0 {
		t.Fatalf("task t2 flags must stay an empty array, got %v", got.Tasks[1]["flags"])
	}
}

func hasWireFlag(v any, want string) bool {
	list, _ := v.([]any)
	for _, f := range list {
		if f == want {
			return true
		}
	}
	return false
}

// "Worth planning now" lists the tasks with a missing-preparation note or with no time set aside,
// in the order given, each once, at most five, and no event.
func TestWorthPlanningListsMissingAndNoTimeTasks(t *testing.T) {
	due := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	task := func(id string, flags ...string) agenda.Task {
		return agenda.Task{ServerID: noteServer, Task: mapping.Task{ID: id, Title: "Task " + id, Due: &due, DueAllDay: true}, Flags: flags}
	}
	tasks := []agenda.Task{
		task("t1", "no_time"),
		task("t2"),
		task("t3", "no_time"),
		task("t4"),
		task("t5", "no_time"), // a missing note wins over no_time, and the task appears once
	}
	missing := map[string]wireNote{
		noteKey(noteServer, "task", "t2"):  {Text: "Vendor call time", RunID: "run-1", Created: "2026-12-24T07:01:00Z", By: "assistant"},
		noteKey(noteServer, "task", "t5"):  {Text: "Quote needed", RunID: "run-1", Created: "2026-12-24T07:02:00Z", By: "assistant"},
		noteKey(noteServer, "event", "e9"): {Text: "not a task", RunID: "run-1", Created: "2026-12-24T07:03:00Z", By: "assistant"},
	}
	got := worthPlanning(tasks, missing)
	if len(got) != 4 {
		t.Fatalf("worth planning = %+v, want t1, t2, t3, t5", got)
	}
	want := []struct{ id, reason string }{{"t1", "no_time_set_aside"}, {"t2", "missing_preparation"}, {"t3", "no_time_set_aside"}, {"t5", "missing_preparation"}}
	for i, w := range want {
		if got[i].ItemID != w.id || got[i].Reason != w.reason || got[i].Kind != "task" {
			t.Fatalf("entry %d = %+v, want %s %s", i, got[i], w.id, w.reason)
		}
	}
	if got[1].AssistantNote == nil || got[1].AssistantNote.Text != "Vendor call time" || got[1].AssistantNote.By != "assistant" {
		t.Fatalf("t2 note = %+v", got[1].AssistantNote)
	}
	if got[0].AssistantNote != nil {
		t.Fatalf("t1 has no note but got %+v", got[0].AssistantNote)
	}
	if got[0].Due == "" || got[0].Title != "Task t1" {
		t.Fatalf("t1 entry lacks its title or due: %+v", got[0])
	}
}

func TestWorthPlanningAtMostFive(t *testing.T) {
	var tasks []agenda.Task
	for i := 0; i < 8; i++ {
		tasks = append(tasks, agenda.Task{ServerID: noteServer, Task: mapping.Task{ID: fmt.Sprintf("n%d", i), Title: "T"}, Flags: []string{"no_time"}})
	}
	if got := worthPlanning(tasks, nil); len(got) != 5 {
		t.Fatalf("worth planning has %d entries, want 5", len(got))
	}
}

// A proposal's tentative item reaches the phone as the reference the gateway stored; nothing when
// there is none, or when the stored text is not JSON.
func TestProposalSummaryCarriesTentativeReference(t *testing.T) {
	read := func(p store.StoredProposal) map[string]any {
		b, err := json.Marshal(summarize(p))
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := read(store.StoredProposal{Proposal: proposals.Proposal{ID: "abc"}, Tentative: `{"serverId":"s1","kind":"event","itemId":"e9"}`})
	tent, ok := m["tentative"].(map[string]any)
	if !ok || tent["itemId"] != "e9" || tent["kind"] != "event" || tent["serverId"] != "s1" {
		t.Fatalf("tentative = %v", m["tentative"])
	}
	if _, has := read(store.StoredProposal{Proposal: proposals.Proposal{ID: "x"}})["tentative"]; has {
		t.Fatal("a proposal with no tentative item has the key")
	}
	if _, has := read(store.StoredProposal{Proposal: proposals.Proposal{ID: "y"}, Tentative: "not json"})["tentative"]; has {
		t.Fatal("a stored text that is not JSON was sent")
	}
}

// A missing note is kept apart from the ordinary note on the same item: each reads back on its own.
func TestMissingNotesKeptApartFromOrdinaryNotes(t *testing.T) {
	s, db, _, run := noteFixture(t)
	ctx := context.Background()
	missingArgs, _ := json.Marshal(map[string]string{"kind": "missing", "itemKind": "task", "itemId": "t1", "note": "Needs a call time"})
	if _, err := s.noteCall(ctx, run, missingArgs); err != nil {
		t.Fatal(err)
	}
	if _, err := s.noteCall(ctx, run, noteArgs("task", "t1", "Call back")); err != nil {
		t.Fatal(err)
	}
	plain, err := s.assistantNotes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n := plain[noteKey(noteServer, "task", "t1")]; n.Text != "Call back" {
		t.Fatalf("ordinary note = %+v", n)
	}
	missing, err := s.missingNotes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n := missing[noteKey(noteServer, "task", "t1")]; n.Text != "Needs a call time" || n.By != "assistant" {
		t.Fatalf("missing note = %+v", n)
	}
	_ = db
}
