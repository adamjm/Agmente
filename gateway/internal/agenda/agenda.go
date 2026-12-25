// Package agenda builds the Today, Upcoming and Tasks views from normalised events and tasks (D-145).
// It is pure: it takes the clock and the records as arguments and does no I/O.
package agenda

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"acpcode/gateway/internal/mapping"
)

// Config holds the owner's settings for the day logic. Location nil means UTC.
// WorkStart and WorkEnd are kept for later flags and are not used here.
type Config struct {
	Location    *time.Location
	WorkStart   string // "HH:MM"
	WorkEnd     string // "HH:MM"
	EarlyBefore string // "HH:MM": a first timed event before this is flagged "early"
}

// Event is a mapped event with the server it came from and its flags.
type Event struct {
	ServerID string
	mapping.Event
	Flags []string
}

// Task is a mapped task with the server it came from and its flags.
type Task struct {
	ServerID string
	mapping.Task
	Flags []string
}

// Day is one day of Upcoming. Routines holds the names of the routines that run that day,
// with a time appended ("Name 07:00") for each of their times.
type Day struct {
	Date     string
	Events   []Event
	Due      []Task
	Routines []string
}

// Routine is a schedule of named runs. Weekdays use 1 for Monday to 7 for Sunday. Slots, when set,
// gives the run times ("HH:MM", in order) that fall in [from, through]; it is used for every kind of
// schedule (D-169), and Weekdays and Times are read only when it is nil.
type Routine struct {
	Name     string
	Weekdays []int
	Times    []string
	Slots    func(from, through time.Time) []string
}

// MaxRoutineRunsPerDay is how many run times of one routine are listed for one day. The rest are
// one entry, "<name> and N more", so a short interval does not fill the day (D-169).
const MaxRoutineRunsPerDay = 6

// Section is one group of the Tasks view.
type Section struct {
	ID    string
	Total int
	Tasks []Task
}

func loc(cfg Config) *time.Location {
	if cfg.Location == nil {
		return time.UTC
	}
	return cfg.Location
}

// dayNum is the calendar day of t in l, counted from 1970-01-01. Days are compared as numbers,
// so a day is never a 24 hour span.
func dayNum(t time.Time, l *time.Location) int {
	y, m, d := t.In(l).Date()
	return int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

// dayStart is local midnight of the day numbered n.
func dayStart(n int, l *time.Location) time.Time {
	y, m, d := time.Unix(int64(n)*86400, 0).UTC().Date()
	return mapping.Midnight(y, m, d, l)
}

// isoWeekday gives 1 for Monday to 7 for Sunday.
func isoWeekday(t time.Time, l *time.Location) int {
	wd := int(t.In(l).Weekday())
	if wd == 0 {
		return 7
	}
	return wd
}

// allDayLength is the number of days an all-day event covers. The stored end is start plus 24 h,
// which is an hour off on a DST change day, so the length is rounded to whole days.
func allDayLength(e mapping.Event) int {
	n := int(math.Round(e.End.Sub(e.Start).Hours() / 24))
	if n < 1 {
		return 1
	}
	return n
}

// occupies reports whether e touches the days from..to-1 (day numbers in l).
func occupies(e mapping.Event, from, to int, l *time.Location) bool {
	if e.AllDay {
		first := dayNum(e.Start, l)
		last := first + allDayLength(e)
		return first < to && last > from
	}
	lo, hi := dayStart(from, l), dayStart(to, l)
	if !e.End.After(e.Start) {
		return !e.Start.Before(lo) && e.Start.Before(hi)
	}
	return e.Start.Before(hi) && e.End.After(lo)
}

// lessEvent puts all-day events first, then by start, then by title.
func lessEvent(a, b mapping.Event) bool {
	if a.AllDay != b.AllDay {
		return a.AllDay
	}
	if !a.Start.Equal(b.Start) {
		return a.Start.Before(b.Start)
	}
	return a.Title < b.Title
}

// lessTask puts tasks with a due date first, by due time, then by title.
func lessTask(a, b mapping.Task) bool {
	if (a.Due == nil) != (b.Due == nil) {
		return a.Due != nil
	}
	if a.Due != nil && !a.Due.Equal(*b.Due) {
		return a.Due.Before(*b.Due)
	}
	return a.Title < b.Title
}

func sortEvents(ev []Event) {
	sort.SliceStable(ev, func(i, j int) bool { return lessEvent(ev[i].Event, ev[j].Event) })
}

func sortTasks(tk []Task) {
	sort.SliceStable(tk, func(i, j int) bool { return before(tk[i], tk[j]) })
}

// Today returns the date (YYYY-MM-DD in cfg.Location), the events that overlap today, and the open
// tasks due today or overdue.
func Today(now time.Time, events []Event, tasks []Task, cfg Config) (string, []Event, []Task) {
	l := loc(cfg)
	today := dayNum(now, l)
	ev := []Event{}
	for _, e := range events {
		if occupies(e.Event, today, today+1, l) {
			ev = append(ev, e)
		}
	}
	sortEvents(ev)
	due := []Task{}
	for _, t := range tasks {
		if !t.Done && t.Due != nil && dayNum(*t.Due, l) <= today {
			due = append(due, t)
		}
	}
	sortTasks(due)
	return dayStart(today, l).Format("2006-01-02"), ev, due
}

// Upcoming returns the next days (tomorrow onward, days clamped to 1..14), each with its events,
// its open tasks due that day and its routines. Days with nothing are still returned.
func Upcoming(now time.Time, days int, events []Event, tasks []Task, routines []Routine, cfg Config) []Day {
	if days < 1 {
		days = 1
	}
	if days > 14 {
		days = 14
	}
	l := loc(cfg)
	first := dayNum(now, l) + 1
	out := make([]Day, 0, days)
	for i := 0; i < days; i++ {
		n := first + i
		day := Day{
			Date:     dayStart(n, l).Format("2006-01-02"),
			Events:   []Event{},
			Due:      []Task{},
			Routines: []string{},
		}
		for _, e := range events {
			if occupies(e.Event, n, n+1, l) {
				day.Events = append(day.Events, e)
			}
		}
		sortEvents(day.Events)
		for _, t := range tasks {
			if !t.Done && t.Due != nil && dayNum(*t.Due, l) == n {
				day.Due = append(day.Due, t)
			}
		}
		sortTasks(day.Due)
		wd := isoWeekday(dayStart(n, l), l)
		for _, r := range routines {
			if r.Slots != nil {
				day.Routines = append(day.Routines, routineLabels(r, dayStart(n, l), dayStart(n+1, l))...)
				continue
			}
			if !containsInt(r.Weekdays, wd) {
				continue
			}
			if len(r.Times) == 0 {
				day.Routines = append(day.Routines, r.Name)
			}
			for _, tm := range r.Times {
				day.Routines = append(day.Routines, r.Name+" "+tm)
			}
		}
		out = append(out, day)
	}
	return out
}

// routineLabels lists one routine's runs in [start, end): "<name> HH:MM" for up to
// MaxRoutineRunsPerDay of them, then "<name> and N more".
func routineLabels(r Routine, start, end time.Time) []string {
	// Slots are compared by instant, so the day's first and last instants are both included.
	times := r.Slots(start.Add(-time.Nanosecond), end.Add(-time.Nanosecond))
	var out []string
	for i, tm := range times {
		if i == MaxRoutineRunsPerDay {
			out = append(out, r.Name+" and "+strconv.Itoa(len(times)-MaxRoutineRunsPerDay)+" more")
			break
		}
		out = append(out, r.Name+" "+tm)
	}
	return out
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Sections groups tasks for the Tasks view: "today" (overdue and due today), "week" (after today up
// to the Sunday of this week) and "later" (the rest, and no date last). Done tasks stay in their
// section. open counts the tasks that are not done.
func Sections(now time.Time, tasks []Task, cfg Config) (int, []Section) {
	l := loc(cfg)
	today := dayNum(now, l)
	weekEnd := today + (7 - isoWeekday(now, l))
	open := 0
	var sToday, sWeek, sLater []Task
	for _, t := range tasks {
		if !t.Done {
			open++
		}
		switch {
		case t.Due == nil:
			sLater = append(sLater, t)
		case dayNum(*t.Due, l) <= today:
			sToday = append(sToday, t)
		case dayNum(*t.Due, l) <= weekEnd:
			sWeek = append(sWeek, t)
		default:
			sLater = append(sLater, t)
		}
	}
	list := []Section{
		{ID: "today", Tasks: sToday},
		{ID: "week", Tasks: sWeek},
		{ID: "later", Tasks: sLater},
	}
	for i := range list {
		if list[i].Tasks == nil {
			list[i].Tasks = []Task{}
		}
		sortTasks(list[i].Tasks)
		list[i].Total = len(list[i].Tasks)
	}
	return open, list
}

// Flag sets the flags of events and tasks in place. The earlier flags are cleared first.
//   - "clash": a timed event overlaps an earlier-starting timed event (touching ends do not). The later one is flagged.
//   - "early": the first timed event of a local day starts before cfg.EarlyBefore.
//   - "no_time": an open task due today or within the next 7 days has no event whose title contains its title.
func Flag(now time.Time, events []Event, tasks []Task, cfg Config) {
	l := loc(cfg)
	for i := range events {
		events[i].Flags = nil
	}
	for i := range tasks {
		tasks[i].Flags = nil
	}

	var timedIdx []int
	for i, e := range events {
		if !e.AllDay {
			timedIdx = append(timedIdx, i)
		}
	}
	sort.SliceStable(timedIdx, func(a, b int) bool {
		return events[timedIdx[a]].Start.Before(events[timedIdx[b]].Start)
	})

	// clash: the later of two overlapping events, in start order, is flagged once.
	flagged := map[int]bool{}
	for a := 0; a < len(timedIdx); a++ {
		ea := events[timedIdx[a]].Event
		for b := a + 1; b < len(timedIdx); b++ {
			eb := events[timedIdx[b]].Event
			if ea.Start.Before(eb.End) && eb.Start.Before(ea.End) && !flagged[timedIdx[b]] {
				flagged[timedIdx[b]] = true
				events[timedIdx[b]].Flags = append(events[timedIdx[b]].Flags, "clash")
			}
		}
	}

	// early: the earliest timed event of each day, against the setting.
	if early, err := time.Parse("15:04", cfg.EarlyBefore); err == nil {
		limit := early.Hour()*60 + early.Minute()
		seen := map[int]bool{}
		for _, i := range timedIdx {
			s := events[i].Start.In(l)
			day := dayNum(s, l)
			if seen[day] {
				continue
			}
			seen[day] = true
			if s.Hour()*60+s.Minute() < limit {
				events[i].Flags = append(events[i].Flags, "early")
			}
		}
	}

	// no_time: open tasks due in the next week with no event that names them.
	today := dayNum(now, l)
	for i := range tasks {
		t := tasks[i].Task
		if t.Done || t.Due == nil {
			continue
		}
		if d := dayNum(*t.Due, l); d < today || d > today+7 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(t.Title))
		if name == "" {
			continue
		}
		found := false
		for _, e := range events {
			if strings.Contains(strings.ToLower(e.Title), name) {
				found = true
				break
			}
		}
		if !found {
			tasks[i].Flags = append(tasks[i].Flags, "no_time")
		}
	}
}
