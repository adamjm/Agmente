package mapping

// Guessing a mapping from a server (docs/design/simplify-build-plan.md section 6, D-180). The gateway
// looks at a server's tools by name and schema, reads one list from one reading tool the owner allowed,
// and proposes the fields. Nothing here calls a server or stores anything: the caller does both. A
// guess is only a proposal; the owner checks the sample, and the gateway checks the mapping again
// before it is stored. The text of a tool is untrusted, and these functions only read names, keys and
// the shape of the answer.

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
)

// ToolDef is one tool of a server, as the catalogue holds it.
type ToolDef struct {
	Name        string
	Description string
	Schema      json.RawMessage
}

// Errors of InferRead. Their text is fixed; a server's own text is never shown.
var (
	ErrNoList    = errors.New("the answer holds no list of records")
	ErrNoRecords = errors.New("the answer holds no records to check the fields against")
	ErrNoFields  = errors.New("the records hold no id or title field")
	ErrNoStart   = errors.New("the records hold no start time")
)

// Word lists for the names. A tool whose name holds a write word is never a reader, whatever else it
// holds (delete_all_tasks is not read, though "all" reads).
var (
	taskNouns  = []string{"task", "tasks", "todo", "todos", "reminder", "reminders"}
	eventNouns = []string{"event", "events", "calendar", "meeting", "meetings", "appointment", "appointments", "agenda", "schedule"}
	readVerbs  = []string{"list", "get", "search", "find", "read", "fetch", "query", "show", "lookup", "retrieve", "today", "upcoming", "all"}
	writeVerbs = []string{"create", "add", "new", "update", "delete", "remove", "complete", "done", "close", "finish", "set",
		"send", "post", "write", "edit", "move", "archive", "mark", "reschedule", "cancel", "patch", "put"}
	addVerbs    = []string{"create", "add", "new"}
	doneVerbs   = []string{"complete", "done", "close", "finish"}
	listNames   = []string{"events", "tasks", "items", "results", "data", "value", "entries", "list", "records"}
	idNames     = []string{"id", "uid", "key", "taskId", "eventId"}
	titleNames  = []string{"title", "summary", "name", "subject", "text"}
	startNames  = []string{"start", "startTime", "start_time", "startsAt", "starts_at", "when", "begin"}
	endNames    = []string{"end", "endTime", "end_time", "endsAt", "ends_at", "finish"}
	dueNames    = []string{"due", "dueDate", "due_date", "deadline", "dueAt", "due_at"}
	doneNames   = []string{"done", "completed", "isCompleted", "is_completed", "status"}
	noteNames   = []string{"notes", "note", "description", "body"}
	placeNames  = []string{"location", "where", "place"}
	titleKeys   = []string{"title", "summary", "name", "subject"}
	dueKeys     = []string{"due", "dueDate", "due_date", "deadline"}
	idKeys      = []string{"id", "taskId", "task_id", "uid"}
	windowPairs = [][2]string{{"timeMin", "timeMax"}, {"start", "end"}, {"startDate", "endDate"}, {"from", "to"}, {"after", "before"}, {"since", "until"}}
)

// nameWords splits a tool name into lower case words, at underscores, dashes, dots and capitals.
func nameWords(name string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	runes := []rune(name)
	for i, r := range runes {
		switch {
		case r == '_' || r == '-' || r == '.' || r == ' ':
			flush()
		case r >= 'A' && r <= 'Z':
			if i > 0 && runes[i-1] >= 'a' && runes[i-1] <= 'z' {
				flush()
			}
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
	}
	flush()
	return words
}

func hasAny(words []string, list []string) bool {
	for _, w := range words {
		for _, l := range list {
			if w == l {
				return true
			}
		}
	}
	return false
}

// sortedTools returns the tools in name order, so the choice never depends on the server's order.
func sortedTools(tools []ToolDef) []ToolDef {
	out := append([]ToolDef(nil), tools...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ChooseRead picks the tool that reads a kind ("tasks" or "events"). A tool with a write word is never
// chosen. A tool with a read word is preferred. It reports false when no tool fits.
func ChooseRead(kind string, tools []ToolDef) (string, bool) {
	var nouns []string
	switch kind {
	case "tasks":
		nouns = taskNouns
	case "events":
		nouns = eventNouns
	default:
		return "", false
	}
	best, bestScore := "", 0
	for _, t := range sortedTools(tools) {
		words := nameWords(t.Name)
		if hasAny(words, writeVerbs) || !hasAny(words, nouns) {
			continue
		}
		score := 1
		if hasAny(words, readVerbs) {
			score = 2
		}
		if score > bestScore {
			best, bestScore = t.Name, score
		}
	}
	return best, best != ""
}

// ChooseWrite picks the tool that adds a task ("task_add") or finishes one ("task_done"). It needs a
// task word in the name and an add or done word. It reports false when no tool fits.
func ChooseWrite(action string, tools []ToolDef) (string, bool) {
	var verbs []string
	switch action {
	case "task_add":
		verbs = addVerbs
	case "task_done":
		verbs = doneVerbs
	default:
		return "", false
	}
	for _, t := range sortedTools(tools) {
		words := nameWords(t.Name)
		if hasAny(words, taskNouns) && hasAny(words, verbs) {
			return t.Name, true
		}
	}
	return "", false
}

// schemaOf reads the properties and the required names of a tool's input schema. A schema that does not
// parse has none.
func schemaOf(schema json.RawMessage) (map[string]bool, []string) {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	props := map[string]bool{}
	if len(schema) == 0 || json.Unmarshal(schema, &s) != nil {
		return props, nil
	}
	for k := range s.Properties {
		props[k] = true
	}
	return props, s.Required
}

// firstKey returns the first of the names the schema has.
func firstKey(props map[string]bool, names []string) string {
	for _, n := range names {
		if props[n] {
			return n
		}
	}
	return ""
}

// WriteArgs gives the arguments of a task write, with the placeholders {title}, {due} and {id}. It
// reports false when the schema has no field for the value, or requires a field the gateway does not
// fill in: such a write would fail, so it is not proposed.
func WriteArgs(action string, tool ToolDef) (map[string]any, bool) {
	props, required := schemaOf(tool.Schema)
	args := map[string]any{}
	switch action {
	case "task_add":
		titleKey := firstKey(props, titleKeys)
		if titleKey == "" {
			return nil, false
		}
		args[titleKey] = "{title}"
		if dueKey := firstKey(props, dueKeys); dueKey != "" {
			args[dueKey] = "{due}"
		}
	case "task_done":
		idKey := firstKey(props, idKeys)
		if idKey == "" {
			return nil, false
		}
		args[idKey] = "{id}"
	default:
		return nil, false
	}
	for _, r := range required {
		if _, ok := args[r]; !ok {
			return nil, false
		}
	}
	return args, true
}

// WindowArgs gives a reader of events the window of the sync: the placeholders {from} and {to}, under
// the names the tool's schema uses. It reports false when no pair of names is in the schema.
func WindowArgs(tool ToolDef) (map[string]any, bool) {
	props, _ := schemaOf(tool.Schema)
	for _, p := range windowPairs {
		if props[p[0]] && props[p[1]] {
			return map[string]any{p[0]: "{from}", p[1]: "{to}"}, true
		}
	}
	return nil, false
}

// findRecords finds the list of records in a decoded answer. A bare array is the list. Otherwise the
// array of objects with the most records is the list, one level down (or two, as "a.b"). Ties go to
// the names in listNames, then to the name order. An empty array is a list too.
func findRecords(root any) (string, []map[string]any, error) {
	if arr, ok := root.([]any); ok {
		return "", recordsOf(arr), nil
	}
	m, ok := root.(map[string]any)
	if !ok {
		return "", nil, ErrNoList
	}
	type cand struct {
		path string
		recs []map[string]any
	}
	var cands []cand
	keys := sortedKeys(m)
	for _, k := range keys {
		switch v := m[k].(type) {
		case []any:
			if isRecordArray(v) {
				cands = append(cands, cand{k, recordsOf(v)})
			}
		case map[string]any:
			for _, sk := range sortedKeys(v) {
				if arr, ok := v[sk].([]any); ok && isRecordArray(arr) {
					cands = append(cands, cand{k + "." + sk, recordsOf(arr)})
				}
			}
		}
	}
	if len(cands) == 0 {
		return "", nil, ErrNoList
	}
	best := cands[0]
	for _, c := range cands[1:] {
		if len(c.recs) > len(best.recs) || (len(c.recs) == len(best.recs) && nameRank(c.path) < nameRank(best.path)) {
			best = c
		}
	}
	return best.path, best.recs, nil
}

// isRecordArray reports whether an array holds only objects (it may be empty).
func isRecordArray(arr []any) bool {
	for _, v := range arr {
		if _, ok := v.(map[string]any); !ok {
			return false
		}
	}
	return true
}

// recordsOf returns the objects of an array of objects.
func recordsOf(arr []any) []map[string]any {
	out := make([]map[string]any, 0, len(arr))
	for _, v := range arr {
		if m, ok := v.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// nameRank orders list names: the preferred names first, then the rest by the name.
func nameRank(path string) int {
	last := path
	if i := strings.LastIndex(path, "."); i >= 0 {
		last = path[i+1:]
	}
	for i, n := range listNames {
		if last == n {
			return i
		}
	}
	return len(listNames)
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// fieldPath returns the path of a field in one record: the key itself when it holds a scalar, or its
// dateTime or date when it is an object (a start written as {"dateTime": ...}).
func fieldPath(rec map[string]any, key string) (string, bool) {
	switch v := rec[key].(type) {
	case string, json.Number, bool:
		return key, true
	case map[string]any:
		if _, ok := v["dateTime"].(string); ok {
			return key + ".dateTime", true
		}
		if _, ok := v["date"].(string); ok {
			return key + ".date", true
		}
	}
	return "", false
}

// pickField returns the first candidate name that some record holds, as a path.
func pickField(recs []map[string]any, names []string) string {
	for _, n := range names {
		for _, r := range recs {
			if p, ok := fieldPath(r, n); ok {
				return p
			}
		}
	}
	return ""
}

// InferRead proposes the read of one kind from a sample answer of the tool. It finds the list, the id,
// the title and (for events) the start, and the optional fields it can see. It fails with one of the
// Err values, and with ErrNoRecords when the answer has no record to check the names against.
func InferRead(kind string, tool ToolDef, result []byte) (Read, error) {
	root, err := decodeResult(result)
	if err != nil {
		return Read{}, err
	}
	list, recs, err := findRecords(root)
	if err != nil {
		return Read{}, err
	}
	if len(recs) == 0 {
		return Read{}, ErrNoRecords
	}
	fields := map[string]string{}
	if fields["id"] = pickField(recs, idNames); fields["id"] == "" {
		return Read{}, ErrNoFields
	}
	if fields["title"] = pickField(recs, titleNames); fields["title"] == "" {
		return Read{}, ErrNoFields
	}
	switch kind {
	case "events":
		if fields["start"] = pickField(recs, startNames); fields["start"] == "" {
			return Read{}, ErrNoStart
		}
		setIfFound(fields, "end", recs, endNames)
		setIfFound(fields, "location", recs, placeNames)
	case "tasks":
		setIfFound(fields, "due", recs, dueNames)
		setIfFound(fields, "done", recs, doneNames)
		setIfFound(fields, "note", recs, noteNames)
	default:
		return Read{}, ErrNoList
	}
	read := Read{Tool: tool.Name, List: list, Fields: fields}
	if kind == "events" {
		if args, ok := WindowArgs(tool); ok {
			read.Args = args
		}
	}
	return read, nil
}

// setIfFound sets an optional field when some record holds one of its names.
func setIfFound(fields map[string]string, field string, recs []map[string]any, names []string) {
	if p := pickField(recs, names); p != "" {
		fields[field] = p
	}
}
