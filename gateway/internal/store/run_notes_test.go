package store

import (
	"context"
	"testing"
	"time"
)

const noteSrv = "0123456789abcdef0123456789abcdef"

// noteRun puts one routine and one run in the store, ended at the given time (empty: still open).
func noteRun(t *testing.T, s *Store, runID, ended string) {
	t.Helper()
	ctx := context.Background()
	if err := s.PutRoutine(ctx, Routine{ID: "routine-1", Name: "Morning", Enabled: false, Schedule: `{"days":[1],"times":["07:00"]}`,
		Timezone: "UTC", Runner: "omp", ServerIDs: []string{noteSrv}, Narrow: map[string]string{}, Limits: "{}",
		Created: "2026-12-24T06:00:00Z", Updated: "2026-12-24T06:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertRun(ctx, Run{ID: runID, RoutineID: "routine-1", Slot: "slot-" + runID, Trigger: "schedule",
		Version: 1, State: RunRunning, Started: "2026-12-24T07:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if ended != "" {
		if _, err := s.db.Exec(`UPDATE routine_runs SET state = ?, ended = ? WHERE id = ?`, RunDone, ended, runID); err != nil {
			t.Fatal(err)
		}
	}
}

func noteItem(t *testing.T, s *Store, id string) {
	t.Helper()
	if err := s.ReplaceItems(context.Background(), itemsSource(noteSrv, "task", "2026-12-24T07:00:00Z", true),
		[]Item{{ServerID: noteSrv, Kind: "task", ItemID: id, Data: `{}`}}); err != nil {
		t.Fatal(err)
	}
}

// Schema 17 creates the note table, and a note is kept per run up to the cap.
func TestRunNotesCap(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	noteRun(t, s, "run-1", "")
	noteItem(t, s, "t1")

	n := RunNote{RunID: "run-1", RoutineID: "routine-1", ServerID: noteSrv, ItemKind: "task", ItemID: "t1", Note: "Before noon", Created: "2026-12-24T07:01:00Z"}
	for i := 0; i < 2; i++ {
		ok, err := s.AddRunNote(ctx, n, 2)
		if err != nil || !ok {
			t.Fatalf("note %d: ok=%v err=%v", i, ok, err)
		}
	}
	if ok, err := s.AddRunNote(ctx, n, 2); err != nil || ok {
		t.Fatalf("a third note past the cap of 2: ok=%v err=%v", ok, err)
	}
	list, err := s.ListRunNotes(ctx, noteSrv, "task")
	if err != nil || len(list) != 2 || list[0].Note != "Before noon" || list[0].RunID != "run-1" {
		t.Fatalf("notes = %+v, %v", list, err)
	}
}

// A refresh that no longer returns an item removes its notes; other items keep theirs.
func TestRunNotesPrunedWithItems(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	noteRun(t, s, "run-1", "")
	if err := s.ReplaceItems(ctx, itemsSource(noteSrv, "task", "2026-12-24T07:00:00Z", true),
		[]Item{{ServerID: noteSrv, Kind: "task", ItemID: "keep", Data: `{}`}, {ServerID: noteSrv, Kind: "task", ItemID: "gone", Data: `{}`}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"keep", "gone"} {
		if _, err := s.AddRunNote(ctx, RunNote{RunID: "run-1", RoutineID: "routine-1", ServerID: noteSrv, ItemKind: "task", ItemID: id, Note: "x", Created: "2026-12-24T07:01:00Z"}, 5); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.ReplaceItems(ctx, itemsSource(noteSrv, "task", "2026-12-24T08:00:00Z", true),
		[]Item{{ServerID: noteSrv, Kind: "task", ItemID: "keep", Data: `{}`}}); err != nil {
		t.Fatal(err)
	}
	list, _ := s.ListRunNotes(ctx, noteSrv, "task")
	if len(list) != 1 || list[0].ItemID != "keep" {
		t.Fatalf("after the refresh notes = %+v", list)
	}
	if _, err := s.DeleteServerItems(ctx, noteSrv); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.ListRunNotes(ctx, noteSrv, "task"); len(list) != 0 {
		t.Fatalf("a removed server keeps notes: %+v", list)
	}
}

// The notes of a run go when the run ended before the cutoff. A run still open, or ended after the
// cutoff, keeps them.
func TestRunNotesRetention(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	noteRun(t, s, "old", "2026-01-01T00:00:00Z")
	noteRun(t, s, "open", "")
	noteRun(t, s, "recent", "2026-12-23T00:00:00Z")
	for _, id := range []string{"old", "open", "recent"} {
		if _, err := s.AddRunNote(ctx, RunNote{RunID: id, RoutineID: "routine-1", ServerID: noteSrv, ItemKind: "task", ItemID: "t", Note: "x", Created: "2026-12-24T07:01:00Z"}, 5); err != nil {
			t.Fatal(err)
		}
	}
	cutoff := time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)
	n, err := s.DeleteRunNotesOfRunsEndedBefore(ctx, cutoff)
	if err != nil || n != 1 {
		t.Fatalf("deleted %d, %v; want 1", n, err)
	}
	list, _ := s.ListRunNotes(ctx, noteSrv, "task")
	for _, r := range list {
		if r.RunID == "old" {
			t.Fatal("the old run's note survived retention")
		}
	}
	if len(list) != 2 {
		t.Fatalf("kept %d notes, want 2", len(list))
	}
}

// Deleting a routine removes its runs, so its notes go too: retention could no longer find them.
func TestRunNotesDeletedWithRoutine(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	noteRun(t, s, "run-1", "2026-12-24T07:05:00Z")
	if _, err := s.AddRunNote(ctx, RunNote{RunID: "run-1", RoutineID: "routine-1", ServerID: noteSrv, ItemKind: "task", ItemID: "t", Note: "x", Created: "2026-12-24T07:01:00Z"}, 5); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteRoutine(ctx, "routine-1"); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.ListRunNotes(ctx, noteSrv, "task"); len(list) != 0 {
		t.Fatalf("a deleted routine keeps notes: %+v", list)
	}
}

// A database at schema 16 gains the note table and keeps its cached rows.
func TestMigrateV17(t *testing.T) {
	s, path := open(t)
	dropReversible(t, s.db)
	ctx := context.Background()
	noteItem(t, s, "t1")
	dropOwnerOff(t, s.db)
	for _, q := range []string{`DROP TABLE device_key_nonces`, `DROP TABLE device_keys`, `DROP TABLE run_notes`, `PRAGMA user_version = 16`} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if list, err := s2.ListRunNotes(ctx, noteSrv, "task"); err != nil || len(list) != 0 {
		t.Fatalf("notes after migration = %+v, %v", list, err)
	}
	if items, err := s2.ListItems(ctx, "task"); err != nil || len(items) != 1 {
		t.Fatalf("items after migration = %+v, %v", items, err)
	}
}
