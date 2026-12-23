// Package schedule works out when a routine's slots fall due. It is pure:
// no goroutines, no clock reads and no I/O. The caller loads the time zone
// and passes the instants in. See docs/design/productivity-area-plan.md
// section 2.4 and D-143.
package schedule

import (
	"errors"
	"fmt"
	"sort"
	"time"
)

// PollInterval is how often the scheduler checks the wall clock.
const PollInterval = 30 * time.Second

// OnTime is how late a slot may be found and still be an on-time run (NFR-16).
// It runs whatever catchUp is, so a late tick cannot turn it into a miss.
const OnTime = 2 * PollInterval

// MaxTimes is the most times a schedule may list in a day.
const MaxTimes = 4

// lookback bounds how far back Due lists missed slots, so a call with an old
// lastCheck cannot build an unbounded list.
const lookback = 366 * 24 * time.Hour

// Trigger values, as routine_runs stores them.
const (
	TriggerSchedule = "schedule"
	TriggerCatchUp  = "catch_up"
)

// Schedule is a set of weekdays and wall-clock times in one zone.
// Days use ISO numbering: 1 is Monday, 7 is Sunday.
type Schedule struct {
	Days     []int
	Times    []string // "HH:MM", 24-hour, sorted
	Location *time.Location
}

// Occurrence is one slot: a wall-clock time on a date in the schedule's zone,
// and the instant it runs at. Slot is the wall date and time only, without the
// zone, so a routine whose zone is changed cannot run one (date, time) twice.
type Occurrence struct {
	Slot string
	At   time.Time
}

// Result is what is due for one poll. Run is nil when nothing runs. Missed
// lists the slots that will not run, oldest first. Trigger is set when Run is.
type Result struct {
	Run     *Occurrence
	Trigger string
	Missed  []Occurrence
}

// New builds a schedule and checks it. Days and times are sorted in the result.
// It returns an error that names the field, never a value.
func New(days []int, times []string, loc *time.Location) (Schedule, error) {
	s := Schedule{
		Days:     append([]int(nil), days...),
		Times:    append([]string(nil), times...),
		Location: loc,
	}
	sort.Ints(s.Days)
	sort.Strings(s.Times)
	if err := s.Validate(); err != nil {
		return Schedule{}, err
	}
	return s, nil
}

// Validate checks the schedule's fields.
func (s Schedule) Validate() error {
	if s.Location == nil {
		return errors.New("schedule: location is required")
	}
	// "Local" follows the host's setting and is not an IANA name (D-143).
	if s.Location.String() == "Local" {
		return errors.New("schedule: location must be a named time zone")
	}
	if len(s.Days) == 0 {
		return errors.New("schedule: days: at least one day is required")
	}
	seenDay := map[int]bool{}
	for _, d := range s.Days {
		if d < 1 || d > 7 {
			return errors.New("schedule: days: each day must be 1 (Monday) to 7 (Sunday)")
		}
		if seenDay[d] {
			return errors.New("schedule: days: a day is listed twice")
		}
		seenDay[d] = true
	}
	if len(s.Times) == 0 || len(s.Times) > MaxTimes {
		return fmt.Errorf("schedule: times: list 1 to %d times", MaxTimes)
	}
	seenTime := map[string]bool{}
	for _, t := range s.Times {
		if _, _, ok := parseHM(t); !ok {
			return errors.New("schedule: times: each time must be HH:MM")
		}
		if seenTime[t] {
			return errors.New("schedule: times: a time is listed twice")
		}
		seenTime[t] = true
	}
	return nil
}

// Next returns the first occurrence that runs strictly after the instant.
// It returns false for an invalid schedule.
func (s Schedule) Next(after time.Time) (Occurrence, bool) {
	if s.Validate() != nil {
		return Occurrence{}, false
	}
	// A weekday is at most 7 days away; the extra day covers a gap moving a slot forward.
	list := s.occurrences(after, after.Add(9*24*time.Hour))
	if len(list) == 0 {
		return Occurrence{}, false
	}
	return list[0], true
}

// Due works out what a poll at now must run, given the last instant the caller
// checked. Slots at or before lastCheck are not due, and slots after now are
// not yet. Of the slots in between, the latest runs once: as an on-time run
// when it is at most OnTime old, else as a catch-up when it is at most catchUp
// old. Every other slot in the window is reported as missed.
// A zero lastCheck means the routine was never checked: nothing is due. The
// caller should keep the later of lastCheck and now as its next lastCheck.
// Both instants are compared by the wall clock only.
func (s Schedule) Due(lastCheck, now time.Time, catchUp time.Duration) Result {
	// Round(0) drops the monotonic reading, which may stop while a Mac sleeps.
	lastCheck, now = lastCheck.Round(0), now.Round(0)
	if s.Validate() != nil || lastCheck.IsZero() || !now.After(lastCheck) {
		return Result{}
	}
	from := lastCheck
	if now.Sub(from) > lookback {
		from = now.Add(-lookback)
	}
	slots := s.occurrences(from, now)
	if len(slots) == 0 {
		return Result{}
	}
	latest := slots[len(slots)-1]
	age := now.Sub(latest.At)
	trigger := ""
	switch {
	case age <= OnTime:
		trigger = TriggerSchedule
	case age <= catchUp:
		trigger = TriggerCatchUp
	default:
		return Result{Missed: slots}
	}
	return Result{Run: &latest, Trigger: trigger, Missed: slots[:len(slots)-1]}
}

// occurrences lists every slot with after < At <= through, sorted by instant
// and then by slot.
func (s Schedule) occurrences(after, through time.Time) []Occurrence {
	loc := s.Location
	// Walk wall-clock dates from two days before to a day after the window.
	// A gap can move a slot forward by hours, never by days.
	startY, startM, startD := after.In(loc).Date()
	endY, endM, endD := through.In(loc).Date()
	first := time.Date(startY, startM, startD-2, 0, 0, 0, 0, time.UTC)
	last := time.Date(endY, endM, endD+1, 0, 0, 0, 0, time.UTC)

	var out []Occurrence
	for day := first; !day.After(last); day = day.AddDate(0, 0, 1) {
		if !s.dayAllowed(isoWeekday(day)) {
			continue
		}
		y, mo, d := day.Date()
		for _, t := range s.Times {
			h, mi, _ := parseHM(t)
			at, ok := resolve(y, mo, d, h, mi, loc)
			if !ok {
				continue
			}
			if at.After(after) && !at.After(through) {
				out = append(out, Occurrence{Slot: slotID(y, mo, d, h, mi), At: at})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.Before(out[j].At)
		}
		return out[i].Slot < out[j].Slot
	})
	return out
}

func (s Schedule) dayAllowed(d int) bool {
	for _, x := range s.Days {
		if x == d {
			return true
		}
	}
	return false
}

// resolve returns the instant a wall-clock time runs at in loc.
//   - An ordinary time gives its one instant.
//   - A time in a spring gap (it does not exist) gives the first instant that
//     exists, the moment the clock jumps forward.
//   - A time in an autumn repeat (it happens twice) gives the earlier instant.
func resolve(y int, mo time.Month, d, h, mi int, loc *time.Location) (time.Time, bool) {
	naive := time.Date(y, mo, d, h, mi, 0, 0, time.UTC)
	lo := naive.Add(-36 * time.Hour)
	hi := naive.Add(36 * time.Hour)
	_, oLo := lo.In(loc).Zone()
	_, oHi := hi.In(loc).Zone()

	var best time.Time
	found := false
	for _, o := range []int{oLo, oHi} {
		u := naive.Add(-time.Duration(o) * time.Second)
		uy, umo, ud := u.In(loc).Date()
		uh, umi, _ := u.In(loc).Clock()
		_, uo := u.In(loc).Zone()
		if uo != o || uy != y || umo != mo || ud != d || uh != h || umi != mi {
			continue
		}
		if !found || u.Before(best) {
			best, found = u, true
		}
	}
	if found {
		return best, true
	}
	if oLo == oHi {
		// The wall time is neither ordinary nor in a transition within 36 hours.
		return time.Time{}, false
	}
	// A spring gap. Bisect over whole seconds (transitions fall on whole
	// seconds) for the first instant on the far side of the jump.
	a, b := lo.Unix(), hi.Unix()
	for b-a > 1 {
		mid := a + (b-a)/2
		if _, o := time.Unix(mid, 0).In(loc).Zone(); o == oLo {
			a = mid
		} else {
			b = mid
		}
	}
	return time.Unix(b, 0).UTC(), true
}

// slotID is the stable identifier for one wall-clock (date, time).
func slotID(y int, mo time.Month, d, h, mi int) string {
	return fmt.Sprintf("%04d-%02d-%02dT%02d:%02d", y, int(mo), d, h, mi)
}

// isoWeekday maps Monday to 1 and Sunday to 7.
func isoWeekday(t time.Time) int {
	wd := int(t.Weekday())
	if wd == 0 {
		return 7
	}
	return wd
}

// parseHM accepts exactly "HH:MM" in 24-hour time.
func parseHM(t string) (int, int, bool) {
	if len(t) != 5 || t[2] != ':' {
		return 0, 0, false
	}
	for _, i := range []int{0, 1, 3, 4} {
		if t[i] < '0' || t[i] > '9' {
			return 0, 0, false
		}
	}
	h := int(t[0]-'0')*10 + int(t[1]-'0')
	m := int(t[3]-'0')*10 + int(t[4]-'0')
	if h > 23 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}
