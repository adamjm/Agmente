package agenda

import (
	"testing"
	"time"

	"acpcode/gateway/internal/mapping"
)

// Santiago skips midnight on 6 September 2026: each day must still be its own date.
func TestUpcomingWhereMidnightIsSkipped(t *testing.T) {
	l, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 4, 12, 0, 0, 0, l)
	days := Upcoming(now, 3, nil, nil, []Routine{{Name: "Sunday", Weekdays: []int{7}}}, Config{Location: l})
	for i, want := range []string{"2026-09-05", "2026-09-06", "2026-09-07"} {
		if days[i].Date != want {
			t.Errorf("day %d = %s, want %s", i, days[i].Date, want)
		}
	}
	if len(days[1].Routines) != 1 {
		t.Errorf("Sunday routines = %v", days[1].Routines)
	}
	late := Event{Event: mapping.Event{ID: "a", Start: time.Date(2026, 9, 5, 23, 15, 0, 0, l), End: time.Date(2026, 9, 5, 23, 45, 0, 0, l)}}
	days = Upcoming(now, 2, []Event{late}, nil, nil, Config{Location: l})
	if len(days[0].Events) != 1 || len(days[1].Events) != 0 {
		t.Errorf("a late Saturday event: Saturday %d, Sunday %d", len(days[0].Events), len(days[1].Events))
	}
}

func TestUpcomingMultiDayAllDayAcrossSpringChange(t *testing.T) {
	cfg := cfgLondon(t)
	days := Upcoming(at(t, "2026-03-27T08:00"), 4, []Event{allDay(t, "a", "A", "2026-03-29", 2)}, nil, nil, cfg)
	for i, want := range []int{0, 1, 1, 0} {
		if len(days[i].Events) != want {
			t.Errorf("%s: %d events, want %d", days[i].Date, len(days[i].Events), want)
		}
	}
}

func TestFlagsNoTimeSeventhDay(t *testing.T) {
	cfg := cfgLondon(t)
	tasks := []Task{task(t, "7", "Seventh", "2026-12-31T00:00", false), task(t, "8", "Eighth", "2027-01-01T00:00", false)}
	Flag(at(t, "2026-12-24T07:00"), nil, tasks, cfg)
	if !hasFlag(tasks[0].Flags, "no_time") || hasFlag(tasks[1].Flags, "no_time") {
		t.Errorf("flags = %v, %v", tasks[0].Flags, tasks[1].Flags)
	}
}

func TestFlagsClashOncePerEvent(t *testing.T) {
	events := []Event{
		timed(t, "a", "A", "2026-12-24T10:00", "2026-12-24T12:00"),
		timed(t, "b", "B", "2026-12-24T10:15", "2026-12-24T12:00"),
		timed(t, "c", "C", "2026-12-24T10:30", "2026-12-24T12:00"),
	}
	Flag(at(t, "2026-12-24T07:00"), events, nil, cfgLondon(t))
	if len(events[2].Flags) != 1 {
		t.Errorf("flags = %v, want one clash", events[2].Flags)
	}
}
