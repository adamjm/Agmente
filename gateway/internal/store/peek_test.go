package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestPeekProjectsMissingFileCreatesNothing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gateway.db")
	got, err := PeekProjects(path)
	if err != nil || got != nil {
		t.Fatalf("missing file: got %v, %v", got, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("PeekProjects created the file: %v", err)
	}
}

func TestPeekProjectsReadsCurrentSchemaWithoutMigrating(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.CreateProject(ctx, Project{ID: "aaa", Name: "Code", Path: "/x/code", Created: "2026-01-01T00:00:00.000Z", Runner: "bob"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateProject(ctx, Project{ID: "bbb", Name: "W", Path: "/x/ws", Created: "2026-01-02T00:00:00.000Z", Runner: "assistant", Kind: KindProductivity}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	got, err := PeekProjects(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []PeekProject{{ID: "aaa", Path: "/x/code", Kind: "", Runner: "bob"}, {ID: "bbb", Path: "/x/ws", Kind: KindProductivity, Runner: "assistant"}}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("row %d: got %+v want %+v", i, got[i], want[i])
		}
	}
}

func TestPeekProjectsOldSchemaWithoutKindOrRunner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE projects (id TEXT PRIMARY KEY, name TEXT NOT NULL, path TEXT NOT NULL UNIQUE, default_mode TEXT, created TEXT NOT NULL)`,
		`INSERT INTO projects (id, name, path, created) VALUES ('old1', 'Old', '/x/old', '2026-01-01')`,
		`PRAGMA user_version = 2`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	got, err := PeekProjects(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != (PeekProject{ID: "old1", Path: "/x/old"}) {
		t.Fatalf("got %+v", got)
	}
	// Still an old schema: nothing was migrated.
	db, _ = sql.Open("sqlite", "file:"+path)
	defer db.Close()
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 2 {
		t.Fatalf("user_version %d, %v", version, err)
	}
}
