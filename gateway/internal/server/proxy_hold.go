package server

// Held calls: an Asks tool call from a live workspace session waits for the owner (D-141, FR-56).
// The proxy asks through the gate; the gate opens an approval in the same queue the phones answer
// (approvals.go), and the call runs only when that approval is answered allow_once from a full-scope
// client. Every other end (reject, timeout, cancel, stop, agent exit, a revoked token) runs nothing.
// The push and the list show the tool's title only (D-149); the arguments live in the approval row
// and are never written to the audit log.

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/proxy"
	"acpcode/gateway/internal/push"
)

const (
	heldAllowOption  = "allow_once"
	heldRejectOption = "reject_once"
	// maxHeldSeconds caps the wait for a held call (probe 10.4 and the owner's plan: H = min(the
	// approval timeout, one hour)).
	maxHeldSeconds = 3600
	// ompMCPTimeoutMarginSeconds is added to H for the omp MCP client, so omp outlasts the hold
	// and does not give up on a call the owner is still deciding (probe 10.4: omp's default is 600 s).
	ompMCPTimeoutMarginSeconds = 120
)

// heldOptions are the only two options a held call offers. The gateway's own answer on timeout is
// reject_once, through rejectOutcome.
const heldOptions = `[{"optionId":"allow_once","kind":"allow_once","name":"Allow once"},` +
	`{"optionId":"reject_once","kind":"reject_once","name":"Reject"}]`

// heldRef is the session a proxy key belongs to, kept for the result hook after the key is gone.
type heldRef struct {
	sid     string
	project string
}

// heldGate is the proxy's Gate. It holds nothing itself: the approval queue does.
type heldGate struct{ w *workspaceMCP }

// Hold blocks until the owner answers the call, or ctx ends. It returns true only for an explicit
// allow_once answer (decideHeld).
func (g heldGate) Hold(ctx context.Context, c proxy.Call) bool {
	return g.w.hold(ctx, c)
}

// heldTimeout is H: the approval timeout, capped at one hour.
func heldTimeout(secs int64) time.Duration {
	return time.Duration(min(max(secs, 1), maxHeldSeconds)) * time.Second
}

// ompMCPTimeoutEnv is the environment entry that gives omp's MCP client a call timeout longer than
// the hold (probe 10.4). It is set for the workspace's agent process only.
func ompMCPTimeoutEnv(approvalSecs int64) string {
	ms := (int64(heldTimeout(approvalSecs)/time.Second) + ompMCPTimeoutMarginSeconds) * 1000
	return fmt.Sprintf("OMP_MCP_TIMEOUT_MS=%d", ms)
}

func (w *workspaceMCP) hold(ctx context.Context, c proxy.Call) bool {
	s := w.s
	w.mu.Lock()
	a := w.owners[c.SessionKey]
	var ref heldRef
	for sid, k := range w.keys {
		if k == c.SessionKey {
			ref.sid = sid
		}
	}
	if a != nil && ref.sid != "" {
		ref.project = a.id
		w.heldSession[c.SessionKey] = ref
	}
	w.mu.Unlock()
	if a == nil || ref.sid == "" {
		return false
	}
	a.mu.Lock()
	proc := a.proc
	a.mu.Unlock()
	if proc == nil {
		return false
	}

	args, err := jsonv.Parse(c.Args)
	if err != nil {
		return false // the bytes that would run must be readable, or nothing is asked
	}
	id := s.nextPermID()
	title := c.ServerName + ": " + c.Tool
	if c.Unreviewed {
		// A coding session's tool that nobody has reviewed: the owner is told so (D-168).
		title = "Not reviewed: " + title
	}
	meta := jsonv.Obj()
	tool := jsonv.Obj()
	tool.Set("server", jsonv.Str(c.ServerName))
	tool.Set("tool", jsonv.Str(c.Tool))
	tool.Set("repeat", &jsonv.Value{Kind: jsonv.Number, Num: strconv.Itoa(c.Repeat)})
	meta.Set("acpcode/tool", tool)
	toolCall := jsonv.Obj()
	toolCall.Set("toolCallId", jsonv.Str(id))
	toolCall.Set("title", jsonv.Str(title))
	toolCall.Set("kind", jsonv.Str("other"))
	toolCall.Set("status", jsonv.Str("pending"))
	toolCall.Set("rawInput", args)
	toolCall.Set("_meta", meta)
	options, err := jsonv.Parse([]byte(heldOptions))
	if err != nil {
		return false
	}

	decide := make(chan bool, 1)
	p := &permission{
		id: id, agent: a, proc: proc, session: ref.sid, toolCall: toolCall, options: options,
		since: time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), decide: decide,
		announced: make(chan struct{}),
	}
	if err := s.register(p, heldTimeout(s.cfg.Limits.ApprovalTimeoutSeconds)); err != nil {
		// With no row the id could be given out again after a restart, and an old answer would then
		// approve a new call. Ask nothing and run nothing.
		close(p.announced)
		s.takePermission(id, "cancel")
		return false
	}
	// A stop sets the agent to stopping before it cancels the open approvals, so reading the state
	// after the approval is registered misses no stop.
	a.mu.Lock()
	running := a.proc == proc && a.state == agentRunning
	a.mu.Unlock()
	s.audit.Log("held_open", a.fields(audit.Fields{Reason: "tool"}))
	a.announceHeld(p)
	if !running {
		if taken := s.takePermission(id, "stop"); taken != nil {
			s.resolve(taken, outcomeResponse(id, cancelled()), "stop")
		}
		return false
	}
	s.pushNotify(push.ApprovalNeeded, a.id, ref.sid, approvalSummary(toolCall))

	select {
	case ok := <-decide:
		return ok
	case <-ctx.Done():
	}
	// The agent gave up, the turn was cancelled, or the session ended. Close the approval as
	// cancelled, so a late yes gets "cancelled" and nothing runs. If another end took it first, its
	// answer is what counts; a value not yet sent is read as no.
	if taken := s.takePermission(id, "cancel"); taken != nil {
		s.resolve(taken, outcomeResponse(id, cancelled()), "cancel")
	}
	select {
	case ok := <-decide:
		return ok
	default:
		return false
	}
}

// announceHeld tells the phones about a held call as they are told about an agent's permission
// request: logged and sent to the session's subscribers, and sent plain to the other attached
// sockets. They answer it by the same id.
func (a *projectAgent) announceHeld(p *permission) {
	defer close(p.announced)
	params := jsonv.Obj()
	params.Set("sessionId", jsonv.Str(p.session))
	params.Set("toolCall", p.toolCall)
	params.Set("options", p.options)
	msg := jsonv.Obj()
	msg.Set("jsonrpc", jsonv.Str("2.0"))
	msg.Set("id", jsonv.Str(p.id))
	msg.Set("method", jsonv.Str("session/request_permission"))
	msg.Set("params", params)
	a.mu.Lock()
	list := make([]*client, 0, len(a.sessions[p.session]))
	for c := range a.sessions[p.session] {
		list = append(list, c)
	}
	a.mu.Unlock()
	a.s.emit(a.id, p.session, "permission_request", msg.Marshal(), list)
}

// closedHeldRequest reports whether a logged permission request is a held call that can no longer
// be answered. A replay leaves it out: after a gateway restart no approval_answered follows it, so
// it would be shown as open.
func (s *Server) closedHeldRequest(message []byte) bool {
	msg, err := jsonv.Parse(message)
	if err != nil {
		return false
	}
	if msg.Get("params").Get("toolCall").Get("_meta").Get("acpcode/tool") == nil {
		return false
	}
	id, _ := msg.Get("id").StringValue()
	s.permMu.Lock()
	defer s.permMu.Unlock()
	return s.perms[id] == nil
}

// heldResult records a held call the owner approved that did not run as approved, or whose reply
// the agent never read. The event names the tool and the outcome only, never the arguments.
func (w *workspaceMCP) heldResult(c proxy.Call, o proxy.Outcome) {
	if o != proxy.OutcomeNotRun && o != proxy.OutcomeReplyLost {
		return
	}
	w.mu.Lock()
	ref, ok := w.heldSession[c.SessionKey]
	w.mu.Unlock()
	if !ok {
		return
	}
	s := w.s
	s.audit.Log("held_outcome", audit.Fields{Project: ref.project, Reason: string(o)})
	fields := map[string]*jsonv.Value{"tool": jsonv.Str(c.ListedName), "outcome": jsonv.Str(string(o))}
	s.emit(ref.project, ref.sid, "tool_outcome",
		gatewayNotification("_acpcode/tool_outcome", ref.sid, fields, "tool", "outcome"), nil)
}
