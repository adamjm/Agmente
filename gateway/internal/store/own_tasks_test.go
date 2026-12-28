package store

import (
	"context"
	"testing"
)

// The gateway's own task list (D-180, schema 27): add, finish, reopen, the open limit, the 30 day
// prune and a schema 25 database that gains the table.

func ownTask(id, title, due string) OwnTask {
	return OwnTask{ID: id, Title: title, Due: due, Created: "2026-12-28T09:00:00.000Z", Updated: "2026-12-28T09:00:00.000Z"}
}

// TestMigrateV27: a schema 25 database opens, gains the own_tasks table, and keeps its data.
func TestMigrateV27(t *testing.T) {
	s, path := open(t)
	if _, err := s.db.Exec(`DROP INDEX IF EXISTS own_tasks_client`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP INDEX IF EXISTS own_tasks_done`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE own_tasks`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`PRAGMA user_version = 25`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	again, err := Open(path)
	if err != nil {
		t.Fatalf("a schema 25 database must open: %v", err)
	}
	defer again.Close()
	var version int
	if err := again.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != SchemaVersion {
		t.Fatalf("schema version = %d, %v; want %d", version, err, SchemaVersion)
	}
	if err := again.AddOwnTask(context.Background(), ownTask("0123456789abcdef0123456789abcdef", "after the migration", "")); err != nil {
		t.Fatalf("the table must exist after the migration: %v", err)
	}
}

func TestOwnTaskAddFinishReopen(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	id := "0123456789abcdef0123456789abcdef"
	if err := s.AddOwnTask(ctx, ownTask(id, "Renew passport", "2026-12-30")); err != nil {
		t.Fatal(err)
	}
	got, err := s.OwnTaskOf(ctx, id)
	if err != nil || got == nil || got.Title != "Renew passport" || got.Due != "2026-12-30" || got.DoneAt != "" {
		t.Fatalf("OwnTaskOf = %+v, %v", got, err)
	}
	found, err := s.SetOwnTaskDone(ctx, id, "2026-12-28T10:00:00.000Z", true)
	if err != nil || !found {
		t.Fatalf("finish: found=%v err=%v", found, err)
	}
	got, _ = s.OwnTaskOf(ctx, id)
	if got.DoneAt != "2026-12-28T10:00:00.000Z" {
		t.Fatalf("done_at = %q", got.DoneAt)
	}
	// A second finish keeps the first time: the answer to a repeat is the same.
	if _, err := s.SetOwnTaskDone(ctx, id, "2026-12-28T11:00:00.000Z", true); err != nil {
		t.Fatal(err)
	}
	got, _ = s.OwnTaskOf(ctx, id)
	if got.DoneAt != "2026-12-28T10:00:00.000Z" {
		t.Fatalf("a repeated finish moved done_at to %q", got.DoneAt)
	}
	if _, err := s.SetOwnTaskDone(ctx, id, "2026-12-28T12:00:00.000Z", false); err != nil {
		t.Fatal(err)
	}
	got, _ = s.OwnTaskOf(ctx, id)
	if got.DoneAt != "" {
		t.Fatalf("undo left done_at = %q", got.DoneAt)
	}
	if found, _ := s.SetOwnTaskDone(ctx, "ffffffffffffffffffffffffffffffff", "x", true); found {
		t.Fatal("an unknown task was found")
	}
}

func TestOwnTaskLimitCountsOpenTasksOnly(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	for i := 0; i < OwnTaskLimit; i++ {
		id := hex32(i)
		if err := s.AddOwnTask(ctx, ownTask(id, "task", "")); err != nil {
			t.Fatalf("task %d: %v", i, err)
		}
	}
	if err := s.AddOwnTask(ctx, ownTask(hex32(OwnTaskLimit), "one too many", "")); err != ErrOwnTasksFull {
		t.Fatalf("task over the limit: err = %v, want ErrOwnTasksFull", err)
	}
	if _, err := s.SetOwnTaskDone(ctx, hex32(0), "2026-12-28T10:00:00.000Z", true); err != nil {
		t.Fatal(err)
	}
	if err := s.AddOwnTask(ctx, ownTask(hex32(OwnTaskLimit), "room again", "")); err != nil {
		t.Fatalf("a finished task frees a place: %v", err)
	}
}

// hex32 is a 32 digit lowercase hex id for test i.
func hex32(i int) string {
	const digits = "0123456789abcdef"
	b := make([]byte, 32)
	for k := range b {
		b[k] = '0'
	}
	for k := 31; k >= 0 && i > 0; k-- {
		b[k] = digits[i%16]
		i /= 16
	}
	return string(b)
}

func TestOwnTaskClientIDIsUnique(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	first := ownTask(hex32(1), "milk", "")
	first.ClientID = "6f1c2b3a-4d5e-4f60-8a71-92b3c4d5e6f7"
	if err := s.AddOwnTask(ctx, first); err != nil {
		t.Fatal(err)
	}
	again := ownTask(hex32(2), "milk", "")
	again.ClientID = first.ClientID
	if err := s.AddOwnTask(ctx, again); err == nil {
		t.Fatal("two tasks with one client id were stored")
	}
}

func TestPruneOwnTasksKeepsOpenAndRecentDone(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	open1 := ownTask(hex32(1), "open", "")
	old := ownTask(hex32(2), "old done", "")
	recent := ownTask(hex32(3), "recent done", "")
	for _, tk := range []OwnTask{open1, old, recent} {
		if err := s.AddOwnTask(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	s.SetOwnTaskDone(ctx, old.ID, "2026-11-01T10:00:00.000Z", true)
	s.SetOwnTaskDone(ctx, recent.ID, "2026-12-27T10:00:00.000Z", true)
	n, err := s.PruneOwnTasks(ctx, "2026-11-28T00:00:00.000Z")
	if err != nil || n != 1 {
		t.Fatalf("prune = %d, %v; want 1", n, err)
	}
	if got, _ := s.OwnTaskOf(ctx, old.ID); got != nil {
		t.Fatal("a task done 30 days ago was kept")
	}
	if got, _ := s.OwnTaskOf(ctx, open1.ID); got == nil {
		t.Fatal("an open task was pruned")
	}
	if got, _ := s.OwnTaskOf(ctx, recent.ID); got == nil {
		t.Fatal("a recently done task was pruned")
	}
}
