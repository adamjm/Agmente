package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// boolPtr returns a pointer to v, for the tri-state auto-approve setting.
func boolPtr(v bool) *bool { return &v }

// autoApproveString renders the tri-state for test messages: "inherit", "on" or "off".
func autoApproveString(v *bool) string {
	switch {
	case v == nil:
		return "inherit"
	case *v:
		return "on"
	default:
		return "off"
	}
}

// newAutoApproveStore opens a store with one project and one recorded session "s1".
func newAutoApproveStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "state", "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx := context.Background()
	if err := s.CreateProject(ctx, Project{ID: "aaaaaaaaaaaa", Name: "p", Path: "/r/p", Created: time.Now().UTC().Format(time.RFC3339), Runner: "bob"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordSession(ctx, "s1", "aaaaaaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	return s
}

// A new session inherits the project's switch: its stored value is nil.
func TestSessionAutoApproveDefaultsToInherit(t *testing.T) {
	s := newAutoApproveStore(t)
	got, err := s.SessionAutoApprove(context.Background(), "s1")
	if err != nil || got != nil {
		t.Fatalf("a new session's auto-approve = %s, %v; want inherit", autoApproveString(got), err)
	}
}

// Set on and set off are both kept; each replaces the last.
func TestSessionAutoApproveSetOnAndOff(t *testing.T) {
	s := newAutoApproveStore(t)
	ctx := context.Background()

	if err := s.SetSessionAutoApprove(ctx, "s1", boolPtr(true)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SessionAutoApprove(ctx, "s1"); err != nil || got == nil || !*got {
		t.Fatalf("after set on: %s, %v; want on", autoApproveString(got), err)
	}

	if err := s.SetSessionAutoApprove(ctx, "s1", boolPtr(false)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SessionAutoApprove(ctx, "s1"); err != nil || got == nil || *got {
		t.Fatalf("after set off: %s, %v; want off", autoApproveString(got), err)
	}
}

// Clearing (nil) returns the session to inherit, and the value reads back as nil.
func TestSessionAutoApproveClearReturnsToInherit(t *testing.T) {
	s := newAutoApproveStore(t)
	ctx := context.Background()

	if err := s.SetSessionAutoApprove(ctx, "s1", boolPtr(true)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSessionAutoApprove(ctx, "s1", nil); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SessionAutoApprove(ctx, "s1"); err != nil || got != nil {
		t.Fatalf("after clear: %s, %v; want inherit", autoApproveString(got), err)
	}
}

// An unknown session reads as inherit, and setting it writes no row.
func TestSessionAutoApproveUnknownSession(t *testing.T) {
	s := newAutoApproveStore(t)
	ctx := context.Background()

	if got, err := s.SessionAutoApprove(ctx, "unknown"); err != nil || got != nil {
		t.Fatalf("an unknown session = %s, %v; want inherit", autoApproveString(got), err)
	}
	if err := s.SetSessionAutoApprove(ctx, "unknown", boolPtr(true)); err != nil {
		t.Fatalf("setting an unknown session returned %v; the caller checks existence", err)
	}
	if got, err := s.SessionAutoApprove(ctx, "unknown"); err != nil || got != nil {
		t.Fatalf("after setting an unknown session: %s, %v; want inherit and no row", autoApproveString(got), err)
	}
}

// The value is per session: setting one session leaves another at inherit.
func TestSessionAutoApproveIsPerSession(t *testing.T) {
	s := newAutoApproveStore(t)
	ctx := context.Background()
	if err := s.RecordSession(ctx, "s2", "aaaaaaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSessionAutoApprove(ctx, "s1", boolPtr(true)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SessionAutoApprove(ctx, "s2"); err != nil || got != nil {
		t.Fatalf("s2 = %s, %v; want inherit", autoApproveString(got), err)
	}
}

// Deleting a session removes its value with its row. A session recorded again under the same id
// starts at inherit.
func TestSessionAutoApproveGoneWithDeletedSession(t *testing.T) {
	s := newAutoApproveStore(t)
	ctx := context.Background()
	if err := s.SetSessionAutoApprove(ctx, "s1", boolPtr(false)); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSession(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SessionAutoApprove(ctx, "s1"); err != nil || got != nil {
		t.Fatalf("after delete: %s, %v; want inherit", autoApproveString(got), err)
	}
	if err := s.RecordSession(ctx, "s1", "aaaaaaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SessionAutoApprove(ctx, "s1"); err != nil || got != nil {
		t.Fatalf("a session recorded again = %s, %v; want inherit", autoApproveString(got), err)
	}
}

// A schema 11 database has no auto_approve column. Opening it migrates it to 12, its existing
// sessions read as inherit, and the setting can be stored afterwards.
func TestSchema11SessionsReadAsInheritAfterMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "gateway.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.CreateProject(ctx, Project{ID: "dddddddddddd", Name: "old", Path: "/r/d", Created: time.Now().UTC().Format(time.RFC3339), Runner: "bob"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordSession(ctx, "old-session", "dddddddddddd"); err != nil {
		t.Fatal(err)
	}
	dropV13(t, s.db) // schema 13 is taken off too: reopening would re-run its steps
	if _, err := s.db.Exec(`ALTER TABLE sessions DROP COLUMN auto_approve`); err != nil {
		t.Fatal(err)
	}
	dropItems(t, s.db)
	if _, err := s.db.Exec(`DROP TABLE device_key_nonces`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE device_keys`); err != nil {
		t.Fatal(err)
	}
	dropOwnerOff(t, s.db)
	if _, err := s.db.Exec(`PRAGMA user_version = 11`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s, err = Open(path)
	if err != nil {
		t.Fatalf("a schema 11 database must open: %v", err)
	}
	defer s.Close()
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 24 {
		t.Fatalf("schema version = %d, %v; want 24", version, err)
	}
	if got, err := s.SessionAutoApprove(ctx, "old-session"); err != nil || got != nil {
		t.Fatalf("an existing session after migration = %s, %v; want inherit", autoApproveString(got), err)
	}
	if err := s.SetSessionAutoApprove(ctx, "old-session", boolPtr(true)); err != nil {
		t.Fatalf("set after migration: %v", err)
	}
	if got, err := s.SessionAutoApprove(ctx, "old-session"); err != nil || got == nil || !*got {
		t.Fatalf("after set on, migrated database = %s, %v; want on", autoApproveString(got), err)
	}
}

// A fresh database is created at schema 12 with the column, so the migration path is not needed.
func TestFreshDatabaseIsSchema12(t *testing.T) {
	s := newAutoApproveStore(t)
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 24 {
		t.Fatalf("fresh schema version = %d, %v; want 24", version, err)
	}
}
