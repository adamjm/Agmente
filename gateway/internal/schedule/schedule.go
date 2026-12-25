// Package schedule works out when a routine's slots fall due. It is pure:
// no goroutines, no clock reads and no I/O. The caller loads the time zone
// and passes the instants in. See docs/design/productivity-area-plan.md
// section 2.4, D-143 and D-169 (the kinds of schedule).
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

// MaxTimes is the most times a weekly or monthly schedule may list in a day.
const MaxTimes = 4

// lookback bounds how far back Due lists missed slots, so a call with an old
// lastCheck cannot build an unbounded list.
const lookback = 366 * 24 * time.Hour

// Kinds of schedule (D-169). The empty kind is weekly, the only kind before D-169.
const (
	KindWeekly   = "weekly"
	KindInterval = "interval"
	KindMonthly  = "monthly"
	KindOnce     = "once"
)

// An interval is 15 minutes to a day (D-169).
const (
	MinEvery = 15
	MaxEvery = 24 * 60
)

// Trigger values, as routine_runs stores them.
const (
	TriggerSchedule = "schedule"
	TriggerCatchUp  = "catch_up"
)

// nextSpans are how far Next looks ahead, in turn. A week covers a weekly schedule; a month
// without the day, or a once slot a few months away, needs more.
var nextSpans = []time.Duration{9 * 24 * time.Hour, 70 * 24 * time.Hour, 400 * 24 * time.Hour}

// Schedule is a set of days and wall-clock times in one zone. Days use ISO numbering: 1 is Monday,
// 7 is Sunday. Which fields are used depends on Kind (D-169):
//   - weekly (Kind "" or KindWeekly): Days and Times.
//   - interval: Days, Every (minutes), and From and To, the first and last HH:MM of each day. The
//     slots of a day are From, From+Every, ... up to To, inclusive, and never run past To.
//   - monthly: MonthDays (1 to 31, or -1 for the last day of the month) and Times. A month without
//     the day skips it.
//   - once: Date (YYYY-MM-DD) and one time in Times.
type Schedule struct {
	Kind      string
	Days      []int
	Times     []string // "HH:MM", 24-hour, sorted
	Every     int      // interval: minutes between slots
	From, To  string   // interval: "HH:MM", the first and last slot of each day
	MonthDays []int    // monthly: 1 to 31, or -1 for the last day of the month; sorted
	Date      string   // once: "YYYY-MM-DD"
	Location  *time.Location
}

// Occurrence is one slot: a wall-clock time on a date in the schedule's zone,
// and the instant it runs at. Slot is the wall date and time only, without the
// zone, so a routine whose zone is changed cannot run one (date, time) twice.
// That also holds across a change of kind: the slot of every kind is the same
// wall-clock string.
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

// New builds a weekly schedule and checks it. Days and times are sorted in the result.
// It returns an error that names the field, never a value.
func New(days []int, times []string, loc *time.Location) (Schedule, error) {
	return NewOf(Schedule{Days: days, Times: times, Location: loc})
}

// NewOf checks a schedule of any kind and returns it with its lists sorted.
func NewOf(s Schedule) (Schedule, error) {
	s.Days = append([]int(nil), s.Days...)
	s.Times = append([]string(nil), s.Times...)
	s.MonthDays = append([]int(nil), s.MonthDays...)
	sort.Ints(s.Days)
	sort.Strings(s.Times)
	sort.Ints(s.MonthDays)
	if err := s.Validate(); err != nil {
		return Schedule{}, err
	}
	return s, nil
}

// Validate checks the schedule's fields for its kind.
func (s Schedule) Validate() error {
	if s.Location == nil {
		return errors.New("schedule: location is required")
	}
	// "Local" follows the host's setting and is not an IANA name (D-143).
	if s.Location.String() == "Local" {
		return errors.New("schedule: location must be a named time zone")
	}
	switch s.Kind {
	case "", KindWeekly:
		if s.Every != 0 || s.From != "" || s.To != "" || len(s.MonthDays) != 0 || s.Date != "" {
			return errors.New("schedule: a weekly schedule has days and times only")
		}
		if err := validDays(s.Days); err != nil {
			return err
		}
		return validTimes(s.Times, MaxTimes)
	case KindInterval:
		if len(s.Times) != 0 || len(s.MonthDays) != 0 || s.Date != "" {
			return errors.New("schedule: an interval schedule has days, every, from and to only")
		}
		if err := validDays(s.Days); err != nil {
			return err
		}
		if s.Every < MinEvery || s.Every > MaxEvery {
			return fmt.Errorf("schedule: everyMinutes: must be from %d to %d", MinEvery, MaxEvery)
		}
		from, okFrom := minutesOf(s.From)
		to, okTo := minutesOf(s.To)
		if !okFrom || !okTo {
			return errors.New("schedule: from and to: each must be HH:MM")
		}
		if from > to {
			return errors.New("schedule: from must not be after to")
		}
		return nil
	case KindMonthly:
		if len(s.Days) != 0 || s.Every != 0 || s.From != "" || s.To != "" || s.Date != "" {
			return errors.New("schedule: a monthly schedule has monthDays and times only")
		}
		if err := validMonthDays(s.MonthDays); err != nil {
			return err
		}
		return validTimes(s.Times, MaxTimes)
	case KindOnce:
		if len(s.Days) != 0 || len(s.MonthDays) != 0 || s.Every != 0 || s.From != "" || s.To != "" {
			return errors.New("schedule: a once schedule has date and time only")
		}
		if _, _, _, ok := parseDate(s.Date); !ok {
			return errors.New("schedule: date: must be YYYY-MM-DD")
		}
		if len(s.Times) != 1 {
			return errors.New("schedule: time: must be one HH:MM")
		}
		return validTimes(s.Times, 1)
	}
	return errors.New("schedule: kind must be weekly, interval, monthly or once")
}

func validDays(days []int) error {
	if len(days) == 0 {
		return errors.New("schedule: days: at least one day is required")
	}
	seenDay := map[int]bool{}
	for _, d := range days {
		if d < 1 || d > 7 {
			return errors.New("schedule: days: each day must be 1 (Monday) to 7 (Sunday)")
		}
		if seenDay[d] {
			return errors.New("schedule: days: a day is listed twice")
		}
		seenDay[d] = true
	}
	return nil
}

func validTimes(times []string, most int) error {
	if len(times) == 0 || len(times) > most {
		return fmt.Errorf("schedule: times: list 1 to %d times", most)
	}
	seenTime := map[string]bool{}
	for _, t := range times {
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

func validMonthDays(days []int) error {
	if len(days) == 0 {
		return errors.New("schedule: monthDays: list at least one day")
	}
	seen := map[int]bool{}
	for _, d := range days {
		if d == -1 || (d >= 1 && d <= 31) {
			if seen[d] {
				return errors.New("schedule: monthDays: a day is listed twice")
			}
			seen[d] = true
			continue
		}
		return errors.New("schedule: monthDays: each day must be 1 to 31, or -1 for the last day of the month")
	}
	return nil
}

// Next returns the first occurrence that runs strictly after the instant.
// It returns false for an invalid schedule, or when none falls within the look-ahead.
func (s Schedule) Next(after time.Time) (Occurrence, bool) {
	if s.Validate() != nil {
		return Occurrence{}, false
	}
	for _, span := range nextSpans {
		if list := s.occurrences(after, after.Add(span)); len(list) > 0 {
			return list[0], true
		}
	}
	return Occurrence{}, false
}

// Once returns the slot of a once schedule, whatever the time now is. Saving uses it to refuse a
// date that has passed. It returns false for any other kind or an invalid schedule.
func (s Schedule) Once() (Occurrence, bool) {
	if s.Kind != KindOnce || s.Validate() != nil {
		return Occurrence{}, false
	}
	y, mo, d, _ := parseDate(s.Date)
	h, m, _ := parseHM(s.Times[0])
	at, ok := resolve(y, mo, d, h, m, s.Location)
	if !ok {
		return Occurrence{}, false
	}
	return Occurrence{Slot: slotID(y, mo, d, h, m), At: at}, true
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

// clock is one wall-clock time of a day.
type clock struct{ h, m int }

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
		y, mo, d := day.Date()
		var prev time.Time
		for _, c := range s.clocksOn(day) {
			at, ok := resolve(y, mo, d, c.h, c.m, loc)
			if !ok {
				continue
			}
			// An interval inside a spring gap can resolve two of its slots to one instant. The
			// first keeps the instant and the later one is dropped, so two runs never start together.
			if s.Kind == KindInterval && at.Equal(prev) {
				continue
			}
			prev = at
			if at.After(after) && !at.After(through) {
				out = append(out, Occurrence{Slot: slotID(y, mo, d, c.h, c.m), At: at})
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

// clocksOn lists the wall-clock times the schedule has on the given date, in order.
func (s Schedule) clocksOn(day time.Time) []clock {
	y, mo, d := day.Date()
	switch s.Kind {
	case KindInterval:
		if !s.dayAllowed(isoWeekday(day)) {
			return nil
		}
		from, _ := minutesOf(s.From)
		to, _ := minutesOf(s.To)
		var out []clock
		for m := from; m <= to; m += s.Every {
			out = append(out, clock{m / 60, m % 60})
		}
		return out
	case KindMonthly:
		if !s.monthDayMatches(y, mo, d) {
			return nil
		}
	case KindOnce:
		if slotDate(y, mo, d) != s.Date {
			return nil
		}
	default:
		if !s.dayAllowed(isoWeekday(day)) {
			return nil
		}
	}
	var out []clock
	for _, t := range s.Times {
		h, m, _ := parseHM(t)
		out = append(out, clock{h, m})
	}
	return out
}

// monthDayMatches is true when the date is one of the schedule's month days. Each date is visited
// once, so a day listed twice (31 and -1 in a 31-day month) cannot give two slots.
func (s Schedule) monthDayMatches(y int, mo time.Month, d int) bool {
	last := time.Date(y, mo+1, 0, 0, 0, 0, 0, time.UTC).Day()
	for _, m := range s.MonthDays {
		if m == d || (m == -1 && d == last) {
			return true
		}
	}
	return false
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

// slotDate is the YYYY-MM-DD form of a date, as a once schedule stores it.
func slotDate(y int, mo time.Month, d int) string {
	return fmt.Sprintf("%04d-%02d-%02d", y, int(mo), d)
}

// parseDate accepts exactly YYYY-MM-DD for a real date.
func parseDate(s string) (int, time.Month, int, bool) {
	t, err := time.Parse("2006-01-02", s)
	if err != nil || len(s) != 10 || t.Format("2006-01-02") != s {
		return 0, 0, 0, false
	}
	y, mo, d := t.Date()
	return y, mo, d, true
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

// minutesOf is "HH:MM" as minutes after midnight.
func minutesOf(t string) (int, bool) {
	h, m, ok := parseHM(t)
	return h*60 + m, ok
}

// Between lists the slots with after < At <= through, oldest first. It returns nil for an invalid
// schedule. It is for read-only views (the agenda); it does not decide what runs.
func (s Schedule) Between(after, through time.Time) []Occurrence {
	if s.Validate() != nil || !through.After(after) {
		return nil
	}
	return s.occurrences(after, through)
}
