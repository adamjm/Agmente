package mapping

import (
	"encoding/json"
	"errors"
	"testing"
)

func def(name, schema string) ToolDef {
	return ToolDef{Name: name, Schema: json.RawMessage(schema)}
}

const emptySchema = `{"type":"object","properties":{}}`

// ChooseRead picks a tool that reads the kind, and never a tool whose name says it writes.
func TestChooseReadPicksAReaderNeverAWriter(t *testing.T) {
	tools := []ToolDef{
		def("create_task", emptySchema),
		def("complete_task", emptySchema),
		def("list_tasks", emptySchema),
		def("list_events", emptySchema),
		def("delete_all_tasks", emptySchema),
	}
	if got, ok := ChooseRead("tasks", tools); !ok || got != "list_tasks" {
		t.Fatalf("tasks reader = %q, %v; want list_tasks", got, ok)
	}
	if got, ok := ChooseRead("events", tools); !ok || got != "list_events" {
		t.Fatalf("events reader = %q, %v; want list_events", got, ok)
	}
	// Only writers: nothing is chosen, so nothing can be read.
	if got, ok := ChooseRead("tasks", []ToolDef{def("create_task", emptySchema), def("delete_all_tasks", emptySchema)}); ok {
		t.Fatalf("a writer was chosen as the reader: %q", got)
	}
	// A tool about another kind is not a reader of tasks.
	if _, ok := ChooseRead("tasks", []ToolDef{def("list_events", emptySchema)}); ok {
		t.Fatal("an events tool was chosen for tasks")
	}
}

func TestChooseWriteByName(t *testing.T) {
	tools := []ToolDef{def("list_tasks", emptySchema), def("create_task", emptySchema), def("complete_task", emptySchema)}
	if got, ok := ChooseWrite("task_add", tools); !ok || got != "create_task" {
		t.Fatalf("task_add = %q, %v", got, ok)
	}
	if got, ok := ChooseWrite("task_done", tools); !ok || got != "complete_task" {
		t.Fatalf("task_done = %q, %v", got, ok)
	}
	if _, ok := ChooseWrite("task_add", []ToolDef{def("list_tasks", emptySchema)}); ok {
		t.Fatal("a reader was chosen as a writer")
	}
}

// WriteArgs takes the write only when its schema names a title (and an id for done), and it asks for
// nothing the gateway cannot fill in.
func TestWriteArgsNeedTheFieldsTheGatewayKnows(t *testing.T) {
	add := def("create_task", `{"type":"object","properties":{"summary":{"type":"string"},"due":{"type":"string"}},"required":["summary"]}`)
	args, ok := WriteArgs("task_add", add)
	if !ok || args["summary"] != "{title}" || args["due"] != "{due}" || len(args) != 2 {
		t.Fatalf("task_add args = %v, %v", args, ok)
	}
	needsList := def("create_task", `{"type":"object","properties":{"title":{"type":"string"},"list":{"type":"string"}},"required":["title","list"]}`)
	if _, ok := WriteArgs("task_add", needsList); ok {
		t.Fatal("a write with a required field the gateway does not fill was accepted")
	}
	done := def("complete_task", `{"type":"object","properties":{"taskId":{"type":"string"}},"required":["taskId"]}`)
	if args, ok := WriteArgs("task_done", done); !ok || args["taskId"] != "{id}" {
		t.Fatalf("task_done args = %v, %v", args, ok)
	}
	if _, ok := WriteArgs("task_done", def("complete_task", emptySchema)); ok {
		t.Fatal("a done write with no id field was accepted")
	}
}

func TestWindowArgsForAnEventReader(t *testing.T) {
	list := def("list_events", `{"type":"object","properties":{"timeMin":{"type":"string"},"timeMax":{"type":"string"}}}`)
	args, ok := WindowArgs(list)
	if !ok || args["timeMin"] != "{from}" || args["timeMax"] != "{to}" {
		t.Fatalf("window = %v, %v", args, ok)
	}
	if _, ok := WindowArgs(def("list_tasks", emptySchema)); ok {
		t.Fatal("a reader with no window got one")
	}
}

// InferRead reads the list and the field names from a structured answer.
func TestInferReadFromStructuredTasks(t *testing.T) {
	res := []byte(`{"structuredContent":{"tasks":[{"id":"t1","title":"Renew passport","due":"2026-12-30","done":false,"notes":"online"}]}}`)
	r, err := InferRead("tasks", def("list_tasks", emptySchema), res)
	if err != nil {
		t.Fatal(err)
	}
	if r.Tool != "list_tasks" || r.List != "tasks" {
		t.Fatalf("read = %+v", r)
	}
	for field, want := range map[string]string{"id": "id", "title": "title", "due": "due", "done": "done", "note": "notes"} {
		if r.Fields[field] != want {
			t.Fatalf("field %s = %q, want %q (fields %v)", field, r.Fields[field], want, r.Fields)
		}
	}
	if _, _, err := Tasks(r, res, nil); err != nil {
		t.Fatalf("the inferred read must normalise the answer it came from: %v", err)
	}
}

// A start may be an object (Google style); the field is then the dateTime inside it.
func TestInferReadEventStartInAnObject(t *testing.T) {
	res := []byte(`{"structuredContent":[{"id":"e1","summary":"Design sync","start":{"dateTime":"2026-12-28T10:00:00Z"},"end":{"dateTime":"2026-12-28T11:00:00Z"}}]}`)
	r, err := InferRead("events", def("list_events", `{"type":"object","properties":{"timeMin":{"type":"string"},"timeMax":{"type":"string"}}}`), res)
	if err != nil {
		t.Fatal(err)
	}
	if r.Fields["start"] != "start.dateTime" || r.Fields["end"] != "end.dateTime" || r.Fields["title"] != "summary" {
		t.Fatalf("fields = %v", r.Fields)
	}
	if r.List != "" {
		t.Fatalf("a bare array has no list path, got %q", r.List)
	}
	if r.Args["timeMin"] != "{from}" {
		t.Fatalf("the window was not kept: %v", r.Args)
	}
}

// Prose is not a list, and a tool that failed is not a list either: neither gives a mapping.
func TestInferReadRefusesProseAndErrors(t *testing.T) {
	prose := []byte(`{"content":[{"type":"text","text":"You have three tasks today."}]}`)
	if _, err := InferRead("tasks", def("list_tasks", emptySchema), prose); !errors.Is(err, ErrNotStructured) {
		t.Fatalf("prose err = %v, want ErrNotStructured", err)
	}
	failed := []byte(`{"isError":true,"content":[{"type":"text","text":"{\"tasks\":[]}"}]}`)
	if _, err := InferRead("tasks", def("list_tasks", emptySchema), failed); !errors.Is(err, ErrToolError) {
		t.Fatalf("error err = %v, want ErrToolError", err)
	}
}

func TestInferReadNeedsAListAndTheFields(t *testing.T) {
	if _, err := InferRead("tasks", def("list_tasks", emptySchema), []byte(`{"structuredContent":{"ok":true,"count":2}}`)); !errors.Is(err, ErrNoList) {
		t.Fatalf("no list err = %v, want ErrNoList", err)
	}
	if _, err := InferRead("tasks", def("list_tasks", emptySchema), []byte(`{"structuredContent":{"tasks":[{"ref":"x","label":"y"}]}}`)); !errors.Is(err, ErrNoFields) {
		t.Fatalf("no id err = %v, want ErrNoFields", err)
	}
	if _, err := InferRead("events", def("list_events", emptySchema), []byte(`{"structuredContent":{"events":[{"id":"e","summary":"s"}]}}`)); !errors.Is(err, ErrNoStart) {
		t.Fatalf("no start err = %v, want ErrNoStart", err)
	}
}

// An empty list names no fields, so nothing can be checked: the caller is told to try again when there
// are records to read.
func TestInferReadEmptyListHasNoFieldsToReadFrom(t *testing.T) {
	if _, err := InferRead("tasks", def("list_tasks", emptySchema), []byte(`{"structuredContent":{"tasks":[]}}`)); !errors.Is(err, ErrNoRecords) {
		t.Fatalf("empty list err = %v, want ErrNoRecords", err)
	}
}
