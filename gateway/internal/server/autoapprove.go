package server

// Acting without asking (D-124, amended by D-179 of the simplification). A session with its own
// setting on has its session/request_permission answered by the gateway with an allow option, at
// once, with no phone involved. The setting is per session and off for every session: the
// project-wide switch is gone (`_acpcode/projects/setAutoApprove` is method not found), and an
// upgrade cleared every stored value (schema 26). Only the owner's full-scope token may turn a
// session on or off (`_acpcode/sessions/setAutoApprove`). Nothing else here changes the approval
// queue: a session that asks, a request with no allow option, or any read error all fall through to
// the phones exactly as before.

import (
	"context"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/store"
)

// autoApprovedBy is the answeredBy value the store and the phones see for an automatic answer.
const autoApprovedBy = "auto"

// allowOutcome is the mirror of rejectOutcome: the first allow_once option, else the first
// allow_always option. It returns nil when the request offers neither, so the caller asks the phone.
// allow_once is preferred so one switch never grants a standing permission inside the agent.
func allowOutcome(options *jsonv.Value) *jsonv.Value {
	if options == nil || options.Kind != jsonv.Array {
		return nil
	}
	for _, want := range []string{"allow_once", "allow_always"} {
		for _, o := range options.Arr {
			kind, _ := o.Get("kind").StringValue()
			id, ok := o.Get("optionId").StringValue()
			if kind == want && ok && id != "" {
				return selected(id)
			}
		}
	}
	return nil
}

// inTurn reports whether the session is open in this agent with a turn running here. The agent names
// the session in its permission request and is not trusted to name the right one: an idle session,
// or one another agent holds, must not lend its setting to this request (D-179).
func (a *projectAgent) inTurn(sid string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.live[sid] != nil && a.turnPendingLocked(sid)
}

// autoApproves reports whether a permission request in the session is answered automatically: only
// when the session is one of this project's and its own setting is on. The workspace never acts
// without asking (D-142), and an empty session id, a read error or an unknown project all mean the
// phone is asked.
func (s *Server) autoApproves(ctx context.Context, projectID, sessionID string) bool {
	if sessionID == "" {
		return false
	}
	p, err := s.store.ProjectByID(ctx, projectID)
	if err != nil || p == nil || p.Kind == store.KindProductivity {
		return false
	}
	if owner, err := s.store.SessionProject(ctx, sessionID); err != nil || owner != projectID {
		return false
	}
	on, err := s.store.SessionAutoApprove(ctx, sessionID)
	return err == nil && on
}

// tryAutoApprove answers the permission request itself when the session acts without asking and the
// request offers an allow option. It reports whether it did. The approval is recorded and closed
// like any other (answered_by "auto"), and subscribers get approval_answered, so the phone shows
// what happened. No push is sent: nobody has to act.
func (s *Server) tryAutoApprove(a *projectAgent, proc *agentProcess, agentID *jsonv.Value, sessionID string, params *jsonv.Value) bool {
	if !a.inTurn(sessionID) || !s.autoApproves(context.Background(), a.id, sessionID) {
		return false
	}
	outcome := allowOutcome(params.Get("options"))
	if outcome == nil {
		return false
	}
	p := s.openPermission(a, proc, agentID, sessionID, params)
	if p = s.takePermission(p.id, autoApprovedBy); p == nil {
		return true // closed by an exit or a cancel in the meantime; nothing is left to answer
	}
	s.audit.Log("approval_auto", a.fields(audit.Fields{Reason: autoApprovedBy}))
	s.resolve(p, outcomeResponse(p.id, outcome), autoApprovedBy)
	return true
}

// recordSessionAutoApprove stores the setting a session was created with, once the agent has
// accepted the session. It is written for off too: an agent that answers with an id already in use
// must not hand the new session the old one's "on". The agent already has the session, so a store
// error is audited and does not fail it.
func (s *Server) recordSessionAutoApprove(sid string, on bool) {
	if err := s.store.SetSessionAutoApprove(context.Background(), sid, on); err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "session_auto_approve"})
	}
}

// setSessionAutoApprove answers `_acpcode/sessions/setAutoApprove {sessionId, enabled}`. enabled is
// true (act without asking) or false; null means false, so a client that sends null asks the phone.
// An absent key is refused, so a client that drops it cannot change the owner's choice by accident.
// The result gives the setting as stored; `effective` repeats it, because an app from before D-179
// refuses an answer without it and would report a failure for a change that was made. A workspace
// session is always off, so only turning it on is refused. Full scope only (scope.go).
func (s *Server) setSessionAutoApprove(ctx context.Context, who audit.Who, params *jsonv.Value) (any, *rpcError) {
	sid, ok := params.Get("sessionId").StringValue()
	if !ok || sid == "" {
		return nil, invalidParams("sessionId is required")
	}
	v := params.Get("enabled")
	if v == nil {
		return nil, invalidParams("enabled is required: true, false or null")
	}
	var on bool
	switch {
	case v.IsNull():
		on = false // null asks the phone, as false does
	case v.Kind == jsonv.Bool:
		on = v.B
	default:
		return nil, invalidParams("enabled must be true, false or null")
	}
	pid, err := s.store.SessionProject(ctx, sid)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read sessions"}
	}
	if pid == "" {
		return nil, &rpcError{Code: rpcInvalidParams, Message: "unknown session", Data: map[string]string{"reason": "unknown_session"}}
	}
	if ws, err := s.projectIsWorkspace(ctx, pid); err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read projects"}
	} else if ws && on {
		s.audit.Log("workspace_refused", with(who, audit.Fields{Project: pid, Reason: "auto_approve"}))
		return nil, refusedInWorkspace("auto-approve cannot be set in the productivity workspace")
	}
	if err := s.store.SetSessionAutoApprove(ctx, sid, on); err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot save the session"}
	}
	reason := "session_auto_approve_off"
	if on {
		reason = "session_auto_approve_on"
	}
	s.audit.Log("session_updated", with(who, audit.Fields{Project: pid, Reason: reason}))
	return map[string]any{"sessionId": sid, "enabled": on, "effective": on}, nil
}
