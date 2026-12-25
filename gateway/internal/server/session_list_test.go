package server

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/store"
)

// sessionListFixture is a server with two registered projects, each with one recorded session, so the
// handler can be checked for its shape, its cwd filter and its ordering without an agent in sight.
type sessionListFixture struct {
	t   *testing.T
	s   *Server
	db  *store.Store
	ctx context.Context
}

func newSessionListFixture(t *testing.T) *sessionListFixture {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Two project folders under the temp dir, each a registered project with one session in it.
	root := filepath.Join(dir, "projects")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "state", "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx := context.Background()

	f := &sessionListFixture{t: t, db: db, ctx: ctx}
	for name, id := range map[string]string{"alpha": "proj-1", "beta": "proj-2"} {
		pdir := filepath.Join(root, name)
		if err := os.MkdirAll(pdir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := db.CreateProject(ctx, store.Project{ID: id, Name: name, Path: pdir, Created: "2026-12-01T00:00:00.000Z"}); err != nil {
			t.Fatal(err)
		}
	}
	var logs bytes.Buffer
	f.s = &Server{cfg: &config.Config{StateDir: filepath.Join(dir, "state")}, store: db, audit: audit.New(&logs)}
	return f
}

func (f *sessionListFixture) project(id string) *store.Project {
	p, err := f.db.ProjectByID(f.ctx, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *sessionListFixture) record(sessionID, projectID string) {
	if err := f.db.RecordSession(f.ctx, sessionID, projectID); err != nil {
		f.t.Fatal(err)
	}
}

func (f *sessionListFixture) title(sessionID, title string) {
	if err := f.db.SetSessionTitle(f.ctx, sessionID, title); err != nil {
		f.t.Fatal(err)
	}
}

// call runs one session/list request and returns the result, or the error.
func (f *sessionListFixture) call(params string) (any, *rpcError) {
	p, err := jsonv.Parse([]byte(params))
	if err != nil {
		f.t.Fatal(err)
	}
	got, rerr := f.s.sessionList(f.ctx, audit.Who{Identity: "owner", Device: "phone", Scope: config.ScopeFull}, p)
	if rerr != nil {
		return nil, rerr
	}
	return got, nil
}

// rows pulls the sessions out of a result, or fails the test.
func (f *sessionListFixture) rows(t *testing.T, got any) []acpSessionListRow {
	t.Helper()
	m, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("result is not an object: %T", got)
	}
	raw, ok := m["sessions"]
	if !ok {
		t.Fatalf("result has no sessions: %T", got)
	}
	list, ok := raw.([]acpSessionListRow)
	if !ok {
		t.Fatalf("sessions is not a list: %T", raw)
	}
	return list
}

func TestSessionListReturnsAllSessionsNewestFirst(t *testing.T) {
	f := newSessionListFixture(t)
	f.record("sess-1", "proj-1")
	f.title("sess-1", "alpha title")
	f.record("sess-2", "proj-2")
	f.title("sess-2", "beta title")

	got, rerr := f.call(`{}`)
	if rerr != nil {
		t.Fatalf("session/list refused: %+v", rerr)
	}
	sessions := f.rows(t, got)
	if len(sessions) != 2 {
		t.Fatalf("want 2 sessions, got %d: %+v", len(sessions), sessions)
	}
	byID := map[string]acpSessionListRow{}
	for _, s := range sessions {
		byID[s.SessionID] = s
	}
	if s, ok := byID["sess-1"]; !ok || s.Title == nil || *s.Title != "alpha title" {
		t.Fatalf("sess-1 missing or mis-titled: %+v", byID["sess-1"])
	}
	if s, ok := byID["sess-2"]; !ok || s.Title == nil || *s.Title != "beta title" {
		t.Fatalf("sess-2 missing or mis-titled: %+v", byID["sess-2"])
	}
	for id, s := range byID {
		if s.Cwd == "" {
			t.Errorf("session %s has empty cwd", id)
		}
		if s.UpdatedAt == "" {
			t.Errorf("session %s has empty updatedAt", id)
		}
	}
}

func TestSessionListFiltersByCwd(t *testing.T) {
	f := newSessionListFixture(t)
	f.record("sess-1", "proj-1")
	f.record("sess-2", "proj-2")

	got, rerr := f.call(`{"cwd":` + jsonQuote(f.project("proj-1").Path) + `}`)
	if rerr != nil {
		t.Fatalf("session/list refused: %+v", rerr)
	}
	sessions := f.rows(t, got)
	if len(sessions) != 1 {
		t.Fatalf("want 1 session for the cwd, got %d: %+v", len(sessions), sessions)
	}
	if sessions[0].SessionID != "sess-1" {
		t.Fatalf("want sess-1 for the first project's cwd, got %q", sessions[0].SessionID)
	}
	if sessions[0].Cwd != f.project("proj-1").Path {
		t.Fatalf("cwd = %q, want the project path %q", sessions[0].Cwd, f.project("proj-1").Path)
	}
}

func TestSessionListUnknownCwdReturnsEmpty(t *testing.T) {
	f := newSessionListFixture(t)
	f.record("sess-1", "proj-1")

	got, rerr := f.call(`{"cwd":` + jsonQuote(filepath.Join(os.TempDir(), "no-such-project")) + `}`)
	if rerr != nil {
		t.Fatalf("session/list refused: %+v", rerr)
	}
	if sessions := f.rows(t, got); len(sessions) != 0 {
		t.Fatalf("want no sessions for an unknown cwd, got %+v", sessions)
	}
}
