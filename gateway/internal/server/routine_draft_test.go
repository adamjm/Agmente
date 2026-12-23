package server

import (
	"context"
	"os"
	"testing"
	"time"

	"acpcode/gateway/internal/routines"
	"acpcode/gateway/internal/store"
)

func draftFixture(t *testing.T) (*schedFixture, *draftState) {
	t.Helper()
	f := newSchedFixture(t)
	f.s.wsMCP = nil
	f.s.pushCtx = context.Background()
	f.s.initDrafts()
	ctx := context.Background()
	if err := f.db.CreateProject(ctx, store.Project{ID: "ws", Name: "w", Path: "/w", Created: "2026-12-24T00:00:00Z", Kind: store.KindProductivity}); err != nil {
		t.Fatal(err)
	}
	return f, &draftState{id: "d", who: draftWho, state: draftRunning}
}

func gone(t *testing.T, f *schedFixture, sid string) {
	t.Helper()
	for i := 0; i < 200; i++ {
		pid, err := f.db.SessionProject(context.Background(), sid)
		if err != nil {
			t.Fatal(err)
		}
		if pid == "" && !f.s.isDraftSession(sid) {
			if _, err := os.Stat(f.s.draftSessionPath()); os.IsNotExist(err) {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the draft session was not deleted")
}

// An agent that answers session/new after the draft's time limit: the session is hidden, then
// deleted, and the draft takes no save.
func TestDraftSessionRecordedAfterTheLimitIsDeleted(t *testing.T) {
	f, d := draftFixture(t)
	f.s.endDraft(d, "time_limit") // the session/new has not answered yet
	f.s.draftBound("late", d)
	if !f.s.isDraftSession("late") {
		t.Fatal("the late session is not hidden")
	}
	if err := f.db.RecordSession(context.Background(), "late", "ws"); err != nil {
		t.Fatal(err)
	}
	f.s.draftRecorded(d)
	gone(t, f, "late")
	if _, err := f.s.draftCall(d, []byte(`{}`)); err == nil {
		t.Fatal("a call after the time limit was accepted")
	}
}

// Once the time limit has closed a draft, no save follows, although its state is still running.
func TestClosedDraftRefusesASave(t *testing.T) {
	f, d := draftFixture(t)
	f.s.closeDraft(d)
	if _, err := f.s.draftCall(d, []byte(`{}`)); err == nil || d.calls != 0 {
		t.Fatalf("a closed draft took the call: %v", err)
	}
}

// A run's prompt stays recognisable after its routine, and so its run row, is deleted.
func TestRunTranscriptIsRecognised(t *testing.T) {
	run := []store.Event{turnEvent(routines.FirstPrompt([]byte("a"), []byte("b")))}
	if !isRunTranscript(run) || isRunTranscript([]store.Event{turnEvent("Sort the mail")}) {
		t.Fatal("run prompts and owner messages are not told apart")
	}
}
