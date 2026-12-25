package store

import (
	"context"
	"testing"
)

// TurnSpans returns the turns of a session from its turn_started and turn_ended events only (D-166).
func TestTurnSpansPairStartsAndEnds(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if err := s.CreateProject(ctx, Project{ID: "p1", Name: "p", Path: "/p", Created: "2026-11-07T00:00:00.000Z"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordSession(ctx, "s1", "p1"); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"turn_started", "update", "turn_ended", "turn_started", "turn_started", "turn_ended", "turn_ended"} {
		if _, err := s.AppendEvent(ctx, "s1", kind, []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
	spans, err := s.TurnSpans(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(spans) != 3 {
		t.Fatalf("got %d spans, want 3: %+v", len(spans), spans)
	}
	if spans[0].Turn != 1 || spans[0].Start == "" || spans[0].End == "" {
		t.Fatalf("turn 1 = %+v", spans[0])
	}
	// The second start has no end before the third start, so it stays open.
	if spans[1].Turn != 2 || spans[1].End != "" {
		t.Fatalf("turn 2 = %+v, want open", spans[1])
	}
	if spans[2].Turn != 3 || spans[2].End == "" {
		t.Fatalf("turn 3 = %+v", spans[2])
	}
	none, err := s.TurnSpans(ctx, "unknown")
	if err != nil || len(none) != 0 {
		t.Fatalf("unknown session: %v %v", none, err)
	}
}
