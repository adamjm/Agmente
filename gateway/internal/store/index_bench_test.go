package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

// The sessions index at NFR-25 scale: 100 sessions of 5,000 events (500,000 in all), each with a turn
// every 50 events. It prints the index time without the turn partial indexes (schema 21), the
// migration time that adds them, and the index time with them (phase 23, T-120).
//
// Skipped unless ACPCODE_TEST_INDEX_BENCH=1: it writes about 500,000 rows, a few seconds on the Mac.
// The database is in a temporary folder and is removed when the test ends.
func TestSessionIndexAt500kEvents(t *testing.T) {
	if os.Getenv("ACPCODE_TEST_INDEX_BENCH") == "" {
		t.Skip("set ACPCODE_TEST_INDEX_BENCH=1 to build 500,000 events and time the sessions index")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "gateway.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if err := s.CreateProject(ctx, Project{ID: "p1", Name: "p", Path: filepath.Join(dir, "p"), Created: "2026-11-07T00:00:00.000Z"}); err != nil {
		t.Fatal(err)
	}
	const sessions, perSession = 100, 5000
	start := time.Now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	ins, err := tx.PrepareContext(ctx, `INSERT INTO events (session_id, seq, ts, kind, message) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		t.Fatal(err)
	}
	ts := "2026-12-20T10:00:00.000Z"
	msg := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"x","update":{"sessionUpdate":"agent_message_chunk"}}}`
	for i := 0; i < sessions; i++ {
		sid := fmt.Sprintf("s%03d", i)
		if _, err := tx.ExecContext(ctx, `INSERT INTO sessions (session_id, project_id, title, status, last_activity, created) VALUES (?, 'p1', NULL, 'idle', ?, ?)`, sid, ts, ts); err != nil {
			t.Fatal(err)
		}
		for seq := 1; seq <= perSession; seq++ {
			kind, m := "update", msg
			switch {
			case (seq-1)%50 == 0:
				kind, m = "turn_started", `{"method":"_acpcode/turn_started"}`
			case seq%50 == 0:
				kind, m = "turn_ended", `{"method":"_acpcode/turn_ended"}`
			}
			if _, err := ins.ExecContext(ctx, sid, seq, ts, kind, m); err != nil {
				t.Fatal(err)
			}
		}
	}
	ins.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	t.Logf("built %d events in %v", sessions*perSession, time.Since(start).Round(time.Millisecond))

	// before: schema 21, no turn partial indexes
	for _, q := range []string{`DROP INDEX events_turn_ended`, `DROP INDEX events_turn_started`} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	before := indexTimes(t, s)
	t.Logf("sessions index without the turn indexes: p50 %v, p95 %v", before[len(before)/2], before[len(before)*95/100])

	// migration: a schema 21 database opened by this build gets the two indexes
	dropOwnerOff(t, s.db)
	if _, err := s.db.Exec(`PRAGMA user_version = 21`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	migrateStart := time.Now()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	t.Logf("migration to schema %d with the indexes: %v", SchemaVersion, time.Since(migrateStart).Round(time.Millisecond))

	after := indexTimes(t, s)
	t.Logf("sessions index with the turn indexes: p50 %v, p95 %v", after[len(after)/2], after[len(after)*95/100])
	if p95 := after[len(after)*95/100]; p95 > 50*time.Millisecond {
		t.Errorf("NFR-25: the sessions index p95 is %v, above 50 ms", p95)
	}
}

// indexTimes runs the sessions index 30 times and returns the sorted durations.
func indexTimes(t *testing.T, s *Store) []time.Duration {
	t.Helper()
	ctx := context.Background()
	var out []time.Duration
	for i := 0; i < 30; i++ {
		t0 := time.Now()
		rows, err := s.SessionIndex(ctx, "identity", "")
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 100 {
			t.Fatalf("index rows = %d, want 100", len(rows))
		}
		out = append(out, time.Since(t0))
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
