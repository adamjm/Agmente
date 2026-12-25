package server

// The owner's rules for the MCP tools of the productivity workspace (plan 5.2, FR-55, D-140), and the
// workspace's info for the app's home (plan 5.2 `_acpcode/productivity/info`). Every method here is
// full token scope only (-32003 otherwise) and exists only with the productivity block (-32601
// otherwise). Rules are read live by the workspace proxy (storeCatalogue), so a change applies to the
// next tool call without a restart.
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

// ruleCounts is how many tools of a server run, ask or are off, by the rule a call gets with no
// routine narrowing (toolrules.Effective).
type ruleCounts struct {
	Runs int `json:"runs"`
	Asks int `json:"asks"`
	Off  int `json:"off"`
}

// countRules counts the effective rule of each tool.
func countRules(tools []store.Tool) ruleCounts {
	var c ruleCounts
	for _, t := range tools {
		switch toolrules.Effective(toToolrule(t), "") {
		case toolrules.RuleRuns:
			c.Runs++
		case toolrules.RuleAsks:
			c.Asks++
		default:
			c.Off++
		}
	}
	return c
}

// toReviewCount is how many tools the owner has not reviewed as they are now: new tools and changed
// ones. A tool that acts as off until it is reviewed is counted here.
func toReviewCount(tools []store.Tool) int {
	n := 0
	for _, t := range tools {
		if t.ReviewedHash == "" || t.ReviewedHash != t.SchemaHash {
			n++
		}
	}
	return n
}

func toToolrule(t store.Tool) toolrules.Tool {
	return toolrules.Tool{
		ServerID: t.ServerID, Name: t.Name, Class: toolrules.Class(t.Class), Rule: toolrules.Rule(t.Rule),
		Reversible: t.Reversible, SchemaHash: t.SchemaHash, ReviewedHash: t.ReviewedHash, OwnerOff: t.OwnerOff,
	}
}

// ruleInput is one tool of a rules/set batch, as the phone sent it.
type ruleInput struct {
	Name         string
	Rule         string
	Class        string // "" keeps the stored class
	Reversible   *bool  // nil keeps the stored flag
	ReviewedHash string // the schema hash the owner saw; needed for runs and asks
	hasReviewed  bool   // false is allowed for off only: nothing is newly reviewed
}

// buildRuleChanges checks a batch against the stored tools and returns the store's changes. It is
// all or nothing: the first problem returns its refusal and nothing is returned. The checks here are
// the ones the owner must see before anything is saved: a send tool cannot be runs (toolrules), a
// reviewed hash must be the tool's current one (a tool changed since the owner read it is refused),
// and a name, rule or class must be known.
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
		switch toolrules.Rule(r.Rule) {
		case toolrules.RuleRuns, toolrules.RuleAsks, toolrules.RuleOff:
		default:
			return nil, &rpcError{Code: rpcInvalidParams, Message: "rule must be runs, asks or off"}
		}
		class := t.Class
		if r.Class != "" {
			switch toolrules.Class(r.Class) {
			case toolrules.ClassRead, toolrules.ClassChange, toolrules.ClassSend:
			default:
				return nil, &rpcError{Code: rpcInvalidParams, Message: "class must be read, change or send"}
			}
			class = r.Class
		}
		// A class change clears the flag unless the same change states it (the store does the same).
		reversible := t.Reversible && class == t.Class
		if r.Reversible != nil {
			reversible = *r.Reversible
		}
		if err := toolrules.ValidateSet(toolrules.Tool{Class: toolrules.Class(class), Reversible: reversible}, toolrules.Rule(r.Rule)); err != nil {
			if errors.Is(err, toolrules.ErrSendCannotRun) {
				return nil, &rpcError{Code: rpcRefused, Message: "a send tool cannot be set to runs", Data: map[string]string{"reason": "send_cannot_run"}}
			}
			if errors.Is(err, toolrules.ErrIrreversibleRuns) {
				return nil, &rpcError{Code: rpcRefused, Message: "an irreversible tool cannot be set to runs", Data: map[string]string{"reason": "irreversible_runs"}}
			}
			return nil, &rpcError{Code: rpcRefused, Message: "this rule is not allowed for this tool", Data: map[string]string{"reason": "rule_refused"}}
		}
		// The gateway never takes the current definition as reviewed: the owner may not have seen it.
		reviewed := t.ReviewedHash
		if r.hasReviewed {
			if r.ReviewedHash != t.SchemaHash {
				return nil, &rpcError{Code: rpcRefused, Message: "the tool changed since it was read", Data: map[string]string{"reason": "changed"}}
			}
			reviewed = r.ReviewedHash
		} else if toolrules.Rule(r.Rule) != toolrules.RuleOff {
			return nil, &rpcError{Code: rpcRefused, Message: "send the reviewedHash of the definition that was read", Data: map[string]string{"reason": "review_required"}}
		}
		// The flag is turned on only for the definition the owner reviewed, also with rule off.
		if r.Reversible != nil && *r.Reversible && !t.Reversible && reviewed != t.SchemaHash {
			return nil, &rpcError{Code: rpcRefused, Message: "send the reviewedHash of the definition that was read", Data: map[string]string{"reason": "review_required"}}
		}
		out = append(out, store.RuleChange{Name: r.Name, Rule: r.Rule, Class: r.Class, ReviewedHash: reviewed, Reversible: r.Reversible})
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
	ToReview   int          `json:"toReview"`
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
			ToReview: toReviewCount(tools), UsedBy: usedBy, SignInHelp: e.SignInHelp,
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
// the name they are what SchemaHash covers, so the owner can read what they review.
type ruleToolJSON struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	InputSchema string `json:"inputSchema"`
	SchemaHash  string `json:"schemaHash"`
	Class       string `json:"class"`
	Rule        string `json:"rule"`
	Reversible  bool   `json:"reversible"` // the owner says a call can be undone; false makes runs asks
	Reviewed    bool   `json:"reviewed"`   // reviewed as it is now
	Changed     bool   `json:"changed"`    // reviewed before, and the schema has changed since
	New         bool   `json:"new"`        // never reviewed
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
			Name: t.Name, Title: t.Title, Class: t.Class, Rule: t.Rule, Reversible: t.Reversible,
			Description: t.Description, InputSchema: t.InputSchema, SchemaHash: t.SchemaHash,
			Reviewed: t.ReviewedHash != "" && t.ReviewedHash == t.SchemaHash,
			Changed:  t.ReviewedHash != "" && t.ReviewedHash != t.SchemaHash,
			New:      t.ReviewedHash == "",
		})
	}
	return map[string]any{"revision": rev, "tools": out}, nil
}

// rulesSet answers _acpcode/mcp/rules/set {serverId, revision, tools: [{name, rule, class?, reviewedHash?}]}.
// The batch is saved all or nothing at the revision the owner read. reviewedHash is the schemaHash
// rules/get returned; it must be the tool's current one, and runs and asks need it. The rule takes
// effect for the next tool call: the workspace proxy reads the rules from the store on each call.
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
		if r.Rule, ok = item.Get("rule").StringValue(); !ok {
			return nil, &rpcError{Code: rpcInvalidParams, Message: "rule must be runs, asks or off"}
		}
		if !item.Get("reversible").IsNull() {
			if item.Get("reversible").Kind != jsonv.Bool {
				return nil, &rpcError{Code: rpcInvalidParams, Message: "reversible must be true or false"}
			}
			v := item.Get("reversible").B
			r.Reversible = &v
		}
		if !item.Get("class").IsNull() {
			if r.Class, ok = item.Get("class").StringValue(); !ok {
				return nil, &rpcError{Code: rpcInvalidParams, Message: "class must be read, change or send"}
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
// app's home shows. openTasks is 0 until the task source exists.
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
		"shellRunner":  pc.ShellRunner,
		"timezone":     pc.Timezone,
		"workingHours": []string{pc.WorkingStart, pc.WorkingEnd},
		"counts": map[string]int{
			"approvals":      open + approvable(pending, time.Now()),
			"openTasks":      0,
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
