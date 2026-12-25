package server

// Stored proposals on the wire (plan 5.2, D-141, FR-57). The owner lists, reads, approves, discards
// and edits the Asks calls that routine runs stored. Approval runs the call once, in executor.go.
// These methods send nothing to the agent. They exist only when the productivity block is present,
// and only the full token scope may call them (D-142).

import (
	"context"
	"encoding/json"
	"regexp"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/proposals"
	"acpcode/gateway/internal/store"
)

// reasonUnknownProposal is the data.reason of a proposal id the gateway does not hold.
const reasonUnknownProposal = "unknown_proposal"

// maxProposalID is the longest id a method accepts. Ids the gateway makes are 16 hex digits.
const maxProposalID = 64

var argsHashText = regexp.MustCompile(`^[0-9a-f]{64}$`)

// serveProposals answers the five proposal methods. handled is false for any other method, and for
// every one of them when the productivity block is absent, so they are method-not-found (D-138).
func (s *Server) serveProposals(ctx context.Context, who audit.Who, method string, params *jsonv.Value) (any, *rpcError, bool) {
	if s.cfg.Productivity == nil {
		return nil, nil, false
	}
	switch method {
	case "_acpcode/proposals/list", "_acpcode/proposals/get", "_acpcode/proposals/approve",
		"_acpcode/proposals/discard", "_acpcode/proposals/edit":
	default:
		return nil, nil, false
	}
	if who.Scope != config.ScopeFull {
		return nil, forbidden(method), true
	}
	ex := s.proposalExecutor(who)
	var (
		result any
		rerr   *rpcError
	)
	switch method {
	case "_acpcode/proposals/list":
		result, rerr = s.listProposals(ctx, params)
	case "_acpcode/proposals/get":
		result, rerr = s.getProposal(ctx, params)
	case "_acpcode/proposals/approve":
		result, rerr = s.approveProposals(ctx, ex, params)
	case "_acpcode/proposals/discard":
		result, rerr = s.discardProposals(ctx, ex, params)
	case "_acpcode/proposals/edit":
		result, rerr = s.editProposal(ctx, ex, params)
	}
	return result, rerr, true
}

// proposalSummary is a row without its arguments: what the list and the detail both show.
type proposalSummary struct {
	ID         string `json:"id"`
	State      string `json:"state"`
	RunID      string `json:"runId"`
	RoutineID  string `json:"routineId"`
	SessionID  string `json:"sessionId"`
	ServerID   string `json:"serverId"`
	Tool       string `json:"tool"`
	Revision   int    `json:"revision"`
	ArgsHash   string `json:"argsHash"`
	Summary    string `json:"summary"`
	Rehearsal  bool   `json:"rehearsal"`
	Created    string `json:"created"`
	Expires    string `json:"expires"`
	DecidedAt  string `json:"decidedAt,omitempty"`
	ExecutedAt string `json:"executedAt,omitempty"`
	ResultCode string `json:"resultCode,omitempty"`
	// Tentative is the item the proposal would create or change, as the gateway stored it when the
	// run's note named it (a JSON object: serverId, kind, itemId). Absent when there is none.
	Tentative json.RawMessage `json:"tentative,omitempty"`
}

// proposalDetail adds the arguments and the quoted source. Args is null once the cleanup (D-148)
// has removed them.
type proposalDetail struct {
	proposalSummary
	Args   json.RawMessage `json:"args"`
	Source json.RawMessage `json:"source,omitempty"`
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// noteAttribution goes before a proposal's summary on the wire. Only a run's note sets a summary, so
// it is model text, and the app shows it where it would otherwise show the arguments.
const noteAttribution = "Assistant's note: "

func attributed(summary string) string {
	if summary == "" {
		return ""
	}
	return noteAttribution + summary
}

func summarize(p store.StoredProposal) proposalSummary {
	return proposalSummary{
		ID: p.ID, State: string(p.State), RunID: p.RunID, RoutineID: p.RoutineID, SessionID: p.SessionID,
		ServerID: p.ServerID, Tool: p.Tool, Revision: p.Revision, ArgsHash: p.ArgsHash, Summary: attributed(p.Summary),
		Rehearsal: p.Rehearsal, Created: formatTime(p.Created), Expires: formatTime(p.Expires),
		DecidedAt: formatTime(p.DecidedAt), ExecutedAt: formatTime(p.ExecutedAt), ResultCode: p.ResultCode,
		Tentative: storedTentative(p.Tentative),
	}
}

// storedTentative returns the stored tentative reference when it is a JSON object, else nil.
func storedTentative(raw string) json.RawMessage {
	if raw == "" || !json.Valid([]byte(raw)) || raw[0] != '{' {
		return nil
	}
	return json.RawMessage(raw)
}

func detail(p store.StoredProposal) proposalDetail {
	d := proposalDetail{proposalSummary: summarize(p), Args: p.Args}
	if p.SourceRef != "" && json.Valid([]byte(p.SourceRef)) {
		d.Source = json.RawMessage(p.SourceRef)
	}
	return d
}

// optionalString reads an optional string parameter. Absent or null is "".
func optionalString(params *jsonv.Value, name string) (string, *rpcError) {
	v := params.Get(name)
	if v.IsNull() {
		return "", nil
	}
	s, ok := v.StringValue()
	if !ok {
		return "", invalidParams("%s must be a string", name)
	}
	return s, nil
}

// requiredID reads the id of one proposal and checks its size.
func requiredID(params *jsonv.Value) (string, *rpcError) {
	id, ok := params.Get("id").StringValue()
	if !ok || id == "" || len(id) > maxProposalID {
		return "", invalidParams("id must be a proposal id")
	}
	return id, nil
}

// unknownProposal is the refusal for an id the gateway does not hold.
func unknownProposal() *rpcError {
	return &rpcError{Code: rpcInvalidParams, Message: "unknown proposal", Data: map[string]string{"reason": reasonUnknownProposal}}
}

func (s *Server) listProposals(ctx context.Context, params *jsonv.Value) (any, *rpcError) {
	state, rerr := optionalString(params, "state")
	if rerr != nil {
		return nil, rerr
	}
	if state != "" {
		if _, err := proposals.ParseState(state); err != nil {
			return nil, invalidParams("state is not a proposal state")
		}
	}
	routine, rerr := optionalString(params, "routineId")
	if rerr != nil {
		return nil, rerr
	}
	list, err := s.store.ListProposals(ctx, state, "")
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read proposals"}
	}
	out := make([]proposalSummary, 0, len(list))
	for _, p := range list {
		if routine != "" && p.RoutineID != routine {
			continue
		}
		out = append(out, summarize(p))
	}
	return map[string]any{"proposals": out}, nil
}

func (s *Server) getProposal(ctx context.Context, params *jsonv.Value) (any, *rpcError) {
	id, rerr := requiredID(params)
	if rerr != nil {
		return nil, rerr
	}
	p, err := s.store.GetProposal(ctx, id)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read proposals"}
	}
	if p == nil {
		return nil, unknownProposal()
	}
	return map[string]any{"proposal": detail(*p)}, nil
}

// approveItem is one entry of an approve call: the proposal and the hash the owner was shown.
type approveItem struct {
	id   string
	hash string
}

// parseApproveItems reads 1 to 20 entries of {id, argsHash}. An entry with any other key, a repeated
// id, or a malformed value refuses the whole call before anything runs.
func parseApproveItems(params *jsonv.Value) ([]approveItem, *rpcError) {
	list := params.Get("items")
	if list.IsNull() || list.Kind != jsonv.Array {
		return nil, invalidParams("items must be an array")
	}
	if err := proposals.CheckBatchSize(len(list.Arr)); err != nil {
		return nil, invalidParams("items holds 1 to %d entries", proposals.MaxApproveItems)
	}
	seen := map[string]bool{}
	out := make([]approveItem, 0, len(list.Arr))
	for _, el := range list.Arr {
		if el.IsNull() || el.Kind != jsonv.Object {
			return nil, invalidParams("each item must be an object")
		}
		for _, key := range el.Keys {
			if key != "id" && key != "argsHash" {
				return nil, invalidParams("an item takes id and argsHash only")
			}
		}
		id, ok := el.Get("id").StringValue()
		if !ok || id == "" || len(id) > maxProposalID {
			return nil, invalidParams("each item needs a proposal id")
		}
		hash, ok := el.Get("argsHash").StringValue()
		if !ok || !argsHashText.MatchString(hash) {
			return nil, invalidParams("each item needs the argsHash shown for it")
		}
		if seen[id] {
			return nil, invalidParams("an id is listed twice")
		}
		seen[id] = true
		out = append(out, approveItem{id: id, hash: hash})
	}
	return out, nil
}

func (s *Server) approveProposals(ctx context.Context, ex *proposalExecutor, params *jsonv.Value) (any, *rpcError) {
	items, rerr := parseApproveItems(params)
	if rerr != nil {
		return nil, rerr
	}
	// Every id is checked before any call runs, so an unknown one refuses the whole batch.
	for _, it := range items {
		p, err := s.store.GetProposal(ctx, it.id)
		if err != nil {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot read proposals"}
		}
		if p == nil {
			return nil, unknownProposal()
		}
	}
	return map[string]any{"results": ex.approve(ctx, items)}, nil
}

func (s *Server) discardProposals(ctx context.Context, ex *proposalExecutor, params *jsonv.Value) (any, *rpcError) {
	list := params.Get("ids")
	if list.IsNull() || list.Kind != jsonv.Array || proposals.CheckBatchSize(len(list.Arr)) != nil {
		return nil, invalidParams("ids must be an array of 1 to %d proposal ids", proposals.MaxApproveItems)
	}
	ids := make([]string, 0, len(list.Arr))
	seen := map[string]bool{}
	for _, el := range list.Arr {
		id, ok := el.StringValue()
		if !ok || id == "" || len(id) > maxProposalID {
			return nil, invalidParams("each id must be a proposal id")
		}
		if seen[id] {
			return nil, invalidParams("an id is listed twice")
		}
		seen[id] = true
		p, err := s.store.GetProposal(ctx, id)
		if err != nil {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot read proposals"}
		}
		if p == nil {
			return nil, unknownProposal()
		}
		ids = append(ids, id)
	}
	return map[string]any{"results": ex.discard(ctx, ids)}, nil
}

func (s *Server) editProposal(ctx context.Context, ex *proposalExecutor, params *jsonv.Value) (any, *rpcError) {
	id, rerr := requiredID(params)
	if rerr != nil {
		return nil, rerr
	}
	hash, ok := params.Get("argsHash").StringValue()
	if !ok || !argsHashText.MatchString(hash) {
		return nil, invalidParams("argsHash must be the hash shown for the proposal")
	}
	args := params.Get("args")
	if args.IsNull() || args.Kind != jsonv.Object {
		return nil, invalidParams("args must be an object")
	}
	p, rerr := ex.edit(ctx, id, hash, args.Marshal())
	if rerr != nil {
		return nil, rerr
	}
	return map[string]any{"proposal": detail(*p)}, nil
}
