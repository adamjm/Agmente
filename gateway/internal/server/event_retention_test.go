package server

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/proposals"
	"acpcode/gateway/internal/store"
)

// retentionEventsFixture has a code project and the workspace, with sessions of each state.
type retentionEventsFixture struct {
	srv *Server
	st  *store.Store
	buf *bytes.Buffer
	ctx context.Context
}

func newRetentionEventsFixture(t *testing.T, days int64) *retentionEventsFixture {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	created := time.Now().UTC().Format(time.RFC3339)
	for _, p := range []store.Project{
		{ID: "aaaaaaaaaaaa", Name: "code", Path: filepath.Join(dir, "code"), Created: created},
		{ID: "bbbbbbbbbbbb", Name: "ws", Path: filepath.Join(dir, "ws"), Created: created, Kind: store.KindProductivity},
	} {
		if err := st.CreateProject(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	for _, sid := range []string{"idle", "busy", "proposal", "workspace"} {
		pid := "aaaaaaaaaaaa"
		if sid == "workspace" {
			pid = "bbbbbbbbbbbb"
		}
		if err := st.RecordSession(ctx, sid, pid); err != nil {
			t.Fatal(err)
		}
		if _, err := st.AppendEvent(ctx, sid, "turn_ended", []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
	p := proposals.NewProposal
	prop, err := p(proposals.NewInput{
		ID: "0123456789abcdef", GroupID: "0123456789abcdef", RunID: "run1", RoutineID: "routine1",
		SessionID: "proposal", ServerID: "mail", Tool: "send_reply", Args: json.RawMessage(`{"x":1}`),
		Created: time.Now(), Expires: time.Now().Add(12 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.InsertProposal(ctx, store.StoredProposal{Proposal: prop, Summary: "s"}); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	cfg := &config.Config{StateDir: dir}
	cfg.Limits.EventRetentionDays = days
	srv := &Server{store: st, audit: audit.New(&buf), cfg: cfg, subs: map[string]map[*client]*subscription{}}
	srv.subs["busy"] = map[*client]*subscription{new(client): nil} // a socket is subscribed
	return &retentionEventsFixture{srv: srv, st: st, buf: &buf, ctx: ctx}
}

// T-121: retention on, with an old session, an open approval and a pending proposal: only the old
// one is removed, and the workspace's sessions keep their own rule.
func TestEventRetentionRemovesOnlyTheIdleSession(t *testing.T) {
	f := newRetentionEventsFixture(t, 7)
	// Ten days on: every session was last used "now", so all are older than the seven-day cutoff.
	removed, err := f.srv.eventRetentionSweep(f.ctx, time.Now().Add(10*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Fatalf("removed %d sessions, want 1", removed)
	}
	for sid, want := range map[string]string{"idle": "", "busy": "aaaaaaaaaaaa", "proposal": "aaaaaaaaaaaa", "workspace": "bbbbbbbbbbbb"} {
		got, err := f.st.SessionProject(f.ctx, sid)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("session %s project = %q, want %q", sid, got, want)
		}
	}
	line := f.buf.String()
	if !bytes.Contains([]byte(line), []byte(`"event":"session_expired"`)) || !bytes.Contains([]byte(line), []byte(`"project":"aaaaaaaaaaaa"`)) {
		t.Fatalf("no session_expired line for the project: %s", line)
	}
	if bytes.Contains([]byte(line), []byte("idle")) {
		t.Fatalf("the audit line names a session: %s", line)
	}
}

// Off by default: with the limit at 0 the daily sweep does nothing.
func TestEventRetentionOffRemovesNothing(t *testing.T) {
	f := newRetentionEventsFixture(t, 0)
	if f.srv.eventRetentionDue(time.Now()) {
		t.Fatal("the sweep is due with the limit off")
	}
	if err := f.srv.retentionSweep(f.ctx, time.Now().Add(10*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.SessionProject(f.ctx, "idle"); got == "" {
		t.Fatal("a session was removed with the limit off")
	}
}

// The sweep runs once a day, not on every pass.
func TestEventRetentionRunsOncePerDay(t *testing.T) {
	f := newRetentionEventsFixture(t, 7)
	now := time.Now()
	if !f.srv.eventRetentionDue(now) {
		t.Fatal("the first pass is due")
	}
	if f.srv.eventRetentionDue(now.Add(time.Hour)) {
		t.Fatal("a second pass within a day is not due")
	}
	if !f.srv.eventRetentionDue(now.Add(25 * time.Hour)) {
		t.Fatal("a pass a day later is due")
	}
}
