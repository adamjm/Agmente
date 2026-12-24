// Package mapping turns the results of MCP read tools into the events and tasks the productivity screens show
// (docs/design/productivity-area-plan.md, 4.4; D-145). A mapping is written by the owner on the Mac. It holds no
// expressions and no code.
package mapping

import "time"

// Read says how one tool gives a list of records.
type Read struct {
	Tool   string            `json:"tool"`
	Args   map[string]any    `json:"args,omitempty"`
	List   string            `json:"list,omitempty"` // dot path to the array; empty means the result is the array
	Fields map[string]string `json:"fields"`         // record field -> dot path; "[]" steps into an array
}

// Write says how one action calls a tool.
type Write struct {
	Tool string         `json:"tool"`
	Args map[string]any `json:"args,omitempty"`
}

// Mapping is one server's mapping file.
type Mapping struct {
	Events   *Read                        `json:"events,omitempty"`
	Tasks    *Read                        `json:"tasks,omitempty"`
	Messages *Read                        `json:"messages,omitempty"`
	Writes   map[string]Write             `json:"writes,omitempty"` // "task_add", "task_done"
	Compose  map[string]map[string]string `json:"compose,omitempty"`
}

// Event is one normalised calendar event. All text is untrusted and length-capped.
type Event struct {
	ID       string
	Title    string
	Start    time.Time
	End      time.Time
	AllDay   bool
	Location string
	People   []string
	Video    string
}

// Task is one normalised task. All text is untrusted and length-capped.
type Task struct {
	ID        string
	Title     string
	Due       *time.Time // nil when the task has no due date
	DueAllDay bool       // the due value was a date with no time
	Note      string
	Origin    string
	Done      bool
}
