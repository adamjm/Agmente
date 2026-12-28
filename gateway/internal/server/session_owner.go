package server

// An agent speaks only for its own sessions (D-183). Every message from an agent names its session
// itself, and the agent is untrusted output, so the name alone is not proof. Without this check one
// project's agent could write into another project's transcript, put a form or an approval under it,
// rename it, or borrow its "act without asking" (D-179).
//
// A session is an agent's own when the gateway would send that session's requests to this agent: it
// is recorded for the agent's project and runner (D-125). onLine asks once, before anything else
// reads the message.

import (
	"context"
	"strings"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/jsonv"
)

// owns reports whether the agent may speak for the session. A session no one has recorded is allowed:
// an agent may announce a session's commands before it answers session/new, and there is no owner to
// protect yet. A read error means no.
func (a *projectAgent) owns(sid string) bool {
	a.mu.Lock()
	open := a.live[sid] != nil || a.reloads[sid] != nil // only a session that passed this check gets here
	a.mu.Unlock()
	if open {
		return true
	}
	ctx := context.Background()
	project, err := a.s.store.SessionProject(ctx, sid)
	if err != nil {
		return false
	}
	if project == "" {
		return true
	}
	if project != a.id {
		return false
	}
	runner, err := a.s.store.SessionRunner(ctx, sid)
	return err == nil && a.s.agentKey(a.id, runner) == a.key
}

// admit checks who an agent's request or notification speaks for. It returns false when the message
// was dealt with here. A permission request for a session of another agent keeps its approval but
// loses the session: the owner is asked, and sees the project that really asks.
func (a *projectAgent) admit(proc *agentProcess, msg *jsonv.Value, method string, id *jsonv.Value, own bool) bool {
	if id.IsNull() && strings.HasPrefix(method, "_acpcode/") {
		// The gateway's own notifications (state, events, turns) are the gateway's to send.
		a.s.audit.Log("dropped", a.fields(audit.Fields{Dir: "out", Reason: "gateway_method"}))
		return false
	}
	if own {
		return true
	}
	a.s.audit.Log("foreign_session", a.fields(audit.Fields{Dir: "out", Method: method}))
	switch {
	case method == "session/request_permission":
		msg.Get("params").Set("sessionId", jsonv.Str(""))
		return true
	case !id.IsNull():
		_, _ = a.write(proc, append(rpcErrorResponse(id, invalidParams("unknown session")), '\n'))
	}
	return false
}

// takeNewSession records the session an agent answered a session/new with. It refuses an id that
// belongs to another agent: nothing of that session changes, and the phone is not sent into it.
func (a *projectAgent) takeNewSession(sid string, p *pendingRequest) *rpcError {
	inUse := &rpcError{Code: rpcAgentUnavailable, Message: "the agent answered with a session that is not its own"}
	if !a.owns(sid) {
		a.s.audit.Log("foreign_session", a.fields(audit.Fields{Dir: "out", Method: "session/new"}))
		return inUse
	}
	if p.draft != nil {
		a.s.draftBound(sid, p.draft) // a routine draft's session is hidden before it is recorded (routine_draft.go)
	}
	if !a.recordSession(sid, p.c) { // another agent took the id since the check
		if p.draft != nil {
			a.s.draftUnbound(sid, p.draft)
		}
		return inUse
	}
	return nil
}
