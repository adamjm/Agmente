package store

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"testing"
)

// seedTurns logs turns with an update between them, for one session of project p1.
func seedTurns(t *testing.T, s *Store, sid string, turns int) {
	t.Helper()
	ctx := context.Background()
	if err := s.RecordSession(ctx, sid, "p1"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= turns; i++ {
		if _, err := s.AppendEvent(ctx, sid, "turn_started", []byte(`{"turn":`+itoa(i)+`}`)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AppendEvent(ctx, sid, "update", []byte(`{"u":`+itoa(i)+`}`)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AppendEvent(ctx, sid, "turn_ended", []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func newProjectForTail(t *testing.T, s *Store) {
	t.Helper()
	if err := s.CreateProject(context.Background(), Project{ID: "p1", Name: "p", Path: "/p", Created: "2026-11-07T00:00:00.000Z"}); err != nil {
		t.Fatal(err)
	}
}

// The turn queries find the last n turn starts, the turns before a seq and the events before a seq.
func TestTurnStartSeqsAndTurnsBefore(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	newProjectForTail(t, s)
	seedTurns(t, s, "s1", 4) // turn starts at seq 1, 4, 7, 10
	seqs, err := s.TurnStartSeqs(ctx, "s1", 2)
	if err != nil || len(seqs) != 2 || seqs[0] != 7 || seqs[1] != 10 {
		t.Fatalf("last two turn starts = %v, %v; want [7 10]", seqs, err)
	}
	all, err := s.TurnStartSeqs(ctx, "s1", 50)
	if err != nil || len(all) != 4 || all[0] != 1 {
		t.Fatalf("all turn starts = %v, %v", all, err)
	}
	n, err := s.TurnStartsBefore(ctx, "s1", 7)
	if err != nil || n != 2 {
		t.Fatalf("turns before seq 7 = %d, %v; want 2", n, err)
	}
	evs, err := s.EventsBefore(ctx, "s1", 7, 3)
	if err != nil || len(evs) != 3 || evs[0].Seq != 6 || evs[2].Seq != 4 {
		t.Fatalf("events before 7 = %+v, %v; want seqs 6,5,4 newest first", evs, err)
	}
	if none, _ := s.TurnStartSeqs(ctx, "no-such", 5); len(none) != 0 {
		t.Fatal("an unknown session has no turns")
	}
}

// The sessions index counts turn_ended with the partial index, so the plan must name it (T-120).
func TestTurnEndedCountUsesThePartialIndex(t *testing.T) {
	s, _ := open(t)
	newProjectForTail(t, s)
	seedTurns(t, s, "s1", 2)
	rows, err := s.db.Query(`EXPLAIN QUERY PLAN SELECT COUNT(*) FROM events WHERE session_id = ? AND kind = 'turn_ended' AND seq > ?`, "s1", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	used := false
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(detail, "events_turn_ended") {
			used = true
		}
	}
	if !used {
		t.Fatal("the turn_ended count does not use events_turn_ended")
	}
}

// A database from before schema 22 gets both indexes when it is opened (the migration).
func TestMigrateV22AddsTheTurnIndexes(t *testing.T) {
	s, path := open(t)
	if _, err := s.db.Exec(`DROP INDEX events_turn_ended`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP INDEX events_turn_started`); err != nil {
		t.Fatal(err)
	}
	dropOwnerOff(t, s.db)
	if _, err := s.db.Exec(`PRAGMA user_version = 21`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	again, err := Open(path)
	if err != nil {
		t.Fatalf("a schema 21 database must open: %v", err)
	}
	defer again.Close()
	for _, name := range []string{"events_turn_ended", "events_turn_started"} {
		var n int
		err := again.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, name).Scan(&n)
		if err != nil && err != sql.ErrNoRows {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("index %s after migration: %d", name, n)
		}
	}
}

// SessionActivities gives the later of a record and the last event, and the project kind.
func TestSessionActivitiesReportsKindAndLastEvent(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	newProjectForTail(t, s)
	seedTurns(t, s, "s1", 1)
	list, err := s.SessionActivities(ctx)
	if err != nil || len(list) != 1 || list[0].SessionID != "s1" || list[0].ProjectID != "p1" || list[0].Kind != "" {
		t.Fatalf("activities = %+v, %v", list, err)
	}
	if list[0].Activity == "" {
		t.Fatal("a session with events has an activity time")
	}
}
