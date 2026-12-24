package agenda

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"acpcode/gateway/internal/mapping"
)

// LaterPageSize is how many tasks of the Later section one page holds (design section 6.5: "Later
// shows 20 then pages by cursor").
const LaterPageSize = 20

// ErrCursor is returned for a cursor that PageTasks did not give out.
var ErrCursor = errors.New("not a task cursor")

// position is what a cursor holds: the sort key of the last task of a page. It is a key and not an
// offset, so tasks that arrive or leave between two pages do not shift the next page.
type position struct {
	Due    *time.Time `json:"d,omitempty"`
	Title  string     `json:"t"`
	Server string     `json:"s"`
	ID     string     `json:"i"`
}

// before is the order of a section: lessTask, then server and id, so no two tasks are equal.
func before(a, b Task) bool {
	if lessTask(a.Task, b.Task) {
		return true
	}
	if lessTask(b.Task, a.Task) {
		return false
	}
	if a.ServerID != b.ServerID {
		return a.ServerID < b.ServerID
	}
	return a.ID < b.ID
}

// PageTasks returns the page of tasks that follows cursor ("" for the first page) and the cursor of
// the next page, "" on the last one. tasks must be in the order Sections gives. The page is never
// nil.
func PageTasks(tasks []Task, cursor string) (page []Task, next string, err error) {
	start := 0
	if cursor != "" {
		after, err := decodePosition(cursor)
		if err != nil {
			return nil, "", err
		}
		start = sort.Search(len(tasks), func(i int) bool { return before(after, tasks[i]) })
	}
	end := min(start+LaterPageSize, len(tasks))
	page = append([]Task{}, tasks[start:end]...)
	if end < len(tasks) {
		last := tasks[end-1]
		raw, err := json.Marshal(position{Due: last.Due, Title: last.Title, Server: last.ServerID, ID: last.ID})
		if err != nil {
			return nil, "", err
		}
		next = base64.RawURLEncoding.EncodeToString(raw)
	}
	return page, next, nil
}

func decodePosition(cursor string) (Task, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return Task{}, ErrCursor
	}
	var p position
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&p) != nil || p.Server == "" || p.ID == "" {
		return Task{}, ErrCursor
	}
	return Task{ServerID: p.Server, Task: mapping.Task{ID: p.ID, Title: p.Title, Due: p.Due}}, nil
}
