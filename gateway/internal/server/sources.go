package server

// Using a server for tasks or the calendar (simplify-build-plan section 6, D-180). The gateway proposes
// a mapping from a read tool the owner allowed, and stores nothing. The owner's device signs the exact
// mapping text. The gateway checks the signature, then the tool and the answer again, before it stores
// anything. Clear takes a use away and needs no signature. The mapping file format is the one the Mac
// admin writes (mapping.go), so an older file still designates its server.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/mapping"
	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/toolrules"
)

const (
	// sourceProposeWait bounds one proposal: one read of one tool (D-180).
	sourceProposeWait = 20 * time.Second
	// maxSourceMapping is the most mapping text a set may carry.
	maxSourceMapping = 64 * 1024
	// sourceSampleMax is how many records a proposal shows the owner.
	sourceSampleMax = 5
)

// sourceRow is one record of a proposal's sample. Only what the normaliser kept is shown.
type sourceRow struct {
	Title string `json:"title"`
	Start string `json:"start,omitempty"`
	Due   string `json:"due,omitempty"`
}

func isSourceMethod(method string) bool {
	switch method {
	case "_acpcode/productivity/source/propose", "_acpcode/productivity/source/set", "_acpcode/productivity/source/clear":
		return true
	}
	return false
}

// serveSources answers the three source methods. Each is full scope only, as the other productivity
// methods that read upstream or change the mappings are.
func (s *Server) serveSources(ctx context.Context, who audit.Who, method string, params *jsonv.Value) (any, *rpcError, bool) {
	if !isSourceMethod(method) || s.cfg.Productivity == nil {
		return nil, nil, false
	}
	if who.Scope != config.ScopeFull {
		return nil, forbidden(method), true
	}
	switch method {
	case "_acpcode/productivity/source/propose":
		res, rerr := s.sourcePropose(ctx, params)
		return res, rerr, true
	case "_acpcode/productivity/source/set":
		res, rerr := s.sourceSet(ctx, who, params)
		return res, rerr, true
	default:
		res, rerr := s.sourceClear(ctx, who, params)
		return res, rerr, true
	}
}

// sourceKind reads the kind param: "tasks" or "events".
func sourceKind(params *jsonv.Value) (string, *rpcError) {
	kind, ok := params.Get("kind").StringValue()
	if !ok || (kind != "tasks" && kind != "events") {
		return "", invalidParams("kind must be tasks or events")
	}
	return kind, nil
}

// storeKind is the item kind a source kind caches under (refresh.go).
func storeKind(kind string) string {
	if kind == "tasks" {
		return "task"
	}
	return "event"
}

// designatedSources says which server supplies tasks and events. The first server in id order that
// has the mapping is the one, as the agenda reads them. Null when none has it.
func designatedSources(maps map[string]mapping.Mapping) map[string]any {
	out := map[string]any{"tasks": nil, "events": nil}
	for _, id := range sortedKeys(maps) {
		m := maps[id]
		if out["tasks"] == nil && m.Tasks != nil {
			out["tasks"] = id
		}
		if out["events"] == nil && m.Events != nil {
			out["events"] = id
		}
	}
	return out
}

// readReason is the fixed word a failed read gives the owner. It never carries the server's text.
func readReason(err error) string {
	switch {
	case errors.Is(err, mcpclient.ErrTooLarge):
		return "too_large"
	case errors.Is(err, mapping.ErrNotStructured):
		return "not_structured"
	case errors.Is(err, mapping.ErrToolError):
		return "tool_error"
	case errors.Is(err, mapping.ErrNoList):
		return "no_list"
	case errors.Is(err, mapping.ErrNoRecords):
		return "no_records"
	case errors.Is(err, mapping.ErrNoFields):
		return "no_fields"
	case errors.Is(err, mapping.ErrNoStart):
		return "no_start"
	}
	return "shape"
}

// proposeResult is the answer of source/propose. A tool the owner has not allowed is not called: the
// answer names it with needsAllow, and carries no mapping.
func proposeResult(tool string, needsAllow bool) map[string]any {
	return map[string]any{
		"tool":        tool,
		"needsAllow":  needsAllow,
		"mapping":     "",
		"mappingHash": "",
		"sample":      []sourceRow{},
		"problems":    []string{},
		"writes":      map[string]bool{"task_add": false, "task_done": false},
	}
}

// sourcePropose reads one tool once and shows what a mapping of it would read. It stores nothing.
func (s *Server) sourcePropose(ctx context.Context, params *jsonv.Value) (any, *rpcError) {
	id, rerr := s.knownServer(params)
	if rerr != nil {
		return nil, rerr
	}
	kind, rerr := sourceKind(params)
	if rerr != nil {
		return nil, rerr
	}
	want := ""
	if v := params.Get("tool"); !v.IsNull() {
		name, ok := v.StringValue()
		if !ok || name == "" {
			return nil, invalidParams("tool must be a tool name")
		}
		want = name
	}
	if !s.proposing.TryLock() {
		return nil, &rpcError{Code: rpcRefused, Message: "a proposal is already running", Data: map[string]string{"reason": "busy"}}
	}
	defer s.proposing.Unlock()
	ctx, cancel := context.WithTimeout(ctx, sourceProposeWait)
	defer cancel()

	catalogue, err := s.store.ListTools(ctx, id)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the tools"}
	}
	defs := toolDefs(catalogue)
	name := want
	if name == "" {
		chosen, ok := mapping.ChooseRead(kind, defs)
		if !ok {
			return nil, &rpcError{Code: rpcRefused, Message: "the server has no read tool for this", Data: map[string]string{"reason": "no_read_tool"}}
		}
		name = chosen
	} else if findTool(catalogue, name) == nil {
		return nil, invalidParams("the server has no such tool")
	}
	row := findTool(catalogue, name)
	def := defOf(defs, name)
	if row == nil || row.Class != string(toolrules.ClassRead) || !storeUsable(row, string(toolrules.RuleRuns)) {
		return proposeResult(name, true), nil
	}
	up, ok := s.resolveProposalUpstream(ctx, id)
	if !ok {
		return nil, &rpcError{Code: rpcRefused, Message: "the server is not reachable", Data: map[string]string{"reason": "server_offline"}}
	}
	live, err := up.Tools(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcRefused, Message: "the server is not reachable", Data: map[string]string{"reason": "server_offline"}}
	}
	if !usableTool(row, live, string(toolrules.RuleRuns)) {
		return proposeResult(name, true), nil
	}

	args := map[string]any{}
	if kind == "events" {
		if w, ok := mapping.WindowArgs(def); ok {
			args = mapping.Expand(w, s.refresher().window())
		}
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot build the call"}
	}
	res, err := up.Call(ctx, name, raw)
	if err != nil {
		reason := "no_reply"
		if errors.Is(err, mcpclient.ErrTooLarge) {
			reason = "too_large"
		}
		return nil, &rpcError{Code: rpcRefused, Message: "the server did not answer", Data: map[string]string{"reason": reason}}
	}
	read, err := mapping.InferRead(kind, def, res)
	if err != nil {
		return nil, &rpcError{Code: rpcRefused, Message: "the answer cannot be read", Data: map[string]string{"reason": readReason(err)}}
	}
	m := mapping.Mapping{}
	sample, problems, rerr := normaliseSample(kind, read, res, s.agendaConfig().Location)
	if rerr != nil {
		return nil, rerr
	}
	if kind == "events" {
		m.Events = &read
	} else {
		m.Tasks = &read
		m.Writes = s.proposedWrites(catalogue, defs)
	}
	text, err := json.Marshal(m)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot encode the mapping"}
	}
	sum := sha256.Sum256(text)
	writes := map[string]bool{"task_add": false, "task_done": false}
	for action := range m.Writes {
		writes[action] = true
	}
	return map[string]any{
		"tool":        name,
		"needsAllow":  false,
		"mapping":     string(text),
		"mappingHash": hex.EncodeToString(sum[:]),
		"sample":      sample,
		"problems":    problems,
		"writes":      writes,
	}, nil
}

// normaliseSample runs the normaliser on the answer, the way the agenda will. It returns up to five
// records and the problems a set must not pass. A truncated answer is a problem: part of it is read.
func normaliseSample(kind string, read mapping.Read, res json.RawMessage, loc *time.Location) ([]sourceRow, []string, *rpcError) {
	out := []sourceRow{}
	problems := []string{}
	if kind == "events" {
		list, truncated, err := mapping.Events(read, res, loc)
		if err != nil {
			return nil, nil, &rpcError{Code: rpcRefused, Message: "the answer cannot be read", Data: map[string]string{"reason": readReason(err)}}
		}
		for _, e := range list {
			if len(out) == sourceSampleMax {
				break
			}
			out = append(out, sourceRow{Title: e.Title, Start: e.Start.Format(time.RFC3339)})
		}
		if truncated {
			problems = append(problems, "The answer was cut short, so only part of the events will show.")
		}
		return out, problems, nil
	}
	list, truncated, err := mapping.Tasks(read, res, loc)
	if err != nil {
		return nil, nil, &rpcError{Code: rpcRefused, Message: "the answer cannot be read", Data: map[string]string{"reason": readReason(err)}}
	}
	for _, t := range list {
		if len(out) == sourceSampleMax {
			break
		}
		row := sourceRow{Title: t.Title}
		if t.Due != nil {
			row.Due = t.Due.Format("2006-01-02")
		}
		out = append(out, row)
	}
	if truncated {
		problems = append(problems, "The answer was cut short, so only part of the tasks will show.")
	}
	return out, problems, nil
}

// toolDefs turns the catalogue into the normaliser's view of the tools.
func toolDefs(list []store.Tool) []mapping.ToolDef {
	out := make([]mapping.ToolDef, 0, len(list))
	for _, t := range list {
		out = append(out, mapping.ToolDef{Name: t.Name, Description: t.Description, Schema: json.RawMessage(t.InputSchema)})
	}
	return out
}

// defOf is the definition with this name, or an empty one.
func defOf(defs []mapping.ToolDef, name string) mapping.ToolDef {
	for _, d := range defs {
		if d.Name == name {
			return d
		}
	}
	return mapping.ToolDef{Name: name}
}

// proposedWrites are the task writes a mapping may carry: the tool the normaliser picks for each
// action, when the tool is a change the owner can undo (tappable). A write tool is never a read.
func (s *Server) proposedWrites(catalogue []store.Tool, defs []mapping.ToolDef) map[string]mapping.Write {
	out := map[string]mapping.Write{}
	for _, action := range []string{"task_add", "task_done"} {
		name, ok := mapping.ChooseWrite(action, defs)
		if !ok {
			continue
		}
		row := findTool(catalogue, name)
		if row == nil || row.Class == string(toolrules.ClassRead) || !tappable(*row) {
			continue
		}
		args, ok := mapping.WriteArgs(action, defOf(defs, name))
		if !ok {
			continue
		}
		out[action] = mapping.Write{Tool: name, Args: args}
	}
	return out
}

// sourceSet stores the owner's signed mapping for one kind of one server. The signature covers the
// server, the kind and the exact mapping text. The tools and the answer are checked again before
// anything is stored, so a tool that changed since the proposal is refused.
func (s *Server) sourceSet(ctx context.Context, who audit.Who, params *jsonv.Value) (any, *rpcError) {
	id, rerr := s.knownServer(params)
	if rerr != nil {
		return nil, rerr
	}
	kind, rerr := sourceKind(params)
	if rerr != nil {
		return nil, rerr
	}
	text, ok := params.Get("mapping").StringValue()
	if !ok || text == "" || len(text) > maxSourceMapping {
		return nil, invalidParams("mapping must be the mapping text, up to 64 KiB")
	}
	m, err := mapping.Parse([]byte(text))
	if err != nil {
		return nil, invalidParams("the mapping is not valid")
	}
	// A member that is not stored (compose among them) is refused: what is stored is what was signed.
	if m.Compose != nil {
		return nil, invalidParams("a mapping for a source holds no compose")
	}
	if kind == "tasks" && (m.Tasks == nil || m.Events != nil || m.Messages != nil) {
		return nil, invalidParams("a tasks mapping holds tasks and nothing else")
	}
	if kind == "events" && (m.Events == nil || m.Tasks != nil || m.Messages != nil || len(m.Writes) > 0) {
		return nil, invalidParams("an events mapping holds events and nothing else")
	}
	sum := sha256.Sum256([]byte(id + "\n" + kind + "\n" + text))
	if rerr := s.verifySignature(ctx, who, "source_set", hex.EncodeToString(sum[:]), params); rerr != nil {
		return nil, rerr
	}
	if rerr := s.checkSourceAgainstLive(ctx, id, kind, m); rerr != nil {
		return nil, rerr
	}

	// Once checked, the change is made whole, even if the socket closes now.
	cur, rerr := s.useSource(context.WithoutCancel(ctx), id, kind, m)
	if rerr != nil {
		return nil, rerr
	}
	// The kind is read again now, in the background, as a refresh would.
	r := s.refresher()
	go r.run(r.base(), id, cur)
	s.noteChanged(changedItems)
	s.audit.Log("source_set", with(who, audit.Fields{Reason: id + " " + kind}))
	return s.sourcesAnswer(ctx)
}

// checkSourceAgainstLive refuses a mapping whose tool no longer matches what the owner reviewed, or
// whose answer no longer reads. It calls the read tool once, as a propose does, and checks each write
// tool still listed and usable.
func (s *Server) checkSourceAgainstLive(ctx context.Context, id, kind string, m mapping.Mapping) *rpcError {
	ctx, cancel := context.WithTimeout(ctx, sourceProposeWait)
	defer cancel()
	catalogue, err := s.store.ListTools(ctx, id)
	if err != nil {
		return &rpcError{Code: rpcInternal, Message: "cannot read the tools"}
	}
	read := m.Tasks
	if kind == "events" {
		read = m.Events
	}
	row := findTool(catalogue, read.Tool)
	up, ok := s.resolveProposalUpstream(ctx, id)
	if !ok {
		return &rpcError{Code: rpcRefused, Message: "the server is not reachable", Data: map[string]string{"reason": "server_offline"}}
	}
	live, err := up.Tools(ctx)
	if err != nil {
		return &rpcError{Code: rpcRefused, Message: "the server is not reachable", Data: map[string]string{"reason": "server_offline"}}
	}
	if !usableTool(row, live, string(toolrules.RuleRuns)) || row.Class != string(toolrules.ClassRead) {
		reason := "rule_off"
		if row != nil && !sameDefinition(live, row.Name, row.SchemaHash) {
			reason = "tool_changed"
		}
		return &rpcError{Code: rpcRefused, Message: "the tool changed or is not allowed", Data: map[string]string{"reason": reason}}
	}
	raw, err := json.Marshal(mapping.Expand(read.Args, s.refresher().window()))
	if err != nil {
		return &rpcError{Code: rpcInternal, Message: "cannot build the call"}
	}
	res, err := up.Call(ctx, read.Tool, raw)
	if err != nil {
		return &rpcError{Code: rpcRefused, Message: "the server did not answer", Data: map[string]string{"reason": "no_reply"}}
	}
	// The answer can take a while: what the owner allows is read again before anything is stored.
	catalogue, err = s.store.ListTools(ctx, id)
	if err != nil {
		return &rpcError{Code: rpcInternal, Message: "cannot read the tools"}
	}
	if row = findTool(catalogue, read.Tool); !storeUsable(row, string(toolrules.RuleRuns)) || row.Class != string(toolrules.ClassRead) {
		return &rpcError{Code: rpcRefused, Message: "the tool changed or is not allowed", Data: map[string]string{"reason": "rule_off"}}
	}
	for action, w := range m.Writes {
		wrow := findTool(catalogue, w.Tool)
		if !usableTool(wrow, live, string(toolrules.RuleRuns), string(toolrules.RuleAsks)) || !tappable(*wrow) {
			return &rpcError{Code: rpcRefused, Message: "a write tool changed or is not allowed", Data: map[string]string{"reason": "write_changed", "action": action}}
		}
	}
	if _, problems, rerr := normaliseSample(kind, *read, res, s.agendaConfig().Location); rerr != nil {
		return rerr
	} else if len(problems) > 0 {
		return &rpcError{Code: rpcRefused, Message: "the answer is not complete", Data: map[string]string{"reason": "problems"}}
	}
	return nil
}

// useSource stores the signed use of one server and takes the kind from every other server: one
// server is used for a kind (info.sources), so the one the owner just chose replaces any other. It
// returns the server's mapping as stored.
func (s *Server) useSource(ctx context.Context, id, kind string, m mapping.Mapping) (mapping.Mapping, *rpcError) {
	// Held over the whole change: two sockets choosing at once must not take the use from each other.
	s.mappingMu.Lock()
	defer s.mappingMu.Unlock()
	var cur mapping.Mapping
	if rerr := s.editMapping(id, func(stored *mapping.Mapping) {
		if kind == "events" {
			stored.Events = m.Events
		} else {
			stored.Tasks, stored.Writes = m.Tasks, m.Writes
		}
		cur = *stored
	}); rerr != nil {
		return cur, rerr
	}
	maps, err := s.agendaMappings(ctx)
	if err != nil {
		return cur, &rpcError{Code: rpcInternal, Message: "cannot read the mappings"}
	}
	for other, om := range maps {
		if other == id || (kind == "tasks" && om.Tasks == nil) || (kind == "events" && om.Events == nil) {
			continue
		}
		if rerr := s.dropKind(ctx, other, kind); rerr != nil {
			return cur, rerr
		}
	}
	return cur, nil
}

// stopSource is the other way: the kind is no longer used from this server.
func (s *Server) stopSource(ctx context.Context, id, kind string) *rpcError {
	s.mappingMu.Lock()
	defer s.mappingMu.Unlock()
	return s.dropKind(ctx, id, kind)
}

// dropKind takes one kind out of a server's mapping, with the cached records of that kind. mappingMu
// is held.
func (s *Server) dropKind(ctx context.Context, id, kind string) *rpcError {
	if rerr := s.editMapping(id, func(cur *mapping.Mapping) {
		if kind == "events" {
			cur.Events = nil
		} else {
			cur.Tasks, cur.Writes = nil, nil
		}
	}); rerr != nil {
		return rerr
	}
	if err := s.store.ClearItemsOfKind(ctx, id, storeKind(kind)); err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "items_clear"})
		return &rpcError{Code: rpcInternal, Message: "cannot clear the cached items"}
	}
	return nil
}

// editMapping changes one server's stored mapping. One that is left with nothing is removed. mappingMu
// is held, so the read and the write are one step.
func (s *Server) editMapping(id string, change func(*mapping.Mapping)) *rpcError {
	dir := mapping.Dir(s.cfg.StateDir)
	cur, found, err := mapping.Load(dir, id)
	if err != nil {
		return &rpcError{Code: rpcInternal, Message: "cannot read the mapping"}
	}
	if !found {
		cur = mapping.Mapping{}
	}
	change(&cur)
	if cur.Events == nil && cur.Tasks == nil && cur.Messages == nil {
		if found {
			if err := mapping.Delete(dir, id); err != nil {
				return &rpcError{Code: rpcInternal, Message: "cannot remove the mapping"}
			}
		}
		return nil
	}
	data, err := json.Marshal(cur)
	if err != nil {
		return &rpcError{Code: rpcInternal, Message: "cannot encode the mapping"}
	}
	if err := mapping.Save(dir, id, data); err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "mapping_save"})
		return &rpcError{Code: rpcInternal, Message: "cannot store the mapping"}
	}
	return nil
}

// sourceClear takes one kind away from a server. It needs no signature: taking a use away only
// removes what the owner allowed. The cached records of that kind go with it.
func (s *Server) sourceClear(ctx context.Context, who audit.Who, params *jsonv.Value) (any, *rpcError) {
	id, rerr := s.knownServer(params)
	if rerr != nil {
		return nil, rerr
	}
	kind, rerr := sourceKind(params)
	if rerr != nil {
		return nil, rerr
	}
	if rerr := s.stopSource(context.WithoutCancel(ctx), id, kind); rerr != nil {
		return nil, rerr
	}
	s.noteChanged(changedItems)
	s.audit.Log("source_clear", with(who, audit.Fields{Reason: id + " " + kind}))
	return s.sourcesAnswer(ctx)
}

// sourcesAnswer is the designated sources after a change, as set and clear answer them.
func (s *Server) sourcesAnswer(ctx context.Context) (any, *rpcError) {
	maps, err := s.agendaMappings(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the mappings"}
	}
	return map[string]any{"sources": designatedSources(maps)}, nil
}
