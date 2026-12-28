package server

// The gateway's own task list (simplify-build-plan section 6, D-180). It needs no MCP server: the
// tasks live in the gateway's own store, so Today, Upcoming and Tasks work with nothing configured.
// The workspace agent reaches the list through two tools of a fixed proxy server named "gateway":
// gateway_tasks_list runs, and gateway_task_add asks, as any change does (D-178). The phone changes
// the list directly, through act, and a tap is the owner's approval of that one change.

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"acpcode/gateway/internal/agenda"
	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/mapping"
	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/upstream"
)

const (
	// ownServerID is the id the own list uses in the catalogue, the act methods and the phone. It is
	// not a 32-digit library id, so no library server can have it.
	ownServerID = "gateway"

	ownTasksList = "tasks_list"
	ownTaskAdd   = "task_add"

	// ownTaskKeep is how long a finished task stays on the list (D-148, D-180).
	ownTaskKeep = 30 * 24 * time.Hour

	// ownListCap is the most open tasks a read returns to the agent in one call.
	ownListCap = 200
)

// ownRules is each own tool's rule and class (ensureOwnTools).
var ownRules = map[string]struct {
	rule, class string
	reversible  bool
}{
	ownTasksList: {rule: "runs", class: "read", reversible: true},
	ownTaskAdd:   {rule: "asks", class: "change", reversible: true},
}

// ownToolDefs are the two tools of the own list, as the agent and the catalogue see them.
func ownToolDefs() []mcpclient.Tool {
	return []mcpclient.Tool{
		{
			Name:        ownTasksList,
			Description: "Lists the open tasks on the gateway's own list, with their ids and due dates.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
		},
		{
			Name:        ownTaskAdd,
			Description: "Adds one task to the gateway's own list. The title is up to 200 characters. The due date is optional, as YYYY-MM-DD.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"title":{"type":"string","maxLength":200},"due":{"type":"string","pattern":"^[0-9]{4}-[0-9]{2}-[0-9]{2}$"}},"required":["title"],"additionalProperties":false}`),
		},
	}
}

// ownUpstream is the own list's upstream for the proxy and the executor. It is the only place that
// changes the list for the agent, so a held call that is approved runs here, once.
type ownUpstream struct{ s *Server }

// Tools lists the two tools. The definitions are fixed, so the schema hash never changes at run time.
func (u ownUpstream) Tools(context.Context) ([]mcpclient.Tool, error) {
	return ownToolDefs(), nil
}

// Call runs one tool. Its arguments are checked here as well as against the schema, because a call
// may come from a proposal stored earlier.
func (u ownUpstream) Call(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	switch name {
	case ownTasksList:
		return u.list(ctx)
	case ownTaskAdd:
		return u.add(ctx, args)
	}
	return nil, fmt.Errorf("the gateway has no tool %q", name)
}

// list answers gateway_tasks_list: the open tasks, oldest due first, at most ownListCap.
func (u ownUpstream) list(ctx context.Context) (json.RawMessage, error) {
	tasks, err := u.s.store.OwnTasks(ctx)
	if err != nil {
		return nil, errors.New("cannot read the task list")
	}
	type row struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		Due   string `json:"due,omitempty"`
	}
	out := []row{}
	for _, t := range tasks {
		if t.DoneAt != "" {
			continue
		}
		if len(out) == ownListCap {
			break
		}
		out = append(out, row{ID: t.ID, Title: t.Title, Due: t.Due})
	}
	body, err := json.Marshal(out)
	if err != nil {
		return nil, errors.New("cannot encode the task list")
	}
	return textResult(string(body))
}

// add answers gateway_task_add: one new open task. The arguments are an object with a title and an
// optional due date, and no other member.
func (u ownUpstream) add(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Title string  `json:"title"`
		Due   *string `json:"due"`
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return nil, errors.New("the arguments do not match the tool")
	}
	title, due, err := checkOwnTask(in.Title, in.Due)
	if err != nil {
		return nil, err
	}
	at := actStamp(u.s.refresher().now())
	id, err := u.s.newOwnID()
	if err != nil {
		return nil, errors.New("cannot make a task id")
	}
	if err := u.s.addOwnTask(ctx, store.OwnTask{ID: id, Title: title, Due: due, Created: at, Updated: at}); err != nil {
		return nil, err
	}
	return textResult("Task added: " + id)
}

// checkOwnTask checks a title and an optional due date the way the act path does (agenda_api.go).
func checkOwnTask(rawTitle string, rawDue *string) (string, string, error) {
	title := strings.TrimSpace(rawTitle)
	if title == "" || utf8.RuneCountInString(title) > actTitleMax || hasControl(title) {
		return "", "", errors.New("the title must be 1 to 200 characters")
	}
	due := ""
	if rawDue != nil {
		if !dueDatePattern.MatchString(*rawDue) {
			return "", "", errors.New("the due date must be YYYY-MM-DD")
		}
		if _, err := time.Parse("2006-01-02", *rawDue); err != nil {
			return "", "", errors.New("the due date must be YYYY-MM-DD")
		}
		due = *rawDue
	}
	return title, due, nil
}

// addOwnTask stores a new task, refusing when the list is full. It notifies the phones.
func (s *Server) addOwnTask(ctx context.Context, t store.OwnTask) error {
	if err := s.store.AddOwnTask(ctx, t); err != nil {
		if errors.Is(err, store.ErrOwnTasksFull) {
			return errors.New("the task list is full")
		}
		s.audit.Log("store_error", audit.Fields{Reason: "own_task_add"})
		return errors.New("cannot store the task")
	}
	s.noteChanged(changedItems)
	return nil
}

// textResult is the MCP result of a tool that answers with one text block.
func textResult(text string) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": text}}})
}

// newOwnID is a random 128-bit id for a task, as lowercase hex.
func (s *Server) newOwnID() (string, error) {
	raw := make([]byte, 16)
	if _, err := io.ReadFull(s.rand, raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// ensureOwnTools puts the own tools in the catalogue at start, each with its rule and reviewed as it
// is now. The definitions and the rules are the gateway's own: no screen or command changes them, so
// a new wording in a later version must not leave a tool that nobody can review (D-180).
func (s *Server) ensureOwnTools(ctx context.Context) error {
	inputs, err := upstream.ToolInputs(ownToolDefs())
	if err != nil {
		return err
	}
	at := actStamp(s.refresher().now())
	if _, err := s.store.UpsertTools(ctx, ownServerID, inputs, at, "gateway"); err != nil {
		return err
	}
	changes := make([]store.RuleChange, 0, len(inputs))
	for _, in := range inputs {
		spec := ownRules[in.Name]
		changes = append(changes, store.RuleChange{Name: in.Name, Rule: spec.rule, ReviewedHash: in.SchemaHash, Class: spec.class, Reversible: &spec.reversible})
	}
	rev, err := s.store.SourceRevision(ctx, ownServerID)
	if err != nil {
		return err
	}
	_, err = s.store.SetToolRules(ctx, ownServerID, rev, changes, at, "gateway")
	return err
}

// ownAgenda is one own task as the agenda sees it. A due date is a day, so it is all day.
func ownAgenda(t store.OwnTask, loc *time.Location) agenda.Task {
	// The agent can add a task, so its title is cleaned as a server's title is.
	out := agenda.Task{ServerID: ownServerID, Task: mapping.Task{ID: t.ID, Title: mapping.PlainTitle(t.Title), Done: t.DoneAt != ""}, Flags: []string{}}
	if t.Due != "" {
		if day, err := time.Parse("2006-01-02", t.Due); err == nil {
			y, m, d := day.Date()
			start := mapping.Midnight(y, m, d, loc) // as a server's date is read
			out.Due, out.DueAllDay = &start, true
		}
	}
	return out
}

// ownAct runs task_add, task_done or task_undo on the own list. No upstream server is called, so the
// tool rules do not apply: the tap is the owner's approval. A clientId is still claimed before the
// change, so a resend gets the first answer (D-157).
func (s *Server) ownAct(ctx context.Context, who audit.Who, req actRequest, digest string, called *bool) (any, *rpcError) {
	r := s.refresher()
	now := actStamp(r.now())
	loc := s.agendaConfig().Location
	if req.action == "task_add" {
		n, err := s.store.CountOpenOwnTasks(ctx)
		if err != nil {
			return nil, notSent("cannot read the task list")
		}
		if n >= store.OwnTaskLimit {
			return nil, actRefusal("list_full")
		}
	} else {
		t, err := s.store.OwnTaskOf(ctx, req.itemID)
		if err != nil {
			return nil, notSent("cannot read the task list")
		}
		if t == nil {
			return nil, &rpcError{Code: rpcInvalidParams, Message: "unknown item", Data: map[string]string{"reason": "unknown_item"}}
		}
		// Already in the state asked for: nothing is changed, so nothing is claimed.
		if done := req.action == "task_done"; (t.DoneAt != "") == done {
			return map[string]any{"item": wireTaskOf(ownAgenda(*t, loc), true)}, nil
		}
	}
	if req.clientID != "" {
		claimed, err := s.store.ClaimAct(ctx, req.clientID, digest, now)
		if err != nil || !claimed {
			s.audit.Log("store_error", audit.Fields{Reason: "act_claim"})
			return nil, notSent("cannot record the act")
		}
	}
	*called = true
	var task store.OwnTask
	switch req.action {
	case "task_add":
		id, err := s.newOwnID()
		if err != nil {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot make a task id"}
		}
		task = store.OwnTask{ID: id, Title: req.title, Due: req.due, Created: now, Updated: now, ClientID: req.clientID}
		if err := s.addOwnTask(ctx, task); err != nil {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot store the task"}
		}
	default:
		found, err := s.store.SetOwnTaskDone(ctx, req.itemID, now, req.action == "task_done")
		if err != nil {
			s.audit.Log("store_error", audit.Fields{Reason: "own_task_done"})
			return nil, &rpcError{Code: rpcInternal, Message: "cannot store the change"}
		}
		if !found {
			return nil, &rpcError{Code: rpcInvalidParams, Message: "unknown item", Data: map[string]string{"reason": "unknown_item"}}
		}
		s.noteChanged(changedItems) // the other devices see it done or open
		t, err := s.store.OwnTaskOf(ctx, req.itemID)
		if err != nil || t == nil {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot read the task"}
		}
		task = *t
	}
	s.audit.Log("productivity_act", with(who, audit.Fields{Reason: req.action + " gateway ok"}))
	return map[string]any{"item": wireTaskOf(ownAgenda(task, loc), true)}, nil
}
