package server

// The executor runs an approved proposal at most once (D-141, FR-57, C-7). Approval re-checks the
// proposal and its tool, claims the row in the store, and only then calls the tool, so an approved
// call and a crash cannot leave a row that is still pending. A call that may have reached the server
// and got no usable answer is recorded as unknown, never retried. Nothing here sends anything to the
// agent.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/proposals"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/toolrules"
	"acpcode/gateway/internal/upstream"
)

// proposalCallTimeout bounds one approved call. The call is not retried, so the bound only decides
// when a silent server is recorded as unknown.
const proposalCallTimeout = 2 * time.Minute

// proposalApproveWait is the longest an approve answer is held. The request is answered on the
// socket's read path, so a slow server must not stall it: the calls go on, and an item not finished
// in time is answered with its state now and the reason in_progress.
const proposalApproveWait = 5 * time.Second

// proposalUpstream is the part of a gateway MCP server the executor uses. The proxy's upstream slot
// has these methods; tests supply their own.
type proposalUpstream interface {
	Tools(ctx context.Context) ([]mcpclient.Tool, error)
	Call(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error)
}

// proposalExecutor holds what one call of the proposal methods needs. resolve returns the upstream
// for a gateway server id; false means the server is not configured, or the workspace is not running.
type proposalExecutor struct {
	st      *store.Store
	audit   *audit.Logger
	who     audit.Who
	by      string // identity/device that decides, written to decided_by
	now     func() time.Time
	timeout time.Duration
	wait    time.Duration // how long approve waits before it answers; 0 waits for every item
	resolve func(ctx context.Context, serverID string) (proposalUpstream, bool)
	changed func(what string) // tells the app's sockets a kind changed; nil in tests and the sweep's no-op
}

// note tells the sockets that read the proposals that they changed.
func (e *proposalExecutor) note() {
	if e.changed != nil {
		e.changed(changedProposals)
	}
}

// itemResult is one entry of an approve or discard answer. Reason is set when nothing ran.
type itemResult struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

// proposalExecutor returns the executor for one request, using the proxy's upstreams.
func (s *Server) proposalExecutor(who audit.Who) *proposalExecutor {
	return &proposalExecutor{
		st: s.store, audit: s.audit, who: who, by: decider(who), now: time.Now, timeout: proposalCallTimeout,
		wait: proposalApproveWait, resolve: s.resolveProposalUpstream, changed: s.noteChanged,
	}
}

// decider is the identity and device that decided, as the audit names them.
func decider(who audit.Who) string {
	if who.Device == "" {
		return who.Identity
	}
	return who.Identity + "/" + who.Device
}

// resolveProposalUpstream finds the proxy's upstream for one gateway server. It is the same client
// the proxy uses for that server's tools, so the rules and the secrets are the gateway's own.
func (s *Server) resolveProposalUpstream(_ context.Context, serverID string) (proposalUpstream, bool) {
	if serverID == ownServerID {
		return ownUpstream{s: s}, true // the own list has no client: its tools run in the gateway (D-180)
	}
	w := s.wsMCP
	if w == nil {
		return nil, false
	}
	servers, _ := w.servers([]string{serverID})
	for _, sv := range servers {
		if sv.ID == serverID && sv.Upstream != nil {
			return sv.Upstream, true
		}
	}
	return nil, false
}

// toolFor returns the catalogue row of a stored proposal's tool, or nil when the server has none.
func (e *proposalExecutor) toolFor(ctx context.Context, serverID, name string) (*store.Tool, error) {
	list, err := e.st.ListTools(ctx, serverID)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Name == name {
			return &list[i], nil
		}
	}
	return nil, nil
}

// logProposal writes one audit line with the proposal's id, its server and tool names, and a short
// code. Arguments, results and summaries are never written.
func (e *proposalExecutor) logProposal(event string, p store.StoredProposal, code string) {
	reason := p.ID + " " + p.ServerID + "/" + p.Tool
	if code != "" {
		reason += " " + code
	}
	e.audit.Log(event, with(e.who, audit.Fields{Reason: reason}))
}

// approve runs each item in order, apart from the caller: a caller that stops waiting does not stop
// an approved call. Every item is decided on its own; one refusal does not stop the others. Each call
// is made after its claim, so a crash in the call leaves the row executing.
func (e *proposalExecutor) approve(ctx context.Context, items []approveItem) []itemResult {
	ctx = context.WithoutCancel(ctx)
	done := make(chan itemResult, len(items))
	go func() {
		for _, it := range items {
			done <- e.approveRecovered(ctx, it)
		}
	}()
	var late <-chan time.Time
	if e.wait > 0 {
		t := time.NewTimer(e.wait)
		defer t.Stop()
		late = t.C
	}
	out := make([]itemResult, 0, len(items))
	for len(out) < len(items) {
		select {
		case r := <-done:
			out = append(out, r)
		case <-late:
			for _, it := range items[len(out):] {
				r := itemResult{ID: it.id, Reason: "in_progress"}
				if p, err := e.st.GetProposal(ctx, it.id); err == nil && p != nil {
					r.State = string(p.State)
				}
				out = append(out, r)
			}
		}
	}
	return out
}

// approveRecovered is approveOne with a panic kept from ending the gateway (D-033). The panic value
// is not logged: it may hold arguments. A row already claimed stays executing and is unknown after a
// restart.
func (e *proposalExecutor) approveRecovered(ctx context.Context, it approveItem) (r itemResult) {
	defer func() {
		if v := recover(); v != nil {
			e.audit.Log("panic", with(e.who, audit.Fields{Reason: fmt.Sprintf("%T", v)}))
			r = itemResult{ID: it.id, Reason: "store_error"}
		}
	}()
	return e.approveOne(ctx, it)
}

// approveOne decides one approval. The checks run in this order: the proposal's own state (through
// proposals.CanApprove), the server being reachable, the tool's rule as the run's routine narrows it,
// the reviewed definition, and the claim. The rule is read after the server answers, so a rule turned
// off while a slow server was listing still refuses. Only a claim that commits leads to a call.
func (e *proposalExecutor) approveOne(ctx context.Context, it approveItem) itemResult {
	p, err := e.st.GetProposal(ctx, it.id)
	if err != nil {
		return itemResult{ID: it.id, Reason: "store_error"}
	}
	if p == nil {
		return itemResult{ID: it.id, Reason: reasonUnknownProposal}
	}
	refused := func(reason string) itemResult {
		e.logProposal("proposal_refused", *p, reason)
		return itemResult{ID: p.ID, State: string(p.State), Reason: reason}
	}
	refusedBy := func(err error) itemResult {
		var refusal *proposals.RefusalError
		if errors.As(err, &refusal) {
			return refused(refusal.Reason)
		}
		return refused("changed")
	}
	// A rehearsal, a decided, changed or expired row never reaches a server. "asks" stands for "not
	// off": the rule is checked below.
	if err := proposals.CanApprove(p.Proposal, it.hash, e.now(), "asks"); err != nil {
		return refusedBy(err)
	}

	// The server must be up and define the tool as it was when the call was proposed: a tool that
	// changed since does not run, also when its new definition is reviewed (D-141). Listing tools is
	// not a call to the tool.
	up, ok := e.resolve(ctx, p.ServerID)
	if !ok {
		return refused("server_offline")
	}
	listCtx, cancelList := context.WithTimeout(ctx, e.timeout)
	defer cancelList()
	live, err := up.Tools(listCtx)
	if err != nil {
		return refused("server_offline")
	}

	rule, tool, err := e.ruleFor(ctx, p.Proposal)
	if err != nil {
		return itemResult{ID: p.ID, State: string(p.State), Reason: "store_error"}
	}
	now := e.now()
	if err := proposals.CanApprove(p.Proposal, it.hash, now, rule); err != nil {
		return refusedBy(err)
	}
	// A tool with a catalogue row is here, because the rule above was not Off. A new tool asks
	// (D-178), so the owner's approval of the arguments is what lets it run. A proposal stored before
	// the definition was recorded needs the reviewed definition.
	want := p.SchemaHash
	if tool != nil && want == "" && tool.ReviewedHash == tool.SchemaHash {
		want = tool.SchemaHash
	}
	if tool == nil || !sameDefinition(live, p.Tool, want) {
		return refused("rule_off")
	}

	claimed, err := e.st.ClaimProposal(ctx, p.ID, p.Revision, p.ArgsHash, e.by, now)
	if err != nil {
		return itemResult{ID: p.ID, State: string(p.State), Reason: "store_error"}
	}
	if claimed {
		e.note()
	}
	if !claimed {
		// Another decision or a change came first. Say which, from the row as it is now.
		cur, err := e.st.GetProposal(ctx, p.ID)
		if err != nil || cur == nil {
			return itemResult{ID: p.ID, Reason: "store_error"}
		}
		reason := "changed"
		switch {
		case cur.State != proposals.Pending:
			reason = "already_decided"
		case !now.Before(cur.Expires):
			reason = "expired"
		}
		e.logProposal("proposal_refused", *cur, reason)
		return itemResult{ID: cur.ID, State: string(cur.State), Reason: reason}
	}
	e.logProposal("proposal_approved", *p, "")

	// The row is executing and committed. From here the call is made once, and nothing retries it.
	callCtx, cancelCall := context.WithTimeout(ctx, e.timeout)
	defer cancelCall()
	res, callErr := up.Call(callCtx, p.Tool, p.Args)
	to, code := outcomeOf(res, callErr)
	if err := e.st.FinishProposal(ctx, p.ID, to, code, e.now()); err != nil {
		e.audit.Log("store_error", with(e.who, audit.Fields{Reason: "proposal_finish"}))
		return itemResult{ID: p.ID, State: string(proposals.Executing), Reason: "store_error"}
	}
	e.logProposal("proposal_"+string(to), *p, code)
	e.note()
	return itemResult{ID: p.ID, State: string(to)}
}

// ruleFor is the rule that applies to running this proposal now, and the tool's catalogue row. The
// routine that stored it narrows the tool's rule (FR-60). A routine that is gone, or that no longer
// uses the server, gives off: its stored calls do not run.
func (e *proposalExecutor) ruleFor(ctx context.Context, p proposals.Proposal) (string, *store.Tool, error) {
	off := string(toolrules.RuleOff)
	tool, err := e.toolFor(ctx, p.ServerID, p.Tool)
	if err != nil || tool == nil {
		return off, tool, err
	}
	routine, err := e.st.GetRoutine(ctx, p.RoutineID)
	if err != nil {
		return off, tool, err
	}
	// The own list is in every run and is no server a routine picks (D-180).
	if routine == nil || (p.ServerID != ownServerID && !slices.Contains(routine.ServerIDs, p.ServerID)) {
		return off, tool, nil
	}
	narrow := toolrules.Rule(routine.Narrow[p.ServerID+"/"+p.Tool])
	return string(toolrules.Effective(toRulesTool(*tool), narrow)), tool, nil
}

// toRulesTool maps a catalogue row to the rules' tool.
func toRulesTool(t store.Tool) toolrules.Tool {
	return toolrules.Tool{
		ServerID: t.ServerID, Name: t.Name, Class: toolrules.Class(t.Class), Rule: toolrules.Rule(t.Rule),
		Reversible: t.Reversible, SchemaHash: t.SchemaHash, ReviewedHash: t.ReviewedHash, OwnerOff: t.OwnerOff,
	}
}

// sameDefinition reports whether the server's live list still holds the tool name with the hash
// want. A tool that is missing, or has another hash, is not the same one; no hash matches nothing.
func sameDefinition(live []mcpclient.Tool, name, want string) bool {
	inputs, err := upstream.ToolInputs(live)
	if err != nil {
		return false
	}
	for _, in := range inputs {
		if in.Name == name {
			return want != "" && in.SchemaHash == want
		}
	}
	return false
}

// outcomeOf turns the call's answer into the state the row takes. A call that may have reached the
// server and got no usable answer is unknown; a server that answered with an error is failed.
// The result text is never stored, so the code is a fixed word. A reply that was too large or cannot
// be read without doubt is unknown too: the tool may well have run, and "failed" would invite a
// second send.
func outcomeOf(res json.RawMessage, err error) (proposals.State, string) {
	switch {
	case errors.Is(err, mcpclient.ErrTooLarge):
		return proposals.Unknown, "too_large"
	case err != nil:
		return proposals.Unknown, "no_reply"
	}
	var fields map[string]json.RawMessage
	// ArgsHash refuses a repeated key and other JSON that two readers could take differently.
	if _, err := proposals.ArgsHash(res); err != nil || json.Unmarshal(res, &fields) != nil || fields == nil {
		return proposals.Unknown, "bad_reply"
	}
	if v, ok := fields["isError"]; ok && string(v) != "false" && string(v) != "null" {
		return proposals.Failed, "tool_error"
	}
	return proposals.Executed, "ok"
}

// discard closes each pending proposal as discarded. An id already decided gets its state and the
// reason already_decided.
func (e *proposalExecutor) discard(ctx context.Context, ids []string) []itemResult {
	out := make([]itemResult, 0, len(ids))
	for _, id := range ids {
		err := e.st.DiscardProposal(ctx, id, e.by, e.now())
		switch {
		case err == nil:
			e.audit.Log("proposal_discarded", with(e.who, audit.Fields{Reason: id}))
			e.note()
			out = append(out, itemResult{ID: id, State: string(proposals.Discarded)})
		case errors.Is(err, proposals.ErrIllegalTransition):
			cur, rerr := e.st.GetProposal(ctx, id)
			if rerr != nil || cur == nil {
				out = append(out, itemResult{ID: id, Reason: "store_error"})
				continue
			}
			out = append(out, itemResult{ID: id, State: string(cur.State), Reason: "already_decided"})
		case errors.Is(err, store.ErrNoProposal):
			out = append(out, itemResult{ID: id, Reason: reasonUnknownProposal})
		default:
			out = append(out, itemResult{ID: id, Reason: "store_error"})
		}
	}
	return out
}

// edit replaces a pending proposal's arguments. The new arguments must match the tool's own input
// schema, and the owner must have seen the current hash. The refusal reasons are the ones the
// proposals package names; invalid_args is a bad parameter and the others are refusals by state.
func (e *proposalExecutor) edit(ctx context.Context, id, hash string, args json.RawMessage) (*store.StoredProposal, *rpcError) {
	p, err := e.st.GetProposal(ctx, id)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read proposals"}
	}
	if p == nil {
		return nil, unknownProposal()
	}
	tool, err := e.toolFor(ctx, p.ServerID, p.Tool)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read tools"}
	}
	if tool == nil {
		return nil, editRefusal(proposals.ReasonInvalidArgs)
	}
	if err := validateArgs(tool.InputSchema, args); err != nil {
		return nil, editRefusal(proposals.ReasonInvalidArgs)
	}
	next, err := e.st.EditProposal(ctx, id, hash, args, e.now())
	if err != nil {
		var refusal *proposals.RefusalError
		if errors.As(err, &refusal) {
			e.audit.Log("proposal_refused", with(e.who, audit.Fields{Reason: id + " edit " + refusal.Reason}))
			return nil, editRefusal(refusal.Reason)
		}
		if errors.Is(err, store.ErrNoProposal) {
			return nil, unknownProposal()
		}
		return nil, &rpcError{Code: rpcInternal, Message: "cannot save the proposal"}
	}
	e.audit.Log("proposal_edited", with(e.who, audit.Fields{Reason: id + " revision " + strconv.Itoa(next.Revision)}))
	e.note()
	return &next, nil
}

// editRefusal is the wire error for a refused edit: invalid_args is a bad parameter (-32602), the
// rest are refusals by the proposal's state (-32001), as plan 5.2 lists them.
func editRefusal(reason string) *rpcError {
	code := rpcRefused
	if reason == proposals.ReasonInvalidArgs {
		code = rpcInvalidParams
	}
	return &rpcError{Code: code, Message: "proposal refused: " + reason, Data: map[string]string{"reason": reason}}
}

// recoverProposals runs once at start. An executing row means the gateway stopped during a call, so
// it becomes unknown and is never retried (C-7, T-69).
func (e *proposalExecutor) recoverProposals(ctx context.Context) error {
	n, err := e.st.RecoverProposals(ctx, e.now())
	if err != nil {
		return err
	}
	if n > 0 {
		e.audit.Log("proposals_recovered", audit.Fields{Reason: strconv.Itoa(n)})
	}
	return nil
}

// expireProposals moves pending proposals past their deadline to expired (NFR-20).
func (e *proposalExecutor) expireProposals(ctx context.Context) error {
	n, err := e.st.ExpireProposals(ctx, e.now())
	if err != nil {
		return err
	}
	if n > 0 {
		e.audit.Log("proposals_expired", audit.Fields{Reason: strconv.Itoa(n)})
		e.note()
	}
	return nil
}

// sweep expires pending proposals past their deadline, then removes the arguments and quoted text of
// those closed longer ago than retention (D-148). A zero retention removes nothing.
func (e *proposalExecutor) sweep(ctx context.Context, retention time.Duration) {
	if err := e.expireProposals(ctx); err != nil {
		e.audit.Log("store_error", audit.Fields{Reason: "proposals_expire"})
	}
	if retention > 0 {
		if _, err := e.st.DeleteProposalArguments(ctx, e.now().Add(-retention)); err != nil {
			e.audit.Log("store_error", audit.Fields{Reason: "proposals_cleanup"})
		}
	}
}

// startProposalSweep runs at Listen. The recovery and one sweep run before any request; the sweep
// then runs every minute until shutdown. Without a productivity block no row exists, so this does
// nothing in practice; a store error is audited and the gateway goes on.
func (s *Server) startProposalSweep() {
	e := &proposalExecutor{st: s.store, audit: s.audit, by: "sweep", now: time.Now, timeout: proposalCallTimeout, changed: s.noteChanged}
	var retention time.Duration
	if pc := s.cfg.Productivity; pc != nil {
		retention = time.Duration(pc.ProposalRetentionDays) * 24 * time.Hour
	}
	if err := e.recoverProposals(s.pushCtx); err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "proposals_recover"})
	}
	e.sweep(s.pushCtx, retention)
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-s.pushCtx.Done():
				return
			case <-t.C:
				e.sweep(s.pushCtx, retention)
			}
		}
	}()
}

// validateArgs checks arguments against a tool's input schema. It checks the keywords a tool's
// schema uses for its arguments: type, enum, properties, required, additionalProperties and items.
// Annotation keywords such as description are not checks. A schema this function cannot read, or a
// type name it does not know, refuses: the stricter answer. Errors name a path, never a value.
func validateArgs(schemaText string, args json.RawMessage) error {
	if schemaText == "" {
		return errors.New("the tool has no input schema")
	}
	schema, err := decodeValue(schemaText)
	if err != nil {
		return errors.New("the tool's input schema cannot be read")
	}
	value, err := decodeValue(string(args))
	if err != nil {
		return errors.New("arguments are not JSON")
	}
	if _, ok := value.(map[string]any); !ok {
		return errors.New("arguments must be a JSON object")
	}
	return checkSchema(schema, value, "")
}

// decodeValue reads exactly one JSON value, with numbers kept as their text.
func decodeValue(text string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, errors.New("more than one value")
	}
	return v, nil
}

// checkSchema validates value against one schema node. path is the location, for the error text.
func checkSchema(schema, value any, path string) error {
	node, ok := schema.(map[string]any)
	if !ok {
		if b, isBool := schema.(bool); isBool && b {
			return nil
		}
		return fmt.Errorf("the schema is malformed at %s", pathOrRoot(path))
	}
	if t, has := node["type"]; has {
		if err := checkType(t, value, path); err != nil {
			return err
		}
	}
	if enum, has := node["enum"]; has {
		list, ok := enum.([]any)
		if !ok || !anyEqual(list, value) {
			return fmt.Errorf("the value at %s is not one the schema allows", pathOrRoot(path))
		}
	}
	switch v := value.(type) {
	case map[string]any:
		return checkObject(node, v, path)
	case []any:
		items, has := node["items"]
		if !has {
			return nil
		}
		for i, el := range v {
			if err := checkSchema(items, el, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkObject applies properties, required and additionalProperties to an object value.
func checkObject(node, value map[string]any, path string) error {
	props := map[string]any{}
	if raw, has := node["properties"]; has {
		p, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("the schema is malformed at %s", pathOrRoot(path))
		}
		props = p
	}
	if raw, has := node["required"]; has {
		list, ok := raw.([]any)
		if !ok {
			return fmt.Errorf("the schema is malformed at %s", pathOrRoot(path))
		}
		for _, r := range list {
			name, ok := r.(string)
			if !ok {
				return fmt.Errorf("the schema is malformed at %s", pathOrRoot(path))
			}
			if _, present := value[name]; !present {
				return fmt.Errorf("the arguments at %s lack the required field %q", pathOrRoot(path), name)
			}
		}
	}
	for key, val := range value {
		if sub, known := props[key]; known {
			if err := checkSchema(sub, val, path+"/"+key); err != nil {
				return err
			}
			continue
		}
		switch ap := node["additionalProperties"]; ap {
		case nil, true:
		case false:
			return fmt.Errorf("the arguments at %s have the field %q, which the schema does not allow", pathOrRoot(path), key)
		default:
			if err := checkSchema(ap, val, path+"/"+key); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkType accepts one type name or a list of them. An unknown name is an error, not a pass.
func checkType(t any, value any, path string) error {
	names := []any{t}
	if list, ok := t.([]any); ok {
		names = list
	}
	for _, n := range names {
		name, ok := n.(string)
		if !ok {
			return fmt.Errorf("the schema is malformed at %s", pathOrRoot(path))
		}
		match, known := typeMatches(name, value)
		if !known {
			return fmt.Errorf("the schema names an unknown type at %s", pathOrRoot(path))
		}
		if match {
			return nil
		}
	}
	return fmt.Errorf("the value at %s has the wrong type", pathOrRoot(path))
}

// typeMatches reports whether value has a JSON type name, and whether the name is known.
func typeMatches(name string, value any) (match, known bool) {
	switch name {
	case "object":
		_, ok := value.(map[string]any)
		return ok, true
	case "array":
		_, ok := value.([]any)
		return ok, true
	case "string":
		_, ok := value.(string)
		return ok, true
	case "boolean":
		_, ok := value.(bool)
		return ok, true
	case "null":
		return value == nil, true
	case "number":
		_, ok := value.(json.Number)
		return ok, true
	case "integer":
		n, ok := value.(json.Number)
		if !ok {
			return false, true
		}
		f, err := n.Float64()
		return err == nil && !math.IsInf(f, 0) && math.Trunc(f) == f, true
	}
	return false, false
}

// anyEqual reports whether value equals one of the decoded enum entries. A number is compared by
// its text, so 1 and 1.0 differ.
func anyEqual(list []any, value any) bool {
	for _, item := range list {
		if reflect.DeepEqual(item, value) {
			return true
		}
	}
	return false
}

func pathOrRoot(path string) string {
	if path == "" {
		return "the root"
	}
	return path
}

// effectiveRule is the rule a call to the catalogue row gets with no routine narrowing. Checks that
// ask whether a tool may run use it, not the stored rule, so an irreversible tool is never Runs here
// (FR-83, D-160).
func effectiveRule(t store.Tool) string {
	return string(toolrules.Effective(toRulesTool(t), ""))
}
