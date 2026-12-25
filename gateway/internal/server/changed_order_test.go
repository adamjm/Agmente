package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"acpcode/gateway/internal/store"
)

// A stored item note tells the open screens to read their items again.
func TestItemNoteTellsTheItemsChanged(t *testing.T) {
	s, _, _, run := noteFixture(t)
	c := testSocket()
	s.changes().subscribe(c)
	if _, err := s.noteCall(context.Background(), run, noteArgs("task", "t1", "Best before 11:00")); err != nil {
		t.Fatal(err)
	}
	want := string(changedMessage(changedItems))
	select {
	case got := <-c.out:
		if string(got) != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no notice after a stored note")
	}
}

// The end of a rehearsal is announced only after the rehearsed mark is stored, so a phone that reads
// at once sees that the routine can be turned on. The notifier is held here: the mark must be stored
// while the notice still waits.
func TestRehearsalIsMarkedBeforeTheNotice(t *testing.T) {
	s, db, _, _ := noteFixture(t)
	ctx := context.Background()
	if _, err := db.AddRoutineVersion(ctx, "routine-1", store.RoutineVersion{SHA256: strings.Repeat("a", 64), Created: "2026-12-24T06:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	n := s.changes()
	n.mu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.finishRun(ctx, runPlan{runID: "run-1", routineID: "routine-1", version: 1, rehearsal: true}, store.RunDone, "")
	}()
	marked := false
	for end := time.Now().Add(3 * time.Second); !marked && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		vs, err := db.RoutineVersions(ctx, "routine-1")
		marked = err == nil && len(vs) == 1 && vs[0].RehearsedAt != ""
	}
	n.mu.Unlock()
	<-done
	if !marked {
		t.Fatal("the notice came before the rehearsed mark")
	}
}
