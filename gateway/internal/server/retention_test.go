package server

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/mapping"
	"acpcode/gateway/internal/store"
)

const (
	retMapped  = "0123456789abcdef0123456789abcdef" // has a mapping file: its items stay
	retGone    = "fedcba9876543210fedcba9876543210" // no mapping: its items go
	retMapping = `{"tasks": {"tool": "t", "fields": {"id": "a", "title": "b"}}}`
)

// retFixture is a store, a mappings folder and a server with the sweep's inputs.
type retFixture struct {
	t   *testing.T
	st  *store.Store
	srv *Server
	buf *bytes.Buffer
	now time.Time
}

func newRetFixture(t *testing.T) *retFixture {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	// The store stamps session activity with the real clock, so "now" for the sweep is well after it.
	now := time.Now().UTC().Add(100 * 24 * time.Hour)
	created := now.Add(-90 * 24 * time.Hour).Format(time.RFC3339)
	if err := st.CreateProject(ctx, store.Project{ID: "aaaaaaaaaaaa", Name: "ws", Path: dir, Created: created}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutRoutine(ctx, store.Routine{ID: "0123456789ab", Name: "r", Schedule: `{}`, Timezone: "UTC", Created: created, Updated: created}); err != nil {
		t.Fatal(err)
	}
	if err := mapping.Save(mapping.Dir(dir), retMapped, []byte(retMapping)); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	srv := &Server{store: st, audit: audit.New(&buf), cfg: &config.Config{StateDir: dir}}
	return &retFixture{t: t, st: st, srv: srv, buf: &buf, now: now}
}

// run stores one routine run with a session of events. state "running" leaves it open; any other
// state ends it at endedAgo before now.
func (f *retFixture) run(id, sid, state string, startedAgo, endedAgo time.Duration) {
	f.t.Helper()
	ctx := context.Background()
	started := f.now.Add(-startedAgo).Format(time.RFC3339Nano)
	if _, err := f.st.InsertRun(ctx, store.Run{ID: id, RoutineID: "0123456789ab", Slot: id, Trigger: store.TriggerSchedule,
		Version: 1, State: store.RunRunning, Started: started}); err != nil {
		f.t.Fatal(err)
	}
	if err := f.st.RecordSession(ctx, sid, "aaaaaaaaaaaa"); err != nil {
		f.t.Fatal(err)
	}
	if err := f.st.SetRunSession(ctx, id, sid); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.st.AppendEvent(ctx, sid, "update", []byte(`{"method":"session/update"}`)); err != nil {
		f.t.Fatal(err)
	}
	if state != store.RunRunning {
		ended := f.now.Add(-endedAgo).Format(time.RFC3339Nano)
		if err := f.st.FinishRun(ctx, id, store.RunEnd{State: state, Ended: ended}); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *retFixture) sessionExists(sid string) bool {
	f.t.Helper()
	pid, err := f.st.SessionProject(context.Background(), sid)
	if err != nil {
		f.t.Fatal(err)
	}
	return pid != ""
}

func (f *retFixture) items(serverID string) int {
	f.t.Helper()
	ids, err := f.st.ItemServerIDs(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	for _, id := range ids {
		if id == serverID {
			return 1
		}
	}
	return 0
}

// TestRetention: runs ended more than 30 days ago lose their session, finished recent runs and running
// runs keep theirs, and items of a server with no mapping go while a mapped server keeps its items.
// The counts are exact, so a sweep that deletes too much or nothing fails.
func TestRetention(t *testing.T) {
	f := newRetFixture(t)
	day := 24 * time.Hour
	f.run("run-old-done", "sess-old-done", store.RunDone, 40*day, 31*day)
	f.run("run-old-failed", "sess-old-failed", store.RunFailed, 40*day, 31*day)
	f.run("run-recent", "sess-recent", store.RunDone, 30*day, 29*day)
	f.run("run-open", "sess-open", store.RunRunning, 60*day, 0)
	ctx := context.Background()
	for _, sid := range []string{retMapped, retGone} {
		if err := f.st.ReplaceItems(ctx, store.ItemSource{ServerID: sid, Kind: "task", FetchedAt: "2026-12-20T00:00:00Z", Checked: "2026-12-20T00:00:00Z"},
			[]store.Item{{ItemID: "t1", Data: `{"id":"t1"}`}}); err != nil {
			t.Fatal(err)
		}
	}

	if err := f.srv.retentionSweep(ctx, f.now); err != nil {
		t.Fatal(err)
	}

	if f.sessionExists("sess-old-done") || f.sessionExists("sess-old-failed") {
		t.Fatal("a run session older than 30 days was kept")
	}
	if !f.sessionExists("sess-recent") {
		t.Fatal("a run session ended 29 days ago was deleted")
	}
	if !f.sessionExists("sess-open") {
		t.Fatal("a running run's session was deleted")
	}
	if f.items(retGone) != 0 {
		t.Fatal("the items of a server with no mapping were kept")
	}
	if f.items(retMapped) != 1 {
		t.Fatal("the items of a mapped server were deleted")
	}
	if got := bytes.Count(f.buf.Bytes(), []byte(`"retention_sweep"`)); got != 1 {
		t.Fatalf("retention_sweep audit lines = %d, want 1", got)
	}
	if !bytes.Contains(f.buf.Bytes(), []byte("run_sessions=2 item_servers=1")) {
		t.Fatalf("audit counts wrong: %s", f.buf.String())
	}

	// A second pass removes nothing and writes no audit line.
	f.buf.Reset()
	if err := f.srv.retentionSweep(ctx, f.now); err != nil {
		t.Fatal(err)
	}
	if f.buf.Len() != 0 {
		t.Fatalf("an idle pass wrote audit lines: %s", f.buf.String())
	}
}

func (f *retFixture) sweep(now time.Time) {
	f.t.Helper()
	if err := f.srv.retentionSweep(context.Background(), now); err != nil {
		f.t.Fatal(err)
	}
}

func (f *retFixture) runSessionID(id string) string {
	f.t.Helper()
	r, err := f.st.GetRun(context.Background(), id)
	if err != nil || r == nil {
		f.t.Fatalf("run %s: %v", id, err)
	}
	return r.SessionID
}

// A run the owner used after it ended is kept for 30 days after that use, not after the run.
func TestRetentionKeepsAContinuedRunSession(t *testing.T) {
	f := newRetFixture(t)
	f.now = time.Now().UTC()
	f.run("run-used", "sess-used", store.RunDone, 41*24*time.Hour, 40*24*time.Hour) // its event is stamped now
	f.sweep(f.now.Add(29 * 24 * time.Hour))
	if !f.sessionExists("sess-used") {
		t.Fatal("a session used 29 days ago was deleted")
	}
	f.sweep(f.now.Add(31 * 24 * time.Hour))
	if f.sessionExists("sess-used") {
		t.Fatal("a session unused for 31 days was kept")
	}
	if got := f.runSessionID("run-used"); got != "" {
		t.Fatalf("the run still names the deleted session %q", got)
	}
}

// An old run session with anything open is kept.
func TestRetentionKeepsASessionInUse(t *testing.T) {
	cases := map[string]func(s *Server, sid string){
		"turn": func(s *Server, sid string) {
			s.agents = agentWith(func(a *projectAgent) { a.pending = map[int64]*pendingRequest{1: {turn: sid}} })
		},
		"request": func(s *Server, sid string) {
			s.agents = agentWith(func(a *projectAgent) { a.pending = map[int64]*pendingRequest{1: {sid: sid}} })
		},
		"load request": func(s *Server, sid string) {
			s.agents = agentWith(func(a *projectAgent) { a.pending = map[int64]*pendingRequest{1: {session: sid}} })
		},
		"load": func(s *Server, sid string) {
			s.agents = agentWith(func(a *projectAgent) { a.reloads = map[string]*reload{sid: {}} })
		},
		"live": func(s *Server, sid string) {
			s.agents = agentWith(func(a *projectAgent) { a.live = map[string]*liveSession{sid: {}} })
		},
		"approval":    func(s *Server, sid string) { s.perms = map[string]*permission{"p": {session: sid}} },
		"elicitation": func(s *Server, sid string) { s.elics = map[string]*elicitation{"e": {session: sid}} },
		"subscriber": func(s *Server, sid string) {
			s.subs = map[string]map[*client]*subscription{sid: {&client{}: &subscription{}}}
		},
	}
	for name, open := range cases {
		t.Run(name, func(t *testing.T) {
			f := newRetFixture(t)
			f.run("run-1", "sess-1", store.RunDone, 40*24*time.Hour, 31*24*time.Hour)
			open(f.srv, "sess-1")
			f.sweep(f.now)
			if !f.sessionExists("sess-1") || f.runSessionID("run-1") != "sess-1" {
				t.Fatal("a session in use was deleted")
			}
		})
	}
}

func agentWith(set func(*projectAgent)) map[string]*projectAgent {
	a := &projectAgent{}
	set(a)
	return map[string]*projectAgent{"p": a}
}

// A mapping that cannot be read keeps its items.
func TestRetentionKeepsItemsOfAnUnreadableMapping(t *testing.T) {
	f := newRetFixture(t)
	dir := mapping.Dir(f.srv.cfg.StateDir)
	if err := os.WriteFile(filepath.Join(dir, retGone+".json"), []byte(`{"tasks":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.st.ReplaceItems(context.Background(), store.ItemSource{ServerID: retGone, Kind: "task", FetchedAt: "2026-12-20T00:00:00Z", Checked: "2026-12-20T00:00:00Z"},
		[]store.Item{{ItemID: "t1", Data: `{}`}}); err != nil {
		t.Fatal(err)
	}
	f.sweep(f.now)
	if f.items(retGone) != 1 {
		t.Fatal("items were deleted while the mapping could not be read")
	}
}
