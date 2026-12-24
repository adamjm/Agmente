package agenda

import (
	"testing"
	"time"
	_ "time/tzdata" // the test must not depend on the host's zone files

	"acpcode/gateway/internal/mapping"
)

func london(t *testing.T) *time.Location {
	t.Helper()
	l, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// at parses a local time in London, "2006-01-02T15:04".
func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.ParseInLocation("2006-01-02T15:04", s, london(t))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func cfgLondon(t *testing.T) Config {
	return Config{Location: london(t), EarlyBefore: "09:00"}
}

func timed(t *testing.T, id, title, start, end string) Event {
	return Event{ServerID: "s", Event: mapping.Event{ID: id, Title: title, Start: at(t, start), End: at(t, end)}}
}

func allDay(t *testing.T, id, title, start string, days int) Event {
	d, err := time.ParseInLocation("2006-01-02", start, london(t))
	if err != nil {
		t.Fatal(err)
	}
	s := d
	return Event{ServerID: "s", Event: mapping.Event{ID: id, Title: title, Start: s,
		End: time.Date(s.Year(), s.Month(), s.Day()+days, 0, 0, 0, 0, london(t)), AllDay: true}}
}

func task(t *testing.T, id, title, due string, done bool) Task {
	tk := Task{ServerID: "s", Task: mapping.Task{ID: id, Title: title, Done: done}}
	if due != "" {
		d := at(t, due)
		tk.Due = &d
	}
	return tk
}

func hasFlag(flags []string, want string) bool {
	for _, f := range flags {
		if f == want {
			return true
		}
	}
	return false
}

func TestFlagsClash(t *testing.T) {
	cfg := cfgLondon(t)
	tests := []struct {
		name      string
		events    []Event
		wantClash []bool // per event, in input order
	}{
		{
			name: "overlap flags the later start",
			events: []Event{
				timed(t, "a", "A", "2026-12-24T10:00", "2026-12-24T11:00"),
				timed(t, "b", "B", "2026-12-24T10:30", "2026-12-24T11:30"),
			},
			wantClash: []bool{false, true},
		},
		{
			name: "touching ends do not clash",
			events: []Event{
				timed(t, "a", "A", "2026-12-24T10:00", "2026-12-24T11:00"),
				timed(t, "b", "B", "2026-12-24T11:00", "2026-12-24T12:00"),
			},
			wantClash: []bool{false, false},
		},
		{
			name: "nested event clashes with its container",
			events: []Event{
				timed(t, "a", "A", "2026-12-24T09:00", "2026-12-24T17:00"),
				timed(t, "b", "B", "2026-12-24T12:00", "2026-12-24T12:30"),
			},
			wantClash: []bool{false, true},
		},
		{
			name: "all-day events never clash",
			events: []Event{
				allDay(t, "a", "A", "2026-12-24", 1),
				timed(t, "b", "B", "2026-12-24T10:00", "2026-12-24T11:00"),
			},
			wantClash: []bool{false, false},
		},
		{
			name: "no overlap, no flag",
			events: []Event{
				timed(t, "a", "A", "2026-12-24T08:00", "2026-12-24T08:30"),
				timed(t, "b", "B", "2026-12-24T13:00", "2026-12-24T14:00"),
			},
			wantClash: []bool{false, false},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			now := at(t, "2026-12-24T07:00")
			Flag(now, tc.events, nil, cfg)
			for i, want := range tc.wantClash {
				if got := hasFlag(tc.events[i].Flags, "clash"); got != want {
					t.Errorf("event %d clash = %v, want %v (flags %v)", i, got, want, tc.events[i].Flags)
				}
			}
		})
	}
}

func TestFlagsEarly(t *testing.T) {
	cfg := cfgLondon(t) // early before 09:00
	events := []Event{
		timed(t, "a", "First early", "2026-12-24T08:30", "2026-12-24T09:00"),
		timed(t, "b", "Later same day", "2026-12-24T08:45", "2026-12-24T09:15"),
		timed(t, "c", "First on day 2", "2026-12-25T09:30", "2026-12-25T10:00"),
		timed(t, "d", "Early day 3", "2026-12-26T07:59", "2026-12-26T08:30"),
	}
	Flag(at(t, "2026-12-24T07:00"), events, nil, cfg)
	want := []bool{true, false, false, true}
	for i, w := range want {
		if got := hasFlag(events[i].Flags, "early"); got != w {
			t.Errorf("event %d (%s) early = %v, want %v", i, events[i].Title, got, w)
		}
	}
}

func TestFlagsEarlyDisabledWithoutValidSetting(t *testing.T) {
	events := []Event{timed(t, "a", "Early", "2026-12-24T06:00", "2026-12-24T07:00")}
	cfg := Config{Location: london(t), EarlyBefore: ""}
	Flag(at(t, "2026-12-24T05:00"), events, nil, cfg)
	if hasFlag(events[0].Flags, "early") {
		t.Errorf("early flagged with no EarlyBefore setting")
	}
}

func TestFlagsNoTime(t *testing.T) {
	cfg := cfgLondon(t)
	now := at(t, "2026-12-24T07:00")
	tasks := []Task{
		task(t, "1", "Send the invoice", "2026-12-25T00:00", false), // within 7 days, no event matches
		task(t, "2", "Dentist", "2026-12-26T00:00", false),          // within 7 days, event matches
		task(t, "3", "Far away", "2027-02-01T00:00", false),         // beyond 7 days
		task(t, "4", "Done already", "2026-12-25T00:00", true),      // done
		task(t, "5", "No date", "", false),                          // no due date
		task(t, "6", "Overdue", "2026-12-20T00:00", false),          // before today
		task(t, "7", "Invoice", "2026-12-24T00:00", false),          // title is inside an event title
	}
	events := []Event{timed(t, "e", "Dentist appointment", "2026-12-26T10:00", "2026-12-26T11:00"),
		timed(t, "f", "Call the INVOICE client", "2026-12-24T15:00", "2026-12-24T15:30")}
	Flag(now, events, tasks, cfg)
	wantNoTime := map[string]bool{"1": true, "2": false, "3": false, "4": false, "5": false, "6": false, "7": false}
	for _, tk := range tasks {
		if got := hasFlag(tk.Flags, "no_time"); got != wantNoTime[tk.ID] {
			t.Errorf("task %s (%s) no_time = %v, want %v", tk.ID, tk.Title, got, wantNoTime[tk.ID])
		}
	}
}

func TestFlagsResetOnEachCall(t *testing.T) {
	cfg := cfgLondon(t)
	events := []Event{
		timed(t, "a", "A", "2026-12-24T10:00", "2026-12-24T11:00"),
		timed(t, "b", "B", "2026-12-24T10:30", "2026-12-24T11:30"),
	}
	now := at(t, "2026-12-24T07:00")
	Flag(now, events, nil, cfg)
	Flag(now, events, nil, cfg)
	if n := len(events[1].Flags); n != 1 {
		t.Errorf("flags after two calls = %v, want exactly one clash", events[1].Flags)
	}
}

func TestGroupTasksSections(t *testing.T) {
	cfg := cfgLondon(t)
	// Thursday 2026-12-24. Sunday of this week is 2026-12-27.
	now := at(t, "2026-12-24T09:00")
	tasks := []Task{
		task(t, "overdue", "Overdue", "2026-12-20T00:00", false),
		task(t, "today-done", "Done today", "2026-12-24T00:00", true),
		task(t, "today", "Due today", "2026-12-24T17:00", false),
		task(t, "fri", "Friday", "2026-12-25T00:00", false),
		task(t, "sun", "Sunday", "2026-12-27T00:00", false),
		task(t, "mon", "Next Monday", "2026-12-28T00:00", false),
		task(t, "nodate", "No date", "", false),
	}
	open, sections := Sections(now, tasks, cfg)
	if open != 6 {
		t.Errorf("open = %d, want 6 (the done task is not open)", open)
	}
	wantIDs := map[string][]string{
		"today": {"overdue", "today-done", "today"},
		"week":  {"fri", "sun"},
		"later": {"mon", "nodate"},
	}
	if len(sections) != 3 {
		t.Fatalf("sections = %d, want 3", len(sections))
	}
	for _, s := range sections {
		want := wantIDs[s.ID]
		if s.Total != len(want) || len(s.Tasks) != len(want) {
			t.Errorf("section %s total %d len %d, want %d", s.ID, s.Total, len(s.Tasks), len(want))
			continue
		}
		for i, tk := range s.Tasks {
			if tk.ID != want[i] {
				t.Errorf("section %s[%d] = %s, want %s", s.ID, i, tk.ID, want[i])
			}
		}
	}
	if sections[2].Tasks[len(sections[2].Tasks)-1].ID != "nodate" {
		t.Errorf("a task with no due date must sort last in later")
	}
}

func TestGroupTasksSundayBoundary(t *testing.T) {
	cfg := cfgLondon(t)
	tests := []struct {
		name    string
		now     string
		due     string
		wantSec string
	}{
		{"due today on a Monday is today", "2026-12-21T10:00", "2026-12-21T00:00", "today"},
		{"Sunday today: Monday after is later", "2026-12-27T10:00", "2026-12-28T00:00", "later"},
		{"Monday today: Sunday is week", "2026-12-21T10:00", "2026-12-27T00:00", "week"},
		{"Monday today: next Monday is later", "2026-12-21T10:00", "2026-12-28T00:00", "later"},
		{"Sunday today: due today is today", "2026-12-27T10:00", "2026-12-27T00:00", "today"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, sections := Sections(at(t, tc.now), []Task{task(t, "x", "X", tc.due, false)}, cfg)
			for _, s := range sections {
				if len(s.Tasks) == 1 && s.ID != tc.wantSec {
					t.Errorf("in %s, want %s", s.ID, tc.wantSec)
				}
			}
			for _, s := range sections {
				if s.ID == tc.wantSec && len(s.Tasks) != 1 {
					t.Errorf("task not in %s", tc.wantSec)
				}
			}
		})
	}
}

func TestTodayOverlapEdges(t *testing.T) {
	cfg := cfgLondon(t)
	events := []Event{
		timed(t, "yesterday-end", "Ends at midnight", "2026-12-23T22:00", "2026-12-24T00:00"),
		timed(t, "crosses-in", "Started yesterday", "2026-12-23T23:00", "2026-12-24T01:00"),
		timed(t, "tomorrow", "Starts at midnight tomorrow", "2026-12-25T00:00", "2026-12-25T01:00"),
		timed(t, "late", "Late", "2026-12-24T23:00", "2026-12-24T23:30"),
	}
	date, ev, _ := Today(at(t, "2026-12-24T08:00"), events, nil, cfg)
	if date != "2026-12-24" {
		t.Errorf("date = %s", date)
	}
	var ids []string
	for _, e := range ev {
		ids = append(ids, e.ID)
	}
	want := []string{"crosses-in", "late"}
	if len(ids) != len(want) || ids[0] != want[0] || ids[1] != want[1] {
		t.Errorf("today events = %v, want %v", ids, want)
	}
}

func TestTodayOrderAllDayFirst(t *testing.T) {
	cfg := cfgLondon(t)
	events := []Event{
		timed(t, "t2", "Timed later", "2026-12-24T15:00", "2026-12-24T16:00"),
		timed(t, "t1", "Timed earlier", "2026-12-24T09:00", "2026-12-24T10:00"),
		allDay(t, "d", "Holiday", "2026-12-24", 1),
	}
	_, ev, _ := Today(at(t, "2026-12-24T08:00"), events, nil, cfg)
	order := []string{"d", "t1", "t2"}
	for i, e := range ev {
		if e.ID != order[i] {
			t.Errorf("position %d = %s, want %s", i, e.ID, order[i])
		}
	}
}

func TestTodayAllDayAcrossDSTChangeDay(t *testing.T) {
	cfg := cfgLondon(t)
	// 2026-03-29 is 23 hours long in London. The all-day event is stored with a 24 h end,
	// which lands an hour into the next day; it must not show on that next day.
	events := []Event{allDay(t, "spring", "Spring change", "2026-03-29", 1)}
	events[0].End = events[0].Start.Add(24 * time.Hour)
	_, ev, _ := Today(at(t, "2026-03-30T08:00"), events, nil, cfg)
	if len(ev) != 0 {
		t.Errorf("all-day event on 29 March shows on 30 March")
	}
	_, ev, _ = Today(at(t, "2026-03-29T08:00"), events, nil, cfg)
	if len(ev) != 1 {
		t.Errorf("all-day event missing on its own day")
	}
}

func TestTodayDueAndOverdue(t *testing.T) {
	cfg := cfgLondon(t)
	tasks := []Task{
		task(t, "late", "Overdue", "2026-12-01T00:00", false),
		task(t, "today", "Today", "2026-12-24T12:00", false),
		task(t, "done", "Done", "2026-12-24T12:00", true),
		task(t, "tomorrow", "Tomorrow", "2026-12-25T00:00", false),
		task(t, "none", "No date", "", false),
	}
	_, _, due := Today(at(t, "2026-12-24T08:00"), nil, tasks, cfg)
	if len(due) != 2 || due[0].ID != "late" || due[1].ID != "today" {
		t.Errorf("due today = %+v, want overdue then today", due)
	}
}

func TestUpcomingDaysStartTomorrow(t *testing.T) {
	cfg := cfgLondon(t)
	now := at(t, "2026-12-24T23:30")
	days := Upcoming(now, 3, nil, nil, nil, cfg)
	want := []string{"2026-12-25", "2026-12-26", "2026-12-27"}
	if len(days) != len(want) {
		t.Fatalf("got %d days, want %d", len(days), len(want))
	}
	for i, d := range days {
		if d.Date != want[i] {
			t.Errorf("day %d = %s, want %s", i, d.Date, want[i])
		}
		if d.Events == nil || d.Due == nil {
			t.Errorf("empty day %s should have empty, not nil, lists", d.Date)
		}
	}
}

func TestUpcomingClampsDays(t *testing.T) {
	cfg := cfgLondon(t)
	now := at(t, "2026-12-24T08:00")
	if n := len(Upcoming(now, 0, nil, nil, nil, cfg)); n != 1 {
		t.Errorf("days 0 gave %d, want 1", n)
	}
	if n := len(Upcoming(now, 99, nil, nil, nil, cfg)); n != 14 {
		t.Errorf("days 99 gave %d, want 14", n)
	}
}

func TestUpcomingDSTChangeDays(t *testing.T) {
	cfg := cfgLondon(t)
	// Clocks go forward on 2026-03-29 (23 h day) and back on 2026-10-25 (25 h day).
	now := at(t, "2026-03-27T08:00")
	days := Upcoming(now, 4, nil, nil, nil, cfg)
	want := []string{"2026-03-28", "2026-03-29", "2026-03-30", "2026-03-31"}
	for i, d := range days {
		if d.Date != want[i] {
			t.Errorf("spring day %d = %s, want %s", i, d.Date, want[i])
		}
	}
	events := []Event{
		timed(t, "a", "Spring morning", "2026-03-29T08:00", "2026-03-29T09:00"),
		timed(t, "b", "Autumn", "2026-10-25T23:30", "2026-10-26T00:30"),
	}
	days = Upcoming(at(t, "2026-03-28T08:00"), 2, events, nil, nil, cfg)
	if days[0].Date != "2026-03-29" || len(days[0].Events) != 1 || days[0].Events[0].ID != "a" {
		t.Errorf("29 March events = %+v", days[0].Events)
	}
	days = Upcoming(at(t, "2026-10-24T08:00"), 2, events, nil, nil, cfg)
	if days[0].Date != "2026-10-25" || len(days[0].Events) != 1 || days[0].Events[0].ID != "b" {
		t.Errorf("25 October events = %+v", days[0].Events)
	}
}

func TestUpcomingDueAndRoutines(t *testing.T) {
	cfg := cfgLondon(t)
	tasks := []Task{
		task(t, "t1", "Due on 27", "2026-12-27T09:00", false),
		task(t, "t2", "Done on 27", "2026-12-27T09:00", true),
	}
	routines := []Routine{
		{Name: "Morning brief", Weekdays: []int{1, 2, 3, 4, 5}, Times: []string{"07:00"}},
		{Name: "Weekly review", Weekdays: []int{7}},
	}
	// 2026-12-26 is a Saturday, 2026-12-27 a Sunday (ISO 7), 2026-12-28 a Monday.
	days := Upcoming(at(t, "2026-12-25T08:00"), 3, nil, tasks, routines, cfg)
	if len(days[0].Routines) != 0 {
		t.Errorf("Saturday routines = %v, want none", days[0].Routines)
	}
	if len(days[1].Routines) != 1 || days[1].Routines[0] != "Weekly review" {
		t.Errorf("Sunday routines = %v", days[1].Routines)
	}
	if len(days[1].Due) != 1 || days[1].Due[0].ID != "t1" {
		t.Errorf("Sunday due = %+v", days[1].Due)
	}
	if len(days[2].Routines) != 1 || days[2].Routines[0] != "Morning brief 07:00" {
		t.Errorf("Monday routines = %v", days[2].Routines)
	}
}
