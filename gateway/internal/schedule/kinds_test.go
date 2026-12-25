package schedule

import (
	"testing"
	"time"
)

// Interval, monthly and once schedules (D-169). Each runs under the D-143 rules: one run per slot,
// slots by wall clock, a spring gap at the first instant that exists.

func kindSchedule(t *testing.T, s Schedule, l *time.Location) Schedule {
	t.Helper()
	s.Location = l
	out, err := NewOf(s)
	if err != nil {
		t.Fatalf("NewOf(%+v): %v", s, err)
	}
	return out
}

func slots(list []Occurrence) []string {
	var out []string
	for _, o := range list {
		out = append(out, o.Slot)
	}
	return out
}

func eq(t *testing.T, what string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("%s = %v, want %v", what, got, want)
		}
	}
}

func TestIntervalSlotsStartAtFromAndStopAtToInclusive(t *testing.T) {
	s := kindSchedule(t, Schedule{Kind: KindInterval, Days: []int{1}, Every: 60, From: "08:00", To: "10:00"}, loc(t, "UTC"))
	// 2026-11-09 is a Monday.
	got := s.occurrences(utc(2026, 11, 9, 0, 0), utc(2026, 11, 9, 23, 59))
	eq(t, "slots", slots(got), []string{"2026-11-09T08:00", "2026-11-09T09:00", "2026-11-09T10:00"})
}

func TestIntervalNeverRunsPastTo(t *testing.T) {
	s := kindSchedule(t, Schedule{Kind: KindInterval, Days: []int{1}, Every: 30, From: "08:00", To: "08:50"}, loc(t, "UTC"))
	got := s.occurrences(utc(2026, 11, 9, 0, 0), utc(2026, 11, 9, 23, 59))
	eq(t, "slots", slots(got), []string{"2026-11-09T08:00", "2026-11-09T08:30"})
}

func TestIntervalIsSameDayOnly(t *testing.T) {
	// From 23:00 every 60 to 23:00 gives one slot a day; nothing carries past midnight.
	s := kindSchedule(t, Schedule{Kind: KindInterval, Days: all(), Every: 60, From: "23:00", To: "23:00"}, loc(t, "UTC"))
	got := s.occurrences(utc(2026, 11, 9, 0, 0), utc(2026, 11, 10, 23, 59))
	eq(t, "slots", slots(got), []string{"2026-11-09T23:00", "2026-11-10T23:00"})
}

func TestIntervalSpringGapRunsEachInstantOnce(t *testing.T) {
	// London springs forward on 2026-03-29 at 01:00 GMT to 02:00 BST. The wall times 01:00, 01:15,
	// 01:30 and 01:45 do not exist, so they resolve to the first instant that does, 01:00 UTC. The
	// wall time 02:00 is that same instant, and it is dropped. The run at 01:00 keeps its wall slot.
	s := kindSchedule(t, Schedule{Kind: KindInterval, Days: []int{7}, Every: 15, From: "00:30", To: "02:30"}, loc(t, "Europe/London"))
	got := s.occurrences(utc(2026, 3, 28, 0, 0), utc(2026, 3, 29, 23, 59))
	eq(t, "slots", slots(got), []string{
		"2026-03-29T00:30", "2026-03-29T00:45", "2026-03-29T01:00", "2026-03-29T02:15", "2026-03-29T02:30",
	})
	instants := []time.Time{utc(2026, 3, 29, 0, 30), utc(2026, 3, 29, 0, 45), utc(2026, 3, 29, 1, 0), utc(2026, 3, 29, 1, 15), utc(2026, 3, 29, 1, 30)}
	for i, o := range got {
		if !o.At.Equal(instants[i]) {
			t.Fatalf("slot %s runs at %s, want %s", o.Slot, o.At.UTC(), instants[i])
		}
	}
}

func TestMonthlyLastDayAndTheThirtyFirst(t *testing.T) {
	l := loc(t, "UTC")
	// January 2027 has 31 days: 31 and -1 fall on one day, which runs once.
	s := kindSchedule(t, Schedule{Kind: KindMonthly, MonthDays: []int{31, -1}, Times: []string{"07:00"}}, l)
	got := s.occurrences(utc(2027, 1, 1, 0, 0), utc(2027, 1, 31, 23, 59))
	eq(t, "january", slots(got), []string{"2027-01-31T07:00"})
}

func TestMonthWithoutTheDaySkipsIt(t *testing.T) {
	l := loc(t, "UTC")
	s := kindSchedule(t, Schedule{Kind: KindMonthly, MonthDays: []int{31}, Times: []string{"07:00"}}, l)
	// February 2027 has no 31st: nothing, then March 31.
	got := s.occurrences(utc(2027, 2, 1, 0, 0), utc(2027, 3, 31, 23, 59))
	eq(t, "feb and march", slots(got), []string{"2027-03-31T07:00"})
}

func TestMonthlyLastDayInLeapFebruary(t *testing.T) {
	l := loc(t, "UTC")
	s := kindSchedule(t, Schedule{Kind: KindMonthly, MonthDays: []int{-1}, Times: []string{"07:00"}}, l)
	got := s.occurrences(utc(2028, 2, 1, 0, 0), utc(2028, 2, 29, 23, 59))
	eq(t, "leap february", slots(got), []string{"2028-02-29T07:00"})
}

func TestOnceRunsOnItsDateOnly(t *testing.T) {
	l := loc(t, "UTC")
	s := kindSchedule(t, Schedule{Kind: KindOnce, Date: "2027-05-04", Times: []string{"09:30"}}, l)
	eq(t, "the day", slots(s.occurrences(utc(2027, 5, 3, 0, 0), utc(2027, 5, 5, 0, 0))), []string{"2027-05-04T09:30"})
	eq(t, "another day", slots(s.occurrences(utc(2027, 5, 5, 0, 0), utc(2027, 6, 1, 0, 0))), nil)
}

func TestOnceReportsItsSlotWhateverTheTimeNow(t *testing.T) {
	s := kindSchedule(t, Schedule{Kind: KindOnce, Date: "2030-01-02", Times: []string{"09:30"}}, loc(t, "UTC"))
	occ, ok := s.Once()
	if !ok || occ.Slot != "2030-01-02T09:30" || !occ.At.Equal(utc(2030, 1, 2, 9, 30)) {
		t.Fatalf("Once() = %+v, %v", occ, ok)
	}
	// Next finds it from far away, through the longer look-ahead.
	if next, ok := s.Next(utc(2029, 12, 1, 0, 0)); !ok || next.Slot != "2030-01-02T09:30" {
		t.Fatalf("Next = %+v, %v", next, ok)
	}
	if _, ok := s.Next(utc(2030, 1, 2, 9, 30)); ok {
		t.Fatal("a slot that has run is not next")
	}
}

func TestOnceDueRunsOnTimeThenNothing(t *testing.T) {
	l := loc(t, "UTC")
	s := kindSchedule(t, Schedule{Kind: KindOnce, Date: "2027-05-04", Times: []string{"09:30"}}, l)
	res := s.Due(utc(2027, 5, 4, 9, 29), utc(2027, 5, 4, 9, 30), time.Hour)
	if res.Run == nil || res.Run.Slot != "2027-05-04T09:30" || res.Trigger != TriggerSchedule {
		t.Fatalf("on time: %+v", res)
	}
	if again := s.Due(utc(2027, 5, 4, 9, 30), utc(2027, 5, 5, 9, 30), time.Hour); again.Run != nil || len(again.Missed) != 0 {
		t.Fatalf("after the slot: %+v", again)
	}
}

func TestIntervalAfterSleepGivesOneCatchUpAndMissesTheRest(t *testing.T) {
	s := kindSchedule(t, Schedule{Kind: KindInterval, Days: all(), Every: 15, From: "00:00", To: "23:45"}, loc(t, "UTC"))
	// Asleep from the day before, woken five minutes after a slot: that slot runs as a catch-up, and
	// every other slot in the window is reported missed, not run.
	res := s.Due(utc(2027, 5, 4, 0, 0), utc(2027, 5, 5, 0, 5), time.Hour)
	if res.Run == nil || res.Run.Slot != "2027-05-05T00:00" || res.Trigger != TriggerCatchUp {
		t.Fatalf("run = %+v trigger %q, want one catch-up at 00:00", res.Run, res.Trigger)
	}
	if len(res.Missed) < 95 {
		t.Fatalf("missed = %d, want the rest of the day", len(res.Missed))
	}
}

func TestKindRefusals(t *testing.T) {
	l := loc(t, "UTC")
	cases := map[string]Schedule{
		"interval every too small": {Kind: KindInterval, Days: []int{1}, Every: 10, From: "08:00", To: "09:00"},
		"interval every too big":   {Kind: KindInterval, Days: []int{1}, Every: 1441, From: "08:00", To: "09:00"},
		"interval from after to":   {Kind: KindInterval, Days: []int{1}, Every: 15, From: "10:00", To: "09:00"},
		"interval bad from":        {Kind: KindInterval, Days: []int{1}, Every: 15, From: "8:00", To: "09:00"},
		"interval with times":      {Kind: KindInterval, Days: []int{1}, Every: 15, From: "08:00", To: "09:00", Times: []string{"08:00"}},
		"monthly day zero":         {Kind: KindMonthly, MonthDays: []int{0}, Times: []string{"07:00"}},
		"monthly day 32":           {Kind: KindMonthly, MonthDays: []int{32}, Times: []string{"07:00"}},
		"monthly day twice":        {Kind: KindMonthly, MonthDays: []int{5, 5}, Times: []string{"07:00"}},
		"monthly no days":          {Kind: KindMonthly, Times: []string{"07:00"}},
		"monthly with days":        {Kind: KindMonthly, MonthDays: []int{1}, Days: []int{1}, Times: []string{"07:00"}},
		"once bad date":            {Kind: KindOnce, Date: "2027-02-30", Times: []string{"09:00"}},
		"once short date":          {Kind: KindOnce, Date: "2027-5-4", Times: []string{"09:00"}},
		"once two times":           {Kind: KindOnce, Date: "2027-05-04", Times: []string{"09:00", "10:00"}},
		"once with days":           {Kind: KindOnce, Date: "2027-05-04", Times: []string{"09:00"}, Days: []int{1}},
		"unknown kind":             {Kind: "hourly", Days: []int{1}, Times: []string{"09:00"}},
		"weekly with every":        {Days: []int{1}, Times: []string{"09:00"}, Every: 15},
	}
	for name, s := range cases {
		s.Location = l
		if _, err := NewOf(s); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestWeeklyKindStillMeansWeekly(t *testing.T) {
	a := kindSchedule(t, Schedule{Kind: KindWeekly, Days: []int{1}, Times: []string{"09:00"}}, loc(t, "UTC"))
	b := kindSchedule(t, Schedule{Days: []int{1}, Times: []string{"09:00"}}, loc(t, "UTC"))
	eq(t, "weekly", slots(a.occurrences(utc(2026, 11, 1, 0, 0), utc(2026, 11, 30, 0, 0))), slots(b.occurrences(utc(2026, 11, 1, 0, 0), utc(2026, 11, 30, 0, 0))))
}
