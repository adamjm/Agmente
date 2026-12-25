package agenda

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// A routine with many runs in one day lists the first MaxRoutineRunsPerDay of them and then one
// "and N more" entry (D-169).
func TestUpcomingCapsRunsPerDay(t *testing.T) {
	ten := func(from, through time.Time) []string {
		out := []string{}
		for i := 0; i < 10; i++ {
			out = append(out, fmt.Sprintf("%02d:00", i+8))
		}
		return out
	}
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	days := Upcoming(now, 1, nil, nil, []Routine{{Name: "Ping", Slots: ten}}, Config{})
	got := days[0].Routines
	if len(got) != MaxRoutineRunsPerDay+1 {
		t.Fatalf("entries = %v, want %d runs and one more-entry", got, MaxRoutineRunsPerDay)
	}
	if got[0] != "Ping 08:00" || got[MaxRoutineRunsPerDay-1] != "Ping 13:00" {
		t.Fatalf("first runs = %v", got[:MaxRoutineRunsPerDay])
	}
	if got[MaxRoutineRunsPerDay] != "Ping and 4 more" {
		t.Fatalf("more-entry = %q", got[MaxRoutineRunsPerDay])
	}
	if strings.Count(strings.Join(got, "|"), "Ping") != MaxRoutineRunsPerDay+1 {
		t.Fatalf("unexpected entries %v", got)
	}
}
