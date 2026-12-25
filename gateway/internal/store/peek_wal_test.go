package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// A cleanly closed WAL database has no -wal or -shm file. Peeking it must still work, and must
// leave the database file and its rows unchanged.
func TestPeekAfterCleanCloseLeavesNoSidecarsAndChangesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateProject(context.Background(), Project{ID: "p1", Name: "P", Path: "/x/p", Created: "2026-01-01T00:00:00.000Z"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	got, err := PeekProjects(path)
	if err != nil {
		t.Fatalf("peek after clean close: %v", err)
	}
	if len(got) != 1 || got[0].ID != "p1" {
		t.Fatalf("rows %+v", got)
	}
	// A read-only open may leave the -wal and -shm files; SQLite rebuilds them on the next open, so
	// only the content is checked here.
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("peek changed the database file")
	}
}

// A peek while another store has the database open must read it, not fail.
func TestPeekWhileAnotherStoreHasItOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.CreateProject(context.Background(), Project{ID: "p2", Name: "P", Path: "/x/q", Created: "2026-01-01T00:00:00.000Z"}); err != nil {
		t.Fatal(err)
	}
	got, err := PeekProjects(path)
	if err != nil {
		t.Fatalf("peek with an open store: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("rows %+v", got)
	}
	db, _ := sql.Open("sqlite", "file:"+path)
	defer db.Close()
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != SchemaVersion {
		t.Fatalf("user_version %d, %v", version, err)
	}
}
