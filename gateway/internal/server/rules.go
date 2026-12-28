package server

// The owner's choice for each MCP tool: off, ask or allow (D-178), and the workspace's info for the
// app's home (plan 5.2 `_acpcode/productivity/info`). Every method here is full token scope only
// (-32003 otherwise). The rules methods exist whenever the MCP proxy is configured, the info only with
// the productivity block (-32601 otherwise). The proxy reads the rules on each call (storeCatalogue),
// so a change applies to the next tool call without a restart.
//
// No answer holds a server's URL, command, argument or secret: the list gives the id, name, the
// admin's sign-in text and the counts only.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/toolrules"
)

// maxRuleTools caps one rules/set batch. A real server has a few dozen tools.
const maxRuleTools = 1000

// Changed kinds of the _acpcode/productivity/changed notification are in routine_api.go. This file
// does not send it: no list of sockets that read the rules exists yet, so the app reloads on its own.

// ruleCounts is how many tools of a server are allowed, asked about or off, by what a call gets now
// (toolrules.Effective), and how many are new: not reviewed as they are now. The app reads these names.
type ruleCounts struct {
	Allow int `json:"allow"`
	Ask   int `json:"ask"`
	Off   int `json:"off"`
	New   int `json:"new"`
}

// countRules counts the effective rule of each tool, and the tools not reviewed as they are now.
func countRules(tools []store.Tool) ruleCounts {
	var c ruleCounts
	for _, t := range tools {
		switch toolrules.Effective(toToolrule(t), "") {
		case toolrules.RuleRuns:
			c.Allow++
		case toolrules.RuleAsks:
			c.Ask++
		default:
			c.Off++
		}
		if !toolrules.Reviewed(toToolrule(t)) {
			c.New++
		}
	}
	return c
}

// choiceOf is the one choice the app shows for a tool: what a call gets now (D-178).
func choiceOf(t store.Tool) string {
	switch toolrules.Effective(toToolrule(t), "") {
	case toolrules.RuleRuns:
		return "allow"
	case toolrules.RuleAsks:
		return "ask"
	}
	return "off"
}

func toToolrule(t store.Tool) toolrules.Tool {
	return toolrules.Tool{
		ServerID: t.ServerID, Name: t.Name, Class: toolrules.Class(t.Class), Rule: toolrules.Rule(t.Rule),
		Reversible: t.Reversible, SchemaHash: t.SchemaHash, ReviewedHash: t.ReviewedHash, OwnerOff: t.OwnerOff,
	}
}

// ruleInput is one tool of a rules/set batch, as the phone sent it. The choice is off, ask or allow;
// allow names its reason (because: reads, or undoable).
type ruleInput struct {
	Name         string
	Choice       string
	Because      string
	ReviewedHash string // the schema hash the owner saw; needed for ask and allow
	hasReviewed  bool
}

// buildRuleChanges checks a batch against the stored tools and returns the store's changes. It is
// all or nothing: the first problem returns its refusal and nothing is returned. Off is the owner's
// choice and needs no review; sent with the current hash it also counts as one. Ask and allow need the tool's current hash, so the owner must have seen
// what they approve (a tool changed since it was read is refused). Allow reads only the reason the
// owner gives: "reads" stores the tool as a read tool, "undoable" as a change tool, both reversible and
// runs. A send tool can never be allowed, by any reason, and the phone cannot take send away: that is
// the host command's job (D-178).
func buildRuleChanges(stored map[string]store.Tool, in []ruleInput) ([]store.RuleChange, *rpcError) {
	seen := map[string]bool{}
	out := make([]store.RuleChange, 0, len(in))
	for _, r := range in {
		if r.Name == "" {
			return nil, &rpcError{Code: rpcInvalidParams, Message: "a tool name is required"}
		}
		t, ok := stored[r.Name]
		if !ok {
			return nil, &rpcError{Code: rpcInvalidParams, Message: "unknown tool", Data: map[string]string{"reason": "unknown_tool"}}
		}
		if seen[r.Name] {
			return nil, &rpcError{Code: rpcInvalidParams, Message: "a tool is named twice in one change"}
		}
		seen[r.Name] = true
		switch r.Choice {
		case "off":
			reviewed := t.ReviewedHash
			if r.hasReviewed && r.ReviewedHash == t.SchemaHash {
				reviewed = t.SchemaHash // the owner saw this definition: it is no longer new
			}
			out = append(out, store.RuleChange{Name: r.Name, Rule: store.RuleOff, ReviewedHash: reviewed})
			continue
		case "ask", "allow":
		default:
			return nil, &rpcError{Code: rpcInvalidParams, Message: "choice must be off, ask or allow"}
		}
		class := ""
		if r.Choice == "allow" {
			switch r.Because {
			case "reads":
				class = store.ClassRead
			case "undoable":
				class = store.ClassChange
			default:
				return nil, &rpcError{Code: rpcRefused, Message: "say whether the tool only reads, or whether what it does can be undone", Data: map[string]string{"reason": "needs_reason"}}
			}
			if t.Class == store.ClassSend {
				return nil, &rpcError{Code: rpcRefused, Message: "a send tool cannot be allowed", Data: map[string]string{"reason": "send_cannot_run"}}
			}
		}
		if !r.hasReviewed {
			return nil, &rpcError{Code: rpcRefused, Message: "send the reviewedHash of the definition that was read", Data: map[string]string{"reason": "review_required"}}
		}
		if r.ReviewedHash != t.SchemaHash {
			return nil, &rpcError{Code: rpcRefused, Message: "the tool changed since it was read", Data: map[string]string{"reason": "changed"}}
		}
		change := store.RuleChange{Name: r.Name, Rule: store.RuleAsks, ReviewedHash: t.SchemaHash, Class: class}
		if r.Choice == "allow" {
			change.Rule = store.RuleRuns
			yes := true
			change.Reversible = &yes
		}
		out = append(out, change)
	}
	return out, nil
}

// serveRules answers the productivity info and the MCP tool-rule methods. handled is false for any
// other method, and for every method when the productivity block is absent (method not found).
func (s *Server) serveRules(ctx context.Context, who audit.Who, method string, params *jsonv.Value) (any, *rpcError, bool) {
	// The tool rules serve whenever the MCP proxy is configured, with either block (D-168); the
	// productivity info needs the block.
	switch method {
	case "_acpcode/productivity/info":
		if s.cfg.Productivity == nil {
			return nil, nil, false
		}
	case "_acpcode/mcp/rules/list", "_acpcode/mcp/rules/get", "_acpcode/mcp/rules/set":
		if !s.proxyConfigured() {
			return nil, nil, false
		}
	default:
		return nil, nil, false
	}
	if who.Scope != config.ScopeFull {
		return nil, forbidden(method), true
	}
	switch method {
	case "_acpcode/productivity/info":
		result, rerr := s.productivityInfo(ctx)
		return result, rerr, true
	case "_acpcode/mcp/rules/list":
		result, rerr := s.rulesList(ctx)
		return result, rerr, true
	case "_acpcode/mcp/rules/get":
		result, rerr := s.rulesGet(ctx, params)
		return result, rerr, true
	default:
		result, rerr := s.rulesSet(ctx, who, method, params)
		return result, rerr, true
	}
}

// libraryServerIDs reads the ids of the gateway's MCP server list. No secret leaves this function.
func (s *Server) libraryServerIDs() ([]string, *rpcError) {
	entries, err := s.library().Entries()
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the MCP server list"}
	}
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.ID)
	}
	return ids, nil
}

type rulesServerJSON struct {
	ID         string       `json:"id"`
	Name       string       `json:"name"`
	State      string       `json:"state"` // ok, offline or unknown (never checked)
	Since      string       `json:"since,omitempty"`
	Counts     ruleCounts   `json:"counts"`
	UsedBy     []routineRef `json:"usedBy"`
	SignInHelp string       `json:"signInHelp,omitempty"`
}

type routineRef struct {
	RoutineID string `json:"routineId"`
	Name      string `json:"name"`
}

// rulesList answers _acpcode/mcp/rules/list: every server of the list, with its rule counts.
func (s *Server) rulesList(ctx context.Context) (any, *rpcError) {
	s.wakeHealth() // a server added since the last check is checked now (source_health.go)
	entries, err := s.library().Entries()
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the MCP server list"}
	}
	// The routines part is empty without the productivity block: routines exist only with it.
	var routines []store.Routine
	if s.cfg.Productivity != nil {
		routines, err = s.store.ListRoutines(ctx)
		if err != nil {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
		}
	}
	out := make([]rulesServerJSON, 0, len(entries))
	for _, e := range entries {
		tools, err := s.store.ListTools(ctx, e.ID)
		if err != nil {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot read the tool rules"}
		}
		state, since, err := s.store.SourceState(ctx, e.ID)
		if err != nil {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot read the tool rules"}
		}
		usedBy := []routineRef{}
		for _, r := range routines {
			for _, id := range r.ServerIDs {
				if id == e.ID {
					usedBy = append(usedBy, routineRef{RoutineID: r.ID, Name: r.Name})
					break
				}
			}
		}
		out = append(out, rulesServerJSON{
			ID: e.ID, Name: e.Name, State: state, Since: since, Counts: countRules(tools),
			UsedBy: usedBy, SignInHelp: e.SignInHelp,
		})
	}
	return map[string]any{"servers": out}, nil
}

// knownServer checks a serverId param against the list. It returns the id, or the refusal.
func (s *Server) knownServer(params *jsonv.Value) (string, *rpcError) {
	id, ok := params.Get("serverId").StringValue()
	if !ok || !mcpservers.ValidID(id) {
		return "", &rpcError{Code: rpcInvalidParams, Message: "serverId is required", Data: map[string]string{"reason": "unknown_server"}}
	}
	ids, rerr := s.libraryServerIDs()
	if rerr != nil {
		return "", rerr
	}
	for _, have := range ids {
		if have == id {
			return id, nil
		}
	}
	return "", &rpcError{Code: rpcInvalidParams, Message: "unknown server", Data: map[string]string{"reason": "unknown_server"}}
}

// ruleToolJSON is one tool. Description and InputSchema are the server's own, untrusted text; with
// the name they are what SchemaHash covers, so the owner can read what they review. Choice is what a
// call gets now; IsNew is set until the owner has reviewed the definition as it is; CanAllow is false
// for a send tool, which can only ask (D-178).
type ruleToolJSON struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	InputSchema string `json:"inputSchema"`
	SchemaHash  string `json:"schemaHash"`
	Choice      string `json:"choice"`
	IsNew       bool   `json:"isNew"`
	CanAllow    bool   `json:"canAllow"`
}

// rulesGet answers _acpcode/mcp/rules/get {serverId}: the server's revision and its tools.
func (s *Server) rulesGet(ctx context.Context, params *jsonv.Value) (any, *rpcError) {
	id, rerr := s.knownServer(params)
	if rerr != nil {
		return nil, rerr
	}
	rev, err := s.store.SourceRevision(ctx, id)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the tool rules"}
	}
	tools, err := s.store.ListTools(ctx, id)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the tool rules"}
	}
	out := make([]ruleToolJSON, 0, len(tools))
	for _, t := range tools {
		out = append(out, ruleToolJSON{
			Name: t.Name, Title: t.Title, Description: t.Description, InputSchema: t.InputSchema,
			SchemaHash: t.SchemaHash, Choice: choiceOf(t), IsNew: !toolrules.Reviewed(toToolrule(t)),
			CanAllow: t.Class != store.ClassSend,
		})
	}
	return map[string]any{"revision": rev, "tools": out}, nil
}

// rulesSet answers _acpcode/mcp/rules/set {serverId, revision, tools: [{name, choice, because?, reviewedHash?}]}.
// choice is off, ask or allow (D-178). allow needs because (reads or undoable); a sending tool can
// never be allowed. The batch is saved all or nothing at the revision the owner read. reviewedHash is
// the schemaHash rules/get returned; it must be the tool's current one, and ask and allow need it.
// The choice takes effect for the next tool call: the proxy reads the rules from the store on each call.
func (s *Server) rulesSet(ctx context.Context, who audit.Who, method string, params *jsonv.Value) (any, *rpcError) {
	id, rerr := s.knownServer(params)
	if rerr != nil {
		return nil, rerr
	}
	rv, ok := params.Get("revision").Int()
	if !ok || rv < 0 {
		return nil, &rpcError{Code: rpcInvalidParams, Message: "revision must be a non-negative integer"}
	}
	// Checked first so an old read is named as such; the store checks it again with the write.
	cur, err := s.store.SourceRevision(ctx, id)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the tool rules"}
	}
	if cur != rv {
		return nil, staleRevision(cur)
	}
	list := params.Get("tools")
	if list.Kind != jsonv.Array || len(list.Arr) > maxRuleTools {
		return nil, &rpcError{Code: rpcInvalidParams, Message: fmt.Sprintf("tools must be an array of at most %d entries", maxRuleTools)}
	}
	in := make([]ruleInput, 0, len(list.Arr))
	for _, item := range list.Arr {
		if item.Kind != jsonv.Object {
			return nil, &rpcError{Code: rpcInvalidParams, Message: "each tool must be an object"}
		}
		var r ruleInput
		var ok bool
		if r.Name, ok = item.Get("name").StringValue(); !ok {
			return nil, &rpcError{Code: rpcInvalidParams, Message: "a tool name is required"}
		}
		if r.Choice, ok = item.Get("choice").StringValue(); !ok {
			return nil, &rpcError{Code: rpcInvalidParams, Message: "choice must be off, ask or allow"}
		}
		if !item.Get("because").IsNull() {
			if r.Because, ok = item.Get("because").StringValue(); !ok {
				return nil, &rpcError{Code: rpcInvalidParams, Message: "because must be reads or undoable"}
			}
		}
		if !item.Get("reviewedHash").IsNull() {
			r.hasReviewed = true
			if r.ReviewedHash, ok = item.Get("reviewedHash").StringValue(); !ok {
				return nil, &rpcError{Code: rpcInvalidParams, Message: "reviewedHash must be a string"}
			}
		}
		in = append(in, r)
	}
	stored, err := s.store.ListTools(ctx, id)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the tool rules"}
	}
	byName := make(map[string]store.Tool, len(stored))
	for _, t := range stored {
		byName[t.Name] = t
	}
	changes, rerr := buildRuleChanges(byName, in)
	if rerr != nil {
		return nil, rerr
	}
	by := who.Identity + "/" + who.Device
	next, err := s.store.SetToolRules(ctx, id, rv, changes, time.Now().UTC().Format(time.RFC3339), by)
	switch {
	case errors.Is(err, store.ErrStaleRevision):
		return nil, staleRevision(next)
	case errors.Is(err, store.ErrUnknownTool):
		return nil, &rpcError{Code: rpcInvalidParams, Message: "unknown tool", Data: map[string]string{"reason": "unknown_tool"}}
	case errors.Is(err, store.ErrNotReviewed):
		return nil, &rpcError{Code: rpcRefused, Message: "the tool changed since it was read", Data: map[string]string{"reason": "changed"}}
	case errors.Is(err, store.ErrIrreversible):
		return nil, &rpcError{Code: rpcRefused, Message: "an irreversible tool cannot be set to runs", Data: map[string]string{"reason": "irreversible_runs"}}
	case errors.Is(err, store.ErrRuleRefused):
		return nil, &rpcError{Code: rpcRefused, Message: "a send tool cannot be set to runs", Data: map[string]string{"reason": "send_cannot_run"}}
	case err != nil:
		return nil, &rpcError{Code: rpcInternal, Message: "cannot save the tool rules"}
	}
	s.audit.Log("rules_changed", with(who, audit.Fields{Method: method, Reason: fmt.Sprintf("tools=%d", len(changes))}))
	s.noteChanged(changedRules)
	return map[string]any{"revision": next}, nil
}

func staleRevision(current int64) *rpcError {
	return &rpcError{Code: rpcRefused, Message: "the tool rules changed since they were read", Data: map[string]any{"reason": "stale_revision", "revision": current}}
}

// productivityInfo answers _acpcode/productivity/info: the workspace, its runners and the counts the
// app's home shows. openTasks counts the gateway's own open tasks (D-180).
func (s *Server) productivityInfo(ctx context.Context) (any, *rpcError) {
	pc := s.cfg.Productivity
	ws, err := s.store.WorkspaceProject(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read projects"}
	}
	if ws == nil {
		return nil, &rpcError{Code: rpcInternal, Message: "the productivity workspace is not registered"}
	}
	open := 0
	s.permMu.Lock()
	for _, p := range s.perms {
		if p.agent != nil && p.agent.id == ws.ID {
			open++
		}
	}
	s.permMu.Unlock()
	pending, err := s.store.ListProposals(ctx, "pending", "")
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read proposals"}
	}
	routines, err := s.store.ListRoutines(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
	}
	openTasks, err := s.store.CountOpenOwnTasks(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the tasks"}
	}
	maps, err := s.agendaMappings(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the mappings"}
	}
	failed := 0
	for _, r := range routines {
		runs, err := s.store.RunsByRoutine(ctx, r.ID)
		if err != nil {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot read routine runs"}
		}
		// Runs are newest first: a routine counts when its last run failed.
		if len(runs) > 0 && runs[0].State == store.RunFailed {
			failed++
		}
	}
	return map[string]any{
		"workspace":    map[string]string{"projectId": ws.ID, "path": ws.Path},
		"runner":       pc.Runner,
		"sources":      designatedSources(maps),
		"shellRunner":  pc.ShellRunner,
		"timezone":     pc.Timezone,
		"workingHours": []string{pc.WorkingStart, pc.WorkingEnd},
		"counts": map[string]int{
			"approvals":      open + approvable(pending, time.Now()),
			"openTasks":      openTasks,
			"failedRoutines": failed,
		},
	}, nil
}

// approvable counts the pending proposals the owner can still approve: a rehearsal row never runs,
// and a row past its deadline waits only for the sweep.
func approvable(list []store.StoredProposal, now time.Time) int {
	n := 0
	for _, p := range list {
		if !p.Rehearsal && now.Before(p.Expires) {
			n++
		}
	}
	return n
}
