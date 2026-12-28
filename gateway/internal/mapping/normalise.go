package mapping

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
	"unicode"
)

// Errors from reading a tool result. Their text is fixed: the tool's own text is never shown.
var (
	ErrToolError     = errors.New("the tool reported an error")
	ErrNotStructured = errors.New("the tool result is not structured data")
	ErrShape         = errors.New("the tool result does not have the shape the mapping expects")
)

// maxRecords caps one read (NFR-19 style bound; the rest is cut and marked truncated).
const maxRecords = 500

// Caps on text, in runes. Control characters become spaces first.
const (
	maxTitle    = 200
	maxText     = 300
	maxOrigin   = 200
	maxPeople   = 20
	maxPersonLn = 80
	maxID       = 1024 // bytes; a longer id is refused, never cut
)

// Events maps a read's result to events. Records without a valid id, title or start are skipped.
func Events(r Read, result []byte, loc *time.Location) (events []Event, truncated bool, err error) {
	if loc == nil {
		loc = time.UTC
	}
	recs, err := records(r, result)
	if err != nil {
		return nil, false, err
	}
	for _, rec := range recs {
		id, title := cleanID(str(rec, r.Fields["id"])), clean(str(rec, r.Fields["title"]), maxTitle)
		if id == "" || title == "" {
			continue
		}
		start, allDay, ok := when(str(rec, r.Fields["start"]), loc)
		if !ok {
			continue
		}
		if len(events) == maxRecords {
			return events, true, nil
		}
		end, _, endOK := when(str(rec, r.Fields["end"]), loc)
		if !endOK || !end.After(start) {
			if allDay {
				y, m, d := start.Date()
				end = Midnight(y, m, d+1, loc)
			} else {
				end = start.Add(time.Hour)
			}
		}
		var people []string
		for _, p := range strs(rec, r.Fields["people"]) {
			if len(people) == maxPeople {
				break
			}
			if p = clean(p, maxPersonLn); p != "" {
				people = append(people, p)
			}
		}
		events = append(events, Event{
			ID:       id,
			Title:    title,
			Start:    start,
			End:      end,
			AllDay:   allDay,
			Location: clean(str(rec, r.Fields["location"]), maxText),
			People:   people,
			Video:    clean(str(rec, r.Fields["video"]), maxText),
		})
	}
	return events, false, nil
}

// Tasks maps a read's result to tasks. Records without a valid id or title are skipped. A due value
// that does not parse leaves the task with no due date.
func Tasks(r Read, result []byte, loc *time.Location) (tasks []Task, truncated bool, err error) {
	if loc == nil {
		loc = time.UTC
	}
	recs, err := records(r, result)
	if err != nil {
		return nil, false, err
	}
	for _, rec := range recs {
		id, title := cleanID(str(rec, r.Fields["id"])), clean(str(rec, r.Fields["title"]), maxTitle)
		if id == "" || title == "" {
			continue
		}
		if len(tasks) == maxRecords {
			return tasks, true, nil
		}
		t := Task{
			ID:     id,
			Title:  title,
			Note:   clean(str(rec, r.Fields["note"]), maxText),
			Origin: clean(str(rec, r.Fields["origin"]), maxOrigin),
			Done:   isDone(str(rec, r.Fields["done"])),
		}
		if due, allDay, ok := when(str(rec, r.Fields["due"]), loc); ok {
			t.Due = &due
			t.DueAllDay = allDay
		}
		tasks = append(tasks, t)
	}
	return tasks, false, nil
}

// records returns the array the mapping's list path names, from the tool result.
func records(r Read, result []byte) ([]map[string]any, error) {
	root, err := decodeResult(result)
	if err != nil {
		return nil, err
	}
	if r.Fields["id"] == "" || r.Fields["title"] == "" {
		return nil, ErrShape
	}
	vals := pathValues(root, r.List)
	if len(vals) != 1 {
		return nil, ErrShape
	}
	arr, ok := vals[0].([]any)
	if !ok {
		return nil, ErrShape
	}
	out := make([]map[string]any, 0, len(arr))
	for _, v := range arr {
		if m, ok := v.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out, nil
}

// decodeResult returns the structured data of an MCP tools/call result: structuredContent when it is
// there, else the one text block of content when that text is JSON.
func decodeResult(result []byte) (any, error) {
	var res map[string]any
	if err := decodeJSON(result, &res); err != nil {
		return nil, ErrNotStructured
	}
	if isErr, _ := res["isError"].(bool); isErr {
		return nil, ErrToolError
	}
	if sc, ok := res["structuredContent"]; ok && sc != nil {
		return sc, nil
	}
	content, _ := res["content"].([]any)
	if len(content) != 1 {
		return nil, ErrNotStructured
	}
	block, _ := content[0].(map[string]any)
	if block == nil || block["type"] != "text" {
		return nil, ErrNotStructured
	}
	text, _ := block["text"].(string)
	var v any
	if err := decodeJSON([]byte(text), &v); err != nil {
		return nil, ErrNotStructured
	}
	return v, nil
}

// decodeJSON decodes one JSON value, keeping numbers as text.
func decodeJSON(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}

// pathValues follows a dot path. A segment ending in "[]" steps into an array (the segment before
// the brackets is its key, or empty when the value is the array itself). An empty path is the value.
func pathValues(root any, path string) []any {
	cur := []any{root}
	if path == "" {
		return cur
	}
	for _, seg := range strings.Split(path, ".") {
		fan := strings.HasSuffix(seg, "[]")
		key := strings.TrimSuffix(seg, "[]")
		var next []any
		for _, v := range cur {
			if key != "" {
				m, ok := v.(map[string]any)
				if !ok {
					continue
				}
				if v, ok = m[key]; !ok {
					continue
				}
				next = appendValue(next, v, fan)
				continue
			}
			next = appendValue(next, v, fan)
		}
		cur = next
	}
	return cur
}

func appendValue(next []any, v any, fan bool) []any {
	if !fan {
		return append(next, v)
	}
	if arr, ok := v.([]any); ok {
		return append(next, arr...)
	}
	return next
}

// str returns the first scalar at path as text, or "" when there is none.
func str(rec map[string]any, path string) string {
	if path == "" {
		return ""
	}
	for _, v := range pathValues(rec, path) {
		if s, ok := scalar(v); ok {
			return s
		}
	}
	return ""
}

// strs returns every scalar at path as text.
func strs(rec map[string]any, path string) []string {
	if path == "" {
		return nil
	}
	var out []string
	for _, v := range pathValues(rec, path) {
		if s, ok := scalar(v); ok {
			out = append(out, s)
		}
	}
	return out
}

func scalar(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case json.Number:
		return t.String(), true
	case bool:
		if t {
			return "true", true
		}
		return "false", true
	}
	return "", false
}

func isDone(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "yes", "1", "done", "completed":
		return true
	}
	return false
}

// when parses a time. RFC 3339 keeps its own offset; "2006-01-02" is an all-day date at midnight in
// loc; "2006-01-02T15:04:05" is a time in loc. The bool is true for an all-day date.
func when(s string, loc *time.Location) (time.Time, bool, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false, false
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, false, true
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		y, m, d := t.Date()
		return Midnight(y, m, d, loc), true, true
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04:05", s, loc); err == nil {
		return t, false, true
	}
	return time.Time{}, false, false
}

// Midnight is the start of a calendar day in loc; d may run past the month's end. Where the clock
// skips midnight, time.Date can answer with the day before, so step on to the first hour of the day.
func Midnight(y int, m time.Month, d int, loc *time.Location) time.Time {
	want := time.Date(y, m, d, 12, 0, 0, 0, time.UTC).Format("2006-01-02")
	t := time.Date(y, m, d, 0, 0, 0, 0, loc)
	for i := 0; i < 3 && t.Format("2006-01-02") < want; i++ {
		t = t.Add(time.Hour)
	}
	return t
}

// PlainTitle is a title as the agenda shows one, for a task that no server sent.
func PlainTitle(s string) string { return clean(s, maxTitle) }

// cleanID returns an id exactly as the server gave it, because a write sends it back. A blank id,
// one over maxID bytes or one with an unsafe character gives "" and the record is skipped.
func cleanID(s string) string {
	if len(s) > maxID || strings.TrimSpace(s) == "" || strings.IndexFunc(s, unsafeRune) >= 0 {
		return ""
	}
	return s
}

// unsafeRune is a control character, a line or paragraph separator, or a bidirectional control.
func unsafeRune(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp, unicode.Bidi_Control)
}

// clean turns unsafe characters into spaces, trims, and cuts to max runes.
func clean(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unsafeRune(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if rs := []rune(s); len(rs) > max {
		s = strings.TrimSpace(string(rs[:max]))
	}
	return s
}
