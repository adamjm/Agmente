package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// boolPtr returns a pointer to v, for the optional flags of the tool rules.
func boolPtr(v bool) *bool { return &v }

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

// A new session asks the phone: its stored setting reads as off (simplify 5, D-179).
func TestSessionAutoApproveDefaultsOff(t *testing.T) {
	s := newAutoApproveStore(t)
	got, err := s.SessionAutoApprove(context.Background(), "s1")
	if err != nil || got {
		t.Fatalf("a new session acts without asking = %v, %v; want off", got, err)
	}
}

// Set on and set off are both kept; each replaces the last.
func TestSessionAutoApproveSetOnAndOff(t *testing.T) {
	s := newAutoApproveStore(t)
	ctx := context.Background()

	if err := s.SetSessionAutoApprove(ctx, "s1", true); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SessionAutoApprove(ctx, "s1"); err != nil || !got {
		t.Fatalf("after set on: %v, %v; want on", got, err)
	}

	if err := s.SetSessionAutoApprove(ctx, "s1", false); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SessionAutoApprove(ctx, "s1"); err != nil || got {
		t.Fatalf("after set off: %v, %v; want off", got, err)
	}
}

// An unknown session reads as off, and setting it changes no row.
func TestSessionAutoApproveUnknownSession(t *testing.T) {
	s := newAutoApproveStore(t)
	ctx := context.Background()

	if err := s.SetSessionAutoApprove(ctx, "unknown", true); err != nil {
		t.Fatalf("setting an unknown session returned %v; the caller checks existence", err)
	}
	if got, err := s.SessionAutoApprove(ctx, "unknown"); err != nil || got {
		t.Fatalf("after setting an unknown session: %v, %v; want off and no row", got, err)
	}
}

// The value is per session: setting one session leaves another off.
func TestSessionAutoApproveIsPerSession(t *testing.T) {
	s := newAutoApproveStore(t)
	ctx := context.Background()
	if err := s.RecordSession(ctx, "s2", "aaaaaaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSessionAutoApprove(ctx, "s1", true); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SessionAutoApprove(ctx, "s2"); err != nil || got {
		t.Fatalf("s2 = %v, %v; want off", got, err)
	}
}

// Deleting a session removes its value with its row. A session recorded again under the same id
// starts off.
func TestSessionAutoApproveGoneWithDeletedSession(t *testing.T) {
	s := newAutoApproveStore(t)
	ctx := context.Background()
	if err := s.SetSessionAutoApprove(ctx, "s1", true); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSession(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SessionAutoApprove(ctx, "s1"); err != nil || got {
		t.Fatalf("after delete: %v, %v; want off", got, err)
	}
	if err := s.RecordSession(ctx, "s1", "aaaaaaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SessionAutoApprove(ctx, "s1"); err != nil || got {
		t.Fatalf("a session recorded again = %v, %v; want off", got, err)
	}
}

// A schema 24 database may hold the old project switch and session settings. Opening it migrates it
// to 26, which clears all of them, so no session acts without asking unless its owner turns it on
// after the upgrade (simplify 5, D-179). Sessions can then be turned on again.
func TestMigrationClearsTheProjectSwitchAndSessionSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "gateway.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.CreateProject(ctx, Project{ID: "dddddddddddd", Name: "old", Path: "/r/d", Created: time.Now().UTC().Format(time.RFC3339), Runner: "bob"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordSession(ctx, "on-session", "dddddddddddd"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordSession(ctx, "off-session", "dddddddddddd"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE projects SET auto_approve = 1 WHERE id = 'dddddddddddd'`); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSessionAutoApprove(ctx, "on-session", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`PRAGMA user_version = 24`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s, err = Open(path)
	if err != nil {
		t.Fatalf("a schema 24 database must open: %v", err)
	}
	defer s.Close()
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 27 {
		t.Fatalf("schema version = %d, %v; want 27", version, err)
	}
	var projectSwitch any
	if err := s.db.QueryRow(`SELECT auto_approve FROM projects WHERE id = 'dddddddddddd'`).Scan(&projectSwitch); err != nil || projectSwitch != nil {
		t.Fatalf("the project switch after migration = %v, %v; want NULL", projectSwitch, err)
	}
	if got, err := s.SessionAutoApprove(ctx, "on-session"); err != nil || got {
		t.Fatalf("a session that was on, after migration = %v, %v; want off", got, err)
	}
	if got, err := s.SessionAutoApprove(ctx, "off-session"); err != nil || got {
		t.Fatalf("an existing session after migration = %v, %v; want off", got, err)
	}
	if err := s.SetSessionAutoApprove(ctx, "on-session", true); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SessionAutoApprove(ctx, "on-session"); err != nil || !got {
		t.Fatalf("after turning it on again, migrated database = %v, %v; want on", got, err)
	}
}

// A fresh database is created at schema 27, where every session asks by default.
func TestFreshDatabaseIsSchema27(t *testing.T) {
	s := newAutoApproveStore(t)
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 27 {
		t.Fatalf("fresh schema version = %d, %v; want 27", version, err)
	}
}
