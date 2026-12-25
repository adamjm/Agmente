package server

import (
	"testing"
	"time"

	"acpcode/gateway/internal/store"
)

// fakeAgent is a project agent of project pid with nothing running; tests add to it under a.mu.
func fakeAgent(s *Server, pid string) *projectAgent {
	a := &projectAgent{id: pid, key: pid, s: s, pending: map[int64]*pendingRequest{}, reloads: map[string]*reload{}}
	s.mu.Lock()
	if s.agents == nil {
		s.agents = map[string]*projectAgent{}
	}
	s.agents[pid] = a
	s.mu.Unlock()
	return a
}

// A turn that is registered before the check keeps its session, whatever its age.
func TestDeleteMarkKeepsASessionWithATurn(t *testing.T) {
	f := newRetentionEventsFixture(t, 7)
	a := fakeAgent(f.srv, "aaaaaaaaaaaa")
	a.mu.Lock()
	a.pending[1] = &pendingRequest{sid: "idle", turn: "idle"}
	a.mu.Unlock()
	removed, err := f.srv.eventRetentionSweep(f.ctx, time.Now().Add(10*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if removed != 0 {
		t.Fatalf("removed %d sessions while a turn was running", removed)
	}
	if got, _ := f.st.SessionProject(f.ctx, "idle"); got == "" {
		t.Fatal("a session with a running turn was deleted")
	}
	if f.srv.isDeleting("idle") {
		t.Fatal("the mark is not released after a kept session")
	}
}

// While a sweep is checking a session, a request for that session is refused, not admitted: the
// sweep holds the agent's lock in the check, and the request's check sees the mark. The test holds the
// lock itself, so the sweep is parked inside the check, deterministically.
func TestDeleteMarkRefusesAdmissionWhileTheSweepChecks(t *testing.T) {
	f := newRetentionEventsFixture(t, 7)
	a := fakeAgent(f.srv, "aaaaaaaaaaaa")
	a.mu.Lock()
	done := make(chan int, 1)
	go func() {
		n, _ := f.srv.eventRetentionSweep(f.ctx, time.Now().Add(10*24*time.Hour))
		done <- n
	}()
	waitForMark(t, func() bool { return f.srv.isDeleting("idle") }, "the sweep claims the session")
	if !a.refusesDeleting("idle") {
		t.Fatal("a request for a session being checked is admitted")
	}
	a.mu.Unlock()
	if n := <-done; n != 1 {
		t.Fatalf("the sweep removed %d sessions, want the idle one", n)
	}
	if f.srv.isDeleting("idle") {
		t.Fatal("the mark is not released after the sweep")
	}
	if got, _ := f.st.SessionProject(f.ctx, "idle"); got != "" {
		t.Fatal("the idle session should be gone")
	}
}

// A slow agent of one project does not delay a sweep of another project's session. Only the session's
// own project's agents are locked by the check.
func TestSlowProjectDoesNotDelayAnotherProject(t *testing.T) {
	f := newRetentionEventsFixture(t, 7)
	slow := fakeAgent(f.srv, "aaaaaaaaaaaa")
	fakeAgent(f.srv, "bbbbbbbbbbbb")
	slow.mu.Lock() // project A's agent is stuck
	defer slow.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := f.srv.expireIfIdle(f.ctx, store.SessionActivity{SessionID: "workspace", ProjectID: "bbbbbbbbbbbb", Kind: store.KindProductivity}); err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a sweep of project B waited for project A's agent")
	}
	if got, _ := f.st.SessionProject(f.ctx, "workspace"); got != "" {
		t.Fatal("the workspace session should have gone")
	}
}

// claimDelete refuses a second delete of the same session until the first releases it.
func TestClaimDeleteIsExclusive(t *testing.T) {
	var s Server
	if !s.claimDelete("x") {
		t.Fatal("first claim refused")
	}
	if s.claimDelete("x") {
		t.Fatal("a second claim is granted while the first runs")
	}
	s.releaseDelete("x")
	if s.isDeleting("x") || !s.claimDelete("x") {
		t.Fatal("the mark is not released")
	}
}

func waitForMark(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}
