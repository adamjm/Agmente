package mapping

import (
	"errors"
	"strings"
	"testing"
	"time"
)

var testLoc = time.FixedZone("TEST", 3600) // UTC+1, made-up zone

func eventRead() Read {
	return Read{Tool: "list_events", List: "items", Fields: map[string]string{
		"id": "eventId", "title": "summary", "start": "when.start", "end": "when.end",
		"location": "place", "people": "guests[].name", "video": "link",
	}}
}

func structured(v string) []byte {
	return []byte(`{"structuredContent": ` + v + `}`)
}

func TestMappingEventsStructured(t *testing.T) {
	res := structured(`{"items": [
	  {"eventId": "e1", "summary": "Planning", "when": {"start": "2026-01-05T09:00:00", "end": "2026-01-05T10:30:00"},
	   "place": "Room A", "guests": [{"name": "Ana"}, {"name": "Ben"}], "link": "https://example.test/m"},
	  {"eventId": "e2", "summary": "Lunch", "when": {"start": "2026-01-05T12:00:00"}}
	]}`)
	events, truncated, err := Events(eventRead(), res, testLoc)
	if err != nil || truncated {
		t.Fatalf("Events = _, %v, %v", truncated, err)
	}
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2", len(events))
	}
	e := events[0]
	if e.ID != "e1" || e.Title != "Planning" || e.AllDay || e.Location != "Room A" || e.Video != "https://example.test/m" {
		t.Fatalf("event 1 = %+v", e)
	}
	if strings.Join(e.People, ",") != "Ana,Ben" {
		t.Fatalf("people = %v", e.People)
	}
	if got := e.Start.In(testLoc).Format("2006-01-02 15:04"); got != "2026-01-05 09:00" {
		t.Fatalf("start = %s", got)
	}
	if got := e.End.In(testLoc).Format("15:04"); got != "10:30" {
		t.Fatalf("end = %s", got)
	}
	if got := events[1].End.Sub(events[1].Start); got != time.Hour {
		t.Fatalf("missing end gave %v, want 1h", got)
	}
}

func TestMappingEventsAllDayAndOffsets(t *testing.T) {
	res := structured(`{"items": [
	  {"eventId": "d1", "summary": "Holiday", "when": {"start": "2026-03-10"}},
	  {"eventId": "d2", "summary": "Offset", "when": {"start": "2026-03-10T08:00:00Z"}}
	]}`)
	events, _, err := Events(eventRead(), res, testLoc)
	if err != nil || len(events) != 2 {
		t.Fatalf("Events = %d, %v", len(events), err)
	}
	if !events[0].AllDay || events[0].End.Sub(events[0].Start) != 24*time.Hour {
		t.Fatalf("all-day event = %+v", events[0])
	}
	if got := events[0].Start.In(testLoc).Format("2006-01-02 15:04"); got != "2026-03-10 00:00" {
		t.Fatalf("all-day start in loc = %s", got)
	}
	if events[1].AllDay || events[1].Start.UTC().Hour() != 8 {
		t.Fatalf("RFC 3339 start = %+v", events[1])
	}
}

func TestMappingEventsSkipsInvalidRecords(t *testing.T) {
	res := structured(`{"items": [
	  {"summary": "No id", "when": {"start": "2026-01-05T09:00:00"}},
	  {"eventId": "x1", "when": {"start": "2026-01-05T09:00:00"}},
	  {"eventId": "x2", "summary": "Bad start", "when": {"start": "tomorrow"}},
	  {"eventId": "x3", "summary": "Good", "when": {"start": "2026-01-05T09:00:00"}}
	]}`)
	events, _, err := Events(eventRead(), res, testLoc)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].ID != "x3" {
		t.Fatalf("events = %+v, want only x3", events)
	}
}

func TestMappingEventsTextCapsAndControls(t *testing.T) {
	long := strings.Repeat("é", 250)
	res := structured(`{"items": [
	  {"eventId": "c1", "summary": "a\u0007b\u0000c` + long + `", "when": {"start": "2026-01-05"},
	   "place": "` + strings.Repeat("p", 400) + `",
	   "guests": [` + strings.Repeat(`{"name": "`+strings.Repeat("n", 100)+`"},`, 25) + `{"name": "last"}]}
	]}`)
	events, _, err := Events(eventRead(), res, testLoc)
	if err != nil || len(events) != 1 {
		t.Fatalf("Events = %d, %v", len(events), err)
	}
	e := events[0]
	if n := len([]rune(e.Title)); n > maxTitle {
		t.Fatalf("title has %d runes, cap %d", n, maxTitle)
	}
	if strings.ContainsAny(e.Title, "\x07\x00") {
		t.Fatal("control characters survived")
	}
	if !strings.HasPrefix(e.Title, "a b c") {
		t.Fatalf("control characters not turned to spaces: %q", e.Title[:10])
	}
	if n := len([]rune(e.Location)); n != maxText {
		t.Fatalf("location has %d runes, want %d", n, maxText)
	}
	if len(e.People) != maxPeople {
		t.Fatalf("people = %d, want %d", len(e.People), maxPeople)
	}
	for _, p := range e.People {
		if n := len([]rune(p)); n > maxPersonLn {
			t.Fatalf("person has %d runes", n)
		}
	}
}

func TestMappingEventsRecordCap(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"items": [`)
	for i := 0; i < maxRecords+5; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"eventId": "id`)
		b.WriteString(strings.Repeat("x", 1))
		b.WriteString(`", "summary": "t", "when": {"start": "2026-01-05"}}`)
	}
	b.WriteString(`]}`)
	events, truncated, err := Events(eventRead(), structured(b.String()), testLoc)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != maxRecords || !truncated {
		t.Fatalf("got %d events, truncated=%v; want %d and true", len(events), truncated, maxRecords)
	}
}

func TestMappingEventsRecordCapIgnoresInvalidExtras(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"items": [`)
	for i := 0; i < maxRecords; i++ {
		b.WriteString(`{"eventId": "v", "summary": "t", "when": {"start": "2026-01-05"}},`)
	}
	b.WriteString(`{"summary": "no id"}]}`)
	_, truncated, err := Events(eventRead(), structured(b.String()), testLoc)
	if err != nil || truncated {
		t.Fatalf("truncated = %v, %v; an invalid extra record must not mark truncation", truncated, err)
	}
}

func TestMappingResultForms(t *testing.T) {
	read := Read{Tool: "t", Fields: map[string]string{"id": "id", "title": "title"}}
	// JSON text in the single text block.
	text := []byte(`{"content": [{"type": "text", "text": "[{\"id\": \"a\", \"title\": \"One\"}]"}]}`)
	tasks, _, err := Tasks(read, text, testLoc)
	if err != nil || len(tasks) != 1 || tasks[0].Title != "One" {
		t.Fatalf("text JSON: %v, %v", tasks, err)
	}
	// Prose is a source error.
	prose := []byte(`{"content": [{"type": "text", "text": "You have two tasks today."}]}`)
	if _, _, err := Tasks(read, prose, testLoc); !errors.Is(err, ErrNotStructured) {
		t.Fatalf("prose error = %v, want ErrNotStructured", err)
	}
	// Two blocks: not one text block.
	two := []byte(`{"content": [{"type": "text", "text": "[]"}, {"type": "text", "text": "[]"}]}`)
	if _, _, err := Tasks(read, two, testLoc); !errors.Is(err, ErrNotStructured) {
		t.Fatalf("two blocks error = %v", err)
	}
	// A tool error.
	toolErr := []byte(`{"isError": true, "content": [{"type": "text", "text": "[]"}]}`)
	if _, _, err := Tasks(read, toolErr, testLoc); !errors.Is(err, ErrToolError) {
		t.Fatalf("isError error = %v", err)
	}
	// Not an object at all.
	if _, _, err := Tasks(read, []byte(`[1,2]`), testLoc); !errors.Is(err, ErrNotStructured) {
		t.Fatalf("array result error = %v", err)
	}
}

func TestMappingShapeErrors(t *testing.T) {
	res := structured(`{"items": {"eventId": "x"}, "other": []}`)
	if _, _, err := Events(eventRead(), res, testLoc); !errors.Is(err, ErrShape) {
		t.Fatalf("list not an array: %v", err)
	}
	missing := structured(`{"other": []}`)
	if _, _, err := Events(eventRead(), missing, testLoc); !errors.Is(err, ErrShape) {
		t.Fatalf("missing list path: %v", err)
	}
}

func TestMappingEmptyListPath(t *testing.T) {
	read := Read{Tool: "t", Fields: map[string]string{"id": "id", "title": "title"}}
	tasks, truncated, err := Tasks(read, structured(`[{"id": "a", "title": "One"}]`), testLoc)
	if err != nil || truncated || len(tasks) != 1 {
		t.Fatalf("bare array = %v, %v, %v", tasks, truncated, err)
	}
}

func TestMappingTasks(t *testing.T) {
	read := Read{Tool: "list_tasks", List: "tasks", Fields: map[string]string{
		"id": "taskId", "title": "name", "due": "dueDate", "note": "notes", "done": "completed", "origin": "source",
	}}
	res := structured(`{"tasks": [
	  {"taskId": "t1", "name": "Send form", "dueDate": "2026-01-06", "notes": "Ask first", "completed": false, "source": "mail"},
	  {"taskId": "t2", "name": "Pay", "dueDate": "2026-01-06T17:00:00", "completed": true},
	  {"taskId": "t3", "name": "Read", "dueDate": "not a date"},
	  {"name": "No id"},
	  {"taskId": "t4", "name": "String done", "completed": "yes"}
	]}`)
	tasks, truncated, err := Tasks(read, res, testLoc)
	if err != nil || truncated {
		t.Fatalf("Tasks = %v, %v", truncated, err)
	}
	if len(tasks) != 4 {
		t.Fatalf("got %d tasks, want 4", len(tasks))
	}
	if tasks[0].Due == nil || !tasks[0].DueAllDay || tasks[0].Note != "Ask first" || tasks[0].Origin != "mail" {
		t.Fatalf("task 1 = %+v", tasks[0])
	}
	if tasks[0].Done {
		t.Fatal("task 1 should be open")
	}
	if tasks[1].Due == nil || tasks[1].DueAllDay || !tasks[1].Done {
		t.Fatalf("task 2 = %+v", tasks[1])
	}
	if tasks[2].Due != nil {
		t.Fatal("an unparsable due must leave no due date")
	}
	if !tasks[3].Done {
		t.Fatal(`done "yes" should be done`)
	}
}
