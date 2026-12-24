package store

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// RunSessionsEndedBefore lists only finished runs ended before the cutoff: never a running run, and
// never a run whose end time is not a readable time.
func TestRunSessionsEndedBeforeListsOnlyFinishedOldRuns(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cutoff := time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)
	if err := s.PutRoutine(ctx, Routine{ID: "0123456789ab", Name: "r", Schedule: `{}`, Timezone: "UTC", Created: "2026-10-01T00:00:00Z", Updated: "2026-10-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	add := func(id, sid, state, ended string) {
		t.Helper()
		if _, err := s.InsertRun(ctx, Run{ID: id, RoutineID: "0123456789ab", Slot: id, Trigger: TriggerSchedule, Version: 1, State: RunRunning, Started: "2026-10-01T00:00:00Z"}); err != nil {
			t.Fatal(err)
		}
		if err := s.SetRunSession(ctx, id, sid); err != nil {
			t.Fatal(err)
		}
		if state != RunRunning {
			if err := s.FinishRun(ctx, id, RunEnd{State: state, Ended: ended}); err != nil {
				t.Fatal(err)
			}
		}
	}
	add("r1", "s-old", RunDone, "2026-11-01T10:00:00Z")
	add("r2", "s-new", RunDone, "2026-12-01T10:00:00Z")
	add("r3", "s-open", RunRunning, "")
	got, err := s.RunSessionsEndedBefore(ctx, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"s-old"}) {
		t.Fatalf("sessions = %v, want [s-old]", got)
	}
}

// DeleteServerItems removes one server's items and source rows, and leaves the others.
func TestDeleteServerItemsLeavesOtherServers(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, id := range []string{"aaaa", "bbbb"} {
		if err := s.ReplaceItems(ctx, ItemSource{ServerID: id, Kind: "task", FetchedAt: "2026-12-20T00:00:00Z", Checked: "2026-12-20T00:00:00Z"},
			[]Item{{ItemID: "t1", Data: `{}`}}); err != nil {
			t.Fatal(err)
		}
	}
	ids, err := s.ItemServerIDs(ctx)
	if err != nil || !slices.Equal(ids, []string{"aaaa", "bbbb"}) {
		t.Fatalf("server ids = %v, %v", ids, err)
	}
	n, err := s.DeleteServerItems(ctx, "aaaa")
	if err != nil || n != 1 {
		t.Fatalf("deleted %d items, err %v; want 1", n, err)
	}
	ids, _ = s.ItemServerIDs(ctx)
	if !slices.Equal(ids, []string{"bbbb"}) {
		t.Fatalf("after delete, server ids = %v, want [bbbb]", ids)
	}
}

// ExpireRunSession refuses on each condition on its own: a session that is not a run's, a run that is
// not done or failed, an unreadable or zero time (of the run or the session), recent use, and an open
// proposal. The run rows stay and stop naming a deleted session.
func TestExpireRunSession(t *testing.T) {
	const old = "2026-01-01T00:00:00Z"
	cutoff := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		sql  string // one change to an otherwise deletable session
		want bool
	}{
		{name: "old done run", sql: `SELECT 1`, want: true},
		{name: "old failed run", sql: `UPDATE routine_runs SET state = 'failed'`, want: true},
		{name: "not a run", sql: `DELETE FROM routine_runs`},
		{name: "running", sql: `UPDATE routine_runs SET state = 'running'`},
		{name: "unknown state", sql: `UPDATE routine_runs SET state = 'waiting'`},
		{name: "ended recently", sql: `UPDATE routine_runs SET ended = '2026-07-01T00:00:00Z'`},
		{name: "no end", sql: `UPDATE routine_runs SET ended = NULL`},
		{name: "bad end", sql: `UPDATE routine_runs SET ended = 'yesterday'`},
		{name: "zero end", sql: `UPDATE routine_runs SET ended = '0001-01-01T00:00:00Z'`},
		{name: "second run recent", sql: `INSERT INTO routine_runs (id, routine_id, slot, trigger, version, state, session_id, started, ended)
			SELECT 'r2', routine_id, 'r2', trigger, version, 'running', session_id, started, NULL FROM routine_runs`},
		{name: "loaded recently", sql: `UPDATE sessions SET last_activity = '2026-07-01T00:00:00Z'`},
		{name: "bad activity", sql: `UPDATE sessions SET last_activity = ''`},
		{name: "event recently", sql: `UPDATE events SET ts = '2026-07-01T00:00:00Z'`},
		{name: "bad event time", sql: `UPDATE events SET ts = 'x'`},
		{name: "pending proposal", sql: proposalRow("pending")},
		{name: "executing proposal", sql: proposalRow("executing")},
		{name: "closed proposal", sql: proposalRow("discarded"), want: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			s, err := Open(filepath.Join(t.TempDir(), "gateway.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(s.CreateProject(ctx, Project{ID: "aaaaaaaaaaaa", Name: "p", Path: t.TempDir(), Created: old}))
			must(s.PutRoutine(ctx, Routine{ID: "0123456789ab", Name: "r", Schedule: `{}`, Timezone: "UTC", Created: old, Updated: old}))
			_, err = s.InsertRun(ctx, Run{ID: "r1", RoutineID: "0123456789ab", Slot: "r1", Trigger: TriggerSchedule, Version: 1, State: RunRunning, Started: old})
			must(err)
			must(s.RecordSession(ctx, "s1", "aaaaaaaaaaaa"))
			must(s.SetRunSession(ctx, "r1", "s1"))
			_, err = s.AppendEvent(ctx, "s1", "update", []byte(`{}`))
			must(err)
			must(s.FinishRun(ctx, "r1", RunEnd{State: RunDone, Ended: old}))
			for _, q := range []string{`UPDATE sessions SET last_activity = '` + old + `'`, `UPDATE events SET ts = '` + old + `'`, c.sql} {
				_, err := s.db.ExecContext(ctx, q)
				must(err)
			}
			got, err := s.ExpireRunSession(ctx, "s1", cutoff)
			must(err)
			if got != c.want {
				t.Fatalf("deleted = %v, want %v", got, c.want)
			}
			pid, err := s.SessionProject(ctx, "s1")
			must(err)
			head, err := s.HeadSeq(ctx, "s1")
			must(err)
			if (pid == "") != c.want || (head == 0) != c.want {
				t.Fatalf("session project %q, head %d; want deleted = %v", pid, head, c.want)
			}
			var named int
			must(s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM routine_runs WHERE session_id = 's1'`).Scan(&named))
			if c.want && named != 0 {
				t.Fatal("a run still names the deleted session")
			}
		})
	}
}

func proposalRow(state string) string {
	return `INSERT INTO proposals (id, group_id, run_id, routine_id, session_id, server_id, tool_name, args_json, args_hash,
		original_args_json, revision, summary, source_ref, tentative, state, rehearsal, created, expires, decided_by, result_code)
		VALUES ('p', 'g', 'r1', '0123456789ab', 's1', 'srv', 't', '{}', 'h', '{}', 1, '', '', '', '` + state + `', 0, 'x', 'x', '', '')`
}
