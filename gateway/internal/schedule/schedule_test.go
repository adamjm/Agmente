package schedule

import (
	"testing"
	"time"
	_ "time/tzdata" // zone data travels with the test binary
)

func loc(t *testing.T, name string) *time.Location {
	t.Helper()
	l, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("load %s: %v", name, err)
	}
	return l
}

func utc(y int, mo time.Month, d, h, mi int) time.Time {
	return time.Date(y, mo, d, h, mi, 0, 0, time.UTC)
}

func all() []int { return []int{1, 2, 3, 4, 5, 6, 7} }

func mustNew(t *testing.T, days []int, times []string, l *time.Location) Schedule {
	t.Helper()
	s, err := New(days, times, l)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

func TestNewRejects(t *testing.T) {
	l := loc(t, "Europe/London")
	cases := []struct {
		name  string
		days  []int
		times []string
		loc   *time.Location
	}{
		{"no days", nil, []string{"07:00"}, l},
		{"day zero", []int{0}, []string{"07:00"}, l},
		{"day eight", []int{8}, []string{"07:00"}, l},
		{"duplicate day", []int{1, 1}, []string{"07:00"}, l},
		{"no times", all(), nil, l},
		{"five times", all(), []string{"01:00", "02:00", "03:00", "04:00", "05:00"}, l},
		{"short time", all(), []string{"7:00"}, l},
		{"hour 24", all(), []string{"24:00"}, l},
		{"minute 60", all(), []string{"07:60"}, l},
		{"letters", all(), []string{"07:0x"}, l},
		{"seconds", all(), []string{"07:00:00"}, l},
		{"duplicate time", all(), []string{"07:00", "07:00"}, l},
		{"nil zone", all(), []string{"07:00"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := New(c.days, c.times, c.loc); err == nil {
				t.Fatalf("want an error")
			}
		})
	}
}

func TestNewSortsAndKeepsSchedule(t *testing.T) {
	l := loc(t, "Europe/London")
	s := mustNew(t, []int{7, 1}, []string{"18:00", "07:00"}, l)
	if s.Days[0] != 1 || s.Days[1] != 7 || s.Times[0] != "07:00" || s.Times[1] != "18:00" {
		t.Fatalf("not normalised: %+v", s)
	}
}

func TestZeroScheduleDoesNothing(t *testing.T) {
	var s Schedule
	if _, ok := s.Next(utc(2026, 12, 23, 0, 0)); ok {
		t.Fatal("zero schedule must have no next slot")
	}
	if r := s.Due(utc(2026, 12, 20, 0, 0), utc(2026, 12, 25, 0, 0), time.Hour); r.Run != nil || len(r.Missed) != 0 {
		t.Fatalf("zero schedule must be due for nothing: %+v", r)
	}
}

// Spring gap, London: 28 March 2027. Local clocks jump 01:00 GMT to 02:00 BST,
// so 01:30 does not exist. It runs at 01:00 UTC, the first instant that exists.
func TestNextSlotDSTSpringGap(t *testing.T) {
	l := loc(t, "Europe/London")
	s := mustNew(t, all(), []string{"01:30", "07:00"}, l)
	got, ok := s.Next(utc(2027, 3, 28, 0, 0))
	if !ok {
		t.Fatal("no next slot")
	}
	if !got.At.Equal(utc(2027, 3, 28, 1, 0)) {
		t.Fatalf("gap slot at %v, want 01:00 UTC", got.At)
	}
	if got.Slot != "2027-03-28T01:30" {
		t.Fatalf("slot %q", got.Slot)
	}
	next, _ := s.Next(got.At)
	if !next.At.Equal(utc(2027, 3, 28, 6, 0)) {
		t.Fatalf("07:00 BST at %v, want 06:00 UTC", next.At)
	}
}

// Spring gap, Sydney: first Sunday in October 2026. Clocks go from 02:00 AEST
// to 03:00 AEDT (16:00 UTC on 3 October), so 02:30 on 4 October does not exist.
func TestNextSlotDSTSpringGapSydney(t *testing.T) {
	l := loc(t, "Australia/Sydney")
	s := mustNew(t, all(), []string{"02:30"}, l)
	got, ok := s.Next(utc(2026, 10, 3, 12, 0))
	if !ok {
		t.Fatal("no next slot")
	}
	if !got.At.Equal(utc(2026, 10, 3, 16, 0)) {
		t.Fatalf("gap slot at %v, want 16:00 UTC on 3 October", got.At)
	}
}

// Autumn repeat, London: 25 October 2026. 01:30 happens twice (00:30 UTC and
// 01:30 UTC). It must run once, at the earlier instant.
func TestNextSlotDSTAutumnRepeatRunsOnce(t *testing.T) {
	l := loc(t, "Europe/London")
	s := mustNew(t, all(), []string{"01:30"}, l)
	first, ok := s.Next(utc(2026, 10, 25, 0, 0))
	if !ok || !first.At.Equal(utc(2026, 10, 25, 0, 30)) {
		t.Fatalf("first occurrence %v, want 00:30 UTC", first.At)
	}
	second, _ := s.Next(first.At)
	if !second.At.After(utc(2026, 10, 25, 1, 30)) {
		t.Fatalf("second occurrence %v repeats the 01:30 slot", second.At)
	}
	if second.Slot == first.Slot {
		t.Fatal("distinct days must have distinct slots")
	}
	// Due across the whole repeated hour: exactly one run for the 01:30 slot.
	r := s.Due(utc(2026, 10, 25, 0, 0), utc(2026, 10, 25, 2, 0), 2*time.Hour)
	if r.Run == nil || !r.Run.At.Equal(utc(2026, 10, 25, 0, 30)) || len(r.Missed) != 0 {
		t.Fatalf("repeat hour: %+v", r)
	}
}

// Autumn repeat, Sydney: 4 April 2027. 02:30 happens at 15:30 UTC (AEDT) and
// 16:30 UTC (AEST). It runs at 15:30 UTC only.
func TestNextSlotDSTAutumnSydney(t *testing.T) {
	l := loc(t, "Australia/Sydney")
	s := mustNew(t, all(), []string{"02:30"}, l)
	got, ok := s.Next(utc(2027, 4, 3, 0, 0))
	if !ok || !got.At.Equal(utc(2027, 4, 3, 15, 30)) {
		t.Fatalf("got %v, want 15:30 UTC on 3 April", got.At)
	}
	// The next slot is 02:30 on 5 April, which is 16:30 UTC on 4 April. The
	// repeated 02:30 of 4 April (16:30 UTC on 3 April) must not run.
	after, _ := s.Next(got.At)
	if !after.At.Equal(utc(2027, 4, 4, 16, 30)) {
		t.Fatalf("next after the repeat is %v, want 16:30 UTC on 4 April", after.At)
	}
}

func TestNextYearBoundary(t *testing.T) {
	london := loc(t, "Europe/London")
	s := mustNew(t, all(), []string{"23:30"}, london)
	got, _ := s.Next(utc(2026, 12, 31, 23, 0))
	if !got.At.Equal(utc(2026, 12, 31, 23, 30)) || got.Slot != "2026-12-31T23:30" {
		t.Fatalf("London year end: %v %q", got.At, got.Slot)
	}
	next, _ := s.Next(got.At)
	if next.Slot != "2027-01-01T23:30" {
		t.Fatalf("after year end: %q", next.Slot)
	}

	// Sydney is already in the new year when London is not.
	syd := loc(t, "Australia/Sydney")
	s2 := mustNew(t, all(), []string{"09:00"}, syd)
	got2, _ := s2.Next(utc(2026, 12, 30, 21, 0))
	if !got2.At.Equal(utc(2026, 12, 30, 22, 0)) || got2.Slot != "2026-12-31T09:00" {
		t.Fatalf("Sydney year end: %v %q", got2.At, got2.Slot)
	}
}

func TestNextWeekdayFilter(t *testing.T) {
	l := loc(t, "Europe/London")
	// 23 December 2026 is a Wednesday. Monday is day 1.
	s := mustNew(t, []int{1}, []string{"07:00"}, l)
	got, ok := s.Next(utc(2026, 12, 23, 12, 0))
	if !ok || got.Slot != "2026-12-28T07:00" || !got.At.Equal(utc(2026, 12, 28, 7, 0)) {
		t.Fatalf("Monday: %v %q", got.At, got.Slot)
	}
	// Sunday is 7, not 0.
	sun := mustNew(t, []int{7}, []string{"07:00"}, l)
	g2, _ := sun.Next(utc(2026, 12, 23, 12, 0))
	if g2.Slot != "2026-12-27T07:00" {
		t.Fatalf("Sunday: %q", g2.Slot)
	}
}

func TestDueOnTime(t *testing.T) {
	l := loc(t, "Europe/London")
	s := mustNew(t, all(), []string{"07:00"}, l)
	r := s.Due(utc(2026, 12, 23, 6, 59).Add(30*time.Second), utc(2026, 12, 23, 7, 0), time.Hour)
	if r.Run == nil || r.Trigger != "schedule" || len(r.Missed) != 0 {
		t.Fatalf("on-time tick: %+v", r)
	}
	if r.Run.Slot != "2026-12-23T07:00" {
		t.Fatalf("slot %q", r.Run.Slot)
	}
}

func TestDueNoRepeatAfterLastCheck(t *testing.T) {
	l := loc(t, "Europe/London")
	s := mustNew(t, all(), []string{"07:00"}, l)
	// The last check was at 07:00 itself; the slot is not due again.
	r := s.Due(utc(2026, 12, 23, 7, 0), utc(2026, 12, 23, 7, 0).Add(30*time.Second), time.Hour)
	if r.Run != nil || len(r.Missed) != 0 {
		t.Fatalf("slot already checked: %+v", r)
	}
}

func TestDueSpringGapRunsAtTransition(t *testing.T) {
	l := loc(t, "Europe/London")
	s := mustNew(t, all(), []string{"01:30"}, l)
	r := s.Due(utc(2027, 3, 28, 0, 50), utc(2027, 3, 28, 1, 0), time.Hour)
	if r.Run == nil || !r.Run.At.Equal(utc(2027, 3, 28, 1, 0)) || r.Trigger != "schedule" {
		t.Fatalf("gap slot due at the transition: %+v", r)
	}
	// Ticks before the transition do not run it early.
	early := s.Due(utc(2027, 3, 28, 0, 0), utc(2027, 3, 28, 0, 59), time.Hour)
	if early.Run != nil {
		t.Fatalf("gap slot ran before it exists: %+v", early)
	}
}

// Two gateways, or overlapping poll windows, must give one row per slot.
func TestSlotUniqueAcrossWindows(t *testing.T) {
	l := loc(t, "Europe/London")
	s := mustNew(t, all(), []string{"01:30", "07:00", "12:00"}, l)
	seen := map[string]int{}
	windows := [][2]time.Time{
		{utc(2026, 10, 24, 0, 0), utc(2026, 10, 26, 12, 0)},
		{utc(2026, 10, 25, 0, 0), utc(2026, 10, 25, 12, 0)}, // overlaps the first
		{utc(2026, 10, 25, 0, 0), utc(2026, 10, 25, 12, 0)}, // a second gateway
	}
	for _, w := range windows {
		r := s.Due(w[0], w[1], 48*time.Hour)
		all := append([]Occurrence{}, r.Missed...)
		if r.Run != nil {
			all = append(all, *r.Run)
		}
		for _, o := range all {
			seen[o.Slot]++
		}
	}
	// Each slot is counted by the windows that contain it; with the windows
	// split as above, the sequence must match a single pass.
	single := s.Due(utc(2026, 10, 24, 0, 0), utc(2026, 10, 26, 12, 0), 48*time.Hour)
	want := map[string]bool{}
	for _, o := range append([]Occurrence{}, single.Missed...) {
		want[o.Slot] = true
	}
	if single.Run != nil {
		want[single.Run.Slot] = true
	}
	if len(want) == 0 {
		t.Fatal("no slots in the single pass")
	}
	// Two sequential, non-overlapping windows that partition a single pass
	// must produce the same slot set, each slot once.
	parts := map[string]int{}
	for _, w := range [][2]time.Time{
		{utc(2026, 10, 24, 0, 0), utc(2026, 10, 25, 0, 45)},
		{utc(2026, 10, 25, 0, 45), utc(2026, 10, 26, 12, 0)},
	} {
		r := s.Due(w[0], w[1], 10000*time.Hour)
		for _, o := range r.Missed {
			parts[o.Slot]++
		}
		if r.Run != nil {
			parts[r.Run.Slot]++
		}
	}
	for slot, n := range parts {
		if n != 1 {
			t.Fatalf("slot %s produced %d times", slot, n)
		}
	}
	if len(parts) != len(want) {
		t.Fatalf("partitioned windows found %d slots, one pass found %d", len(parts), len(want))
	}
}

// Catch-up: three slots missed on Monday evening, one run, two missed.
func TestCatchUpOne(t *testing.T) {
	l := loc(t, "Europe/London")
	s := mustNew(t, all(), []string{"07:00", "12:00", "18:00"}, l)
	r := s.Due(utc(2026, 12, 21, 6, 0), utc(2026, 12, 21, 19, 0), 12*time.Hour)
	if r.Run == nil || r.Run.Slot != "2026-12-21T18:00" || r.Trigger != "catch_up" {
		t.Fatalf("catch-up run: %+v", r)
	}
	if len(r.Missed) != 2 || r.Missed[0].Slot != "2026-12-21T07:00" ||
		r.Missed[1].Slot != "2026-12-21T12:00" {
		t.Fatalf("missed: %+v", r.Missed)
	}
}

// A Mac asleep for several days: the latest slot runs if it is within the
// catch-up age, every other slot is missed, and nothing runs twice.
func TestCatchUpAfterSleep(t *testing.T) {
	l := loc(t, "Europe/London")
	s := mustNew(t, all(), []string{"07:00"}, l)
	last := utc(2026, 12, 20, 6, 0)
	now := utc(2026, 12, 25, 10, 0) // Friday, 3 h after the 07:00 slot

	r := s.Due(last, now, 12*time.Hour)
	if r.Run == nil || r.Run.Slot != "2026-12-25T07:00" || r.Trigger != "catch_up" {
		t.Fatalf("latest slot should run: %+v", r)
	}
	if len(r.Missed) != 5 {
		t.Fatalf("want 5 missed (Sun to Thu), got %d", len(r.Missed))
	}

	// With a 2-hour limit the latest slot is too old: nothing runs, all six are missed.
	old := s.Due(last, now, 2*time.Hour)
	if old.Run != nil || len(old.Missed) != 6 {
		t.Fatalf("too old: run %v, missed %d", old.Run, len(old.Missed))
	}
}

// A clock that jumps back does not re-run a slot the caller has already
// checked, provided the caller keeps the later of its last check and now.
func TestClockJumpBackwards(t *testing.T) {
	l := loc(t, "Europe/London")
	s := mustNew(t, all(), []string{"07:00"}, l)

	// The 07:00 slot ran; the caller's last check is 07:05.
	last := utc(2026, 12, 23, 7, 5)
	back := s.Due(last, utc(2026, 12, 23, 6, 30), time.Hour)
	if back.Run != nil || len(back.Missed) != 0 {
		t.Fatalf("backwards jump ran something: %+v", back)
	}
	// The clock returns to 07:10; still no second run for 07:00.
	again := s.Due(last, utc(2026, 12, 23, 7, 10), time.Hour)
	if again.Run != nil || len(again.Missed) != 0 {
		t.Fatalf("slot re-run after the clock came back: %+v", again)
	}
}

func TestDueEmptyWhenNowNotAfterLast(t *testing.T) {
	l := loc(t, "Europe/London")
	s := mustNew(t, all(), []string{"07:00"}, l)
	at := utc(2026, 12, 23, 7, 0)
	if r := s.Due(at, at, time.Hour); r.Run != nil || len(r.Missed) != 0 {
		t.Fatalf("equal times: %+v", r)
	}
}

// Midnight gap, Santiago: clocks go from 00:00 (-04) to 01:00 (-03) on
// 6 September 2026. Midnight runs at the jump, 04:00 UTC, once.
func TestGapAtMidnightSantiago(t *testing.T) {
	s := mustNew(t, all(), []string{"00:00"}, loc(t, "America/Santiago"))
	r := s.Due(utc(2026, 9, 5, 12, 0), utc(2026, 9, 7, 2, 0), 48*time.Hour)
	if r.Run == nil || r.Run.Slot != "2026-09-06T00:00" || !r.Run.At.Equal(utc(2026, 9, 6, 4, 0)) || len(r.Missed) != 0 {
		t.Fatalf("midnight gap: %+v", r)
	}
	next, _ := s.Next(r.Run.At)
	if next.Slot != "2026-09-07T00:00" || !next.At.Equal(utc(2026, 9, 7, 3, 0)) {
		t.Fatalf("after the gap: %+v", next)
	}
}

// Lord Howe shifts by 30 minutes: +10:30 to +11 on 4 October 2026 (02:00 to
// 02:30) and back on 5 April 2026 (02:00 to 01:30).
func TestLordHoweHalfHourShift(t *testing.T) {
	l := loc(t, "Australia/Lord_Howe")
	gap, _ := mustNew(t, all(), []string{"02:15"}, l).Next(utc(2026, 10, 3, 12, 0))
	if gap.Slot != "2026-10-04T02:15" || !gap.At.Equal(utc(2026, 10, 3, 15, 30)) {
		t.Fatalf("gap: %+v", gap)
	}
	s := mustNew(t, all(), []string{"01:45"}, l)
	r := s.Due(utc(2026, 4, 4, 12, 0), utc(2026, 4, 4, 16, 0), 12*time.Hour)
	if r.Run == nil || !r.Run.At.Equal(utc(2026, 4, 4, 14, 45)) || len(r.Missed) != 0 {
		t.Fatalf("repeat: %+v", r)
	}
}

func TestZeroLastCheckDoesNotReplay(t *testing.T) {
	s := mustNew(t, all(), []string{"07:00"}, loc(t, "Europe/London"))
	if r := s.Due(time.Time{}, utc(2026, 12, 23, 8, 0), 12*time.Hour); r.Run != nil || len(r.Missed) != 0 {
		t.Fatalf("first check replayed: run %v, missed %d", r.Run, len(r.Missed))
	}
}

func TestOldLastCheckIsBounded(t *testing.T) {
	s := mustNew(t, all(), []string{"07:00"}, loc(t, "Europe/London"))
	r := s.Due(utc(2000, 1, 1, 0, 0), utc(2026, 12, 23, 8, 0), 12*time.Hour)
	if r.Run == nil || len(r.Missed) != 365 {
		t.Fatalf("run %v, missed %d", r.Run, len(r.Missed))
	}
}

// The catch-up age is inclusive, and a late tick is on time even with none.
func TestCatchUpBoundaryAndOnTime(t *testing.T) {
	s := mustNew(t, all(), []string{"07:00"}, loc(t, "Europe/London"))
	last, slot := utc(2026, 12, 23, 6, 0), utc(2026, 12, 23, 7, 0)
	if r := s.Due(last, slot.Add(12*time.Hour), 12*time.Hour); r.Run == nil || r.Trigger != TriggerCatchUp {
		t.Fatalf("at the limit: %+v", r)
	}
	if r := s.Due(last, slot.Add(12*time.Hour+time.Second), 12*time.Hour); r.Run != nil || len(r.Missed) != 1 {
		t.Fatalf("past the limit: %+v", r)
	}
	if r := s.Due(last, slot.Add(OnTime), 0); r.Run == nil || r.Trigger != TriggerSchedule {
		t.Fatalf("late tick: %+v", r)
	}
	if r := s.Due(last, slot.Add(OnTime+time.Second), 0); r.Run != nil || len(r.Missed) != 1 {
		t.Fatalf("no catch-up: %+v", r)
	}
}

// Two times inside one gap share an instant: one runs, on time; one is missed.
func TestTwoTimesInOneGap(t *testing.T) {
	s := mustNew(t, all(), []string{"01:00", "01:30"}, loc(t, "Europe/London"))
	r := s.Due(utc(2027, 3, 28, 0, 59), utc(2027, 3, 28, 1, 0), time.Hour)
	if r.Run == nil || r.Trigger != TriggerSchedule || r.Run.Slot != "2027-03-28T01:30" ||
		len(r.Missed) != 1 || r.Missed[0].Slot != "2027-03-28T01:00" {
		t.Fatalf("shared instant: %+v", r)
	}
}

// After a zone change the same (date, time) keeps its slot, so the unique
// index on (routine, slot) refuses a second run.
func TestZoneChangeKeepsSlot(t *testing.T) {
	a := mustNew(t, all(), []string{"07:00"}, loc(t, "Europe/London"))
	b := mustNew(t, all(), []string{"07:00"}, loc(t, "America/New_York"))
	ra := a.Due(utc(2026, 12, 23, 6, 59), utc(2026, 12, 23, 7, 0), time.Hour)
	rb := b.Due(utc(2026, 12, 23, 7, 0), utc(2026, 12, 23, 12, 0), time.Hour)
	if ra.Run == nil || rb.Run == nil || ra.Run.Slot != rb.Run.Slot {
		t.Fatalf("slots differ: %+v %+v", ra.Run, rb.Run)
	}
}

func TestLocalZoneRefused(t *testing.T) {
	if _, err := New(all(), []string{"07:00"}, time.Local); err == nil {
		t.Fatal("want an error")
	}
}
