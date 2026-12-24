package mapping

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // the test must not depend on the host's zone files
)

var idTitle = Read{Tool: "t", Fields: map[string]string{"id": "id", "title": "title", "start": "start", "due": "due"}}

// An id is sent back to the server by a write, so it is kept exactly or the record is skipped.
func TestMappingIDsAreNeverAltered(t *testing.T) {
	long := strings.Repeat("A", 600) + "-tail"
	res := structured(`[{"id": "` + long + `", "title": "long"},
	  {"id": "` + strings.Repeat("B", maxID+1) + `", "title": "too long"},
	  {"id": "a\nb", "title": "control"},
	  {"id": "   ", "title": "blank"},
	  {"id": 12345678901234567, "title": "number"}]`)
	tasks, _, err := Tasks(idTitle, res, testLoc)
	if err != nil || len(tasks) != 2 {
		t.Fatalf("Tasks = %d, %v; want the long and the number id only", len(tasks), err)
	}
	if tasks[0].ID != long || tasks[1].ID != "12345678901234567" {
		t.Fatalf("ids were altered: %q, %q", tasks[0].ID, tasks[1].ID)
	}
}

// Bidi controls and Unicode line separators can disguise or split a title.
func TestMappingCleanRemovesBidiAndLineSeparators(t *testing.T) {
	res := structured(`[{"id": "a", "title": "x\u202Ey\u2028z\u2066w\u2029v\u200Fu"}, {"id": "b", "title": "👨\u200D👩"}]`)
	tasks, _, err := Tasks(idTitle, res, testLoc)
	if err != nil || len(tasks) != 2 {
		t.Fatalf("Tasks = %d, %v", len(tasks), err)
	}
	if tasks[0].Title != "x y z w v u" {
		t.Fatalf("title = %q", tasks[0].Title)
	}
	if tasks[1].Title != "👨\u200D👩" {
		t.Fatalf("emoji joiner was removed: %q", tasks[1].Title)
	}
}

func TestMappingEventsEqualEndGetsDefault(t *testing.T) {
	res := structured(`[{"id": "a", "title": "t", "start": "2026-01-05T09:00:00", "end": "2026-01-05T09:00:00"}]`)
	read := Read{Tool: "t", Fields: map[string]string{"id": "id", "title": "title", "start": "start", "end": "end"}}
	ev, _, err := Events(read, res, testLoc)
	if err != nil || len(ev) != 1 || ev[0].End.Sub(ev[0].Start) != time.Hour {
		t.Fatalf("Events = %+v, %v", ev, err)
	}
}

func TestMappingTrailingTextIsNotStructured(t *testing.T) {
	res := []byte(`{"content": [{"type": "text", "text": "[] and then some prose"}]}`)
	if _, _, err := Tasks(idTitle, res, testLoc); err != ErrNotStructured {
		t.Fatalf("err = %v", err)
	}
}

// An all-day event with no end ends at the next local midnight, also across a clock change and
// where the clock skips midnight itself (Santiago, 6 September 2026).
func TestMappingAllDayAcrossClockChanges(t *testing.T) {
	cases := []struct{ zone, day, end string }{
		{"Europe/London", "2026-03-29", "2026-03-30 00:00"},
		{"Europe/London", "2026-10-25", "2026-10-26 00:00"},
		{"America/Santiago", "2026-09-06", "2026-09-07 00:00"},
		{"America/Santiago", "2026-09-05", "2026-09-06 01:00"},
		{"America/Havana", "2026-03-08", "2026-03-09 00:00"},
	}
	for _, c := range cases {
		l, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Fatal(err)
		}
		ev, _, err := Events(idTitle, structured(`[{"id": "a", "title": "t", "start": "`+c.day+`"}]`), l)
		if err != nil || len(ev) != 1 {
			t.Fatalf("%s %s: %v %v", c.zone, c.day, ev, err)
		}
		if got := ev[0].Start.Format("2006-01-02"); got != c.day {
			t.Errorf("%s: start date = %s, want %s", c.zone, ev[0].Start, c.day)
		}
		if got := ev[0].End.Format("2006-01-02 15:04"); got != c.end {
			t.Errorf("%s %s: end = %s, want %s", c.zone, c.day, got, c.end)
		}
	}
}

// Numbers in a mapping's args reach the tool as written.
func TestMappingArgsKeepLargeNumbers(t *testing.T) {
	m, err := Parse([]byte(`{"tasks": {"tool": "t", "args": {"list": 12345678901234567}, "fields": {"id": "a", "title": "b"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(Expand(m.Tasks.Args, nil))
	if err != nil || string(out) != `{"list":12345678901234567}` {
		t.Fatalf("args = %s, %v", out, err)
	}
}

func TestMappingTasksRecordCap(t *testing.T) {
	res := structured(`[` + strings.Repeat(`{"id": "a", "title": "t"},`, maxRecords) + `{"id": "b", "title": "t"}]`)
	tasks, truncated, err := Tasks(idTitle, res, testLoc)
	if err != nil || len(tasks) != maxRecords || !truncated {
		t.Fatalf("Tasks = %d, %v, %v", len(tasks), truncated, err)
	}
}
