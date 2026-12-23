package server

// Per-project auto-approve (D-124, amends D-009 for the projects that opt in).
//
// A project with auto_approve on has its session/request_permission answered by the gateway with
// an allow option, at once, with no phone involved. It is off by default and it is the owner's
// switch for one project (`_acpcode/projects/setAutoApprove`, full scope only). Nothing else here
// changes the approval queue: a project with the switch off, a request with no allow option, or any
// read error all fall through to the phones exactly as before.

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

// autoApproves reports whether a permission request in the session is answered automatically. The
// session's own setting wins when it is set (D-124 amended); when it is inherit (NULL), the
// project's switch decides. An empty session id uses the project's switch. Any read error means no:
// the request goes to the phones.
func (s *Server) autoApproves(ctx context.Context, projectID, sessionID string) bool {
	p, err := s.store.ProjectByID(ctx, projectID)
	if err != nil || p == nil || p.Kind == store.KindProductivity {
		return false // the workspace never auto-approves (D-142)
	}
	if sessionID != "" {
		v, err := s.store.SessionAutoApprove(ctx, sessionID)
		if err != nil {
			return false
		}
		if v != nil {
			return *v
		}
	}
	return p.AutoApprove
}

// tryAutoApprove answers the permission request itself when the project's switch is on and the
// request offers an allow option. It reports whether it did. The approval is recorded and closed
// like any other (answered_by "auto"), and subscribers get approval_answered, so the phone shows
// what happened. No push is sent: nobody has to act.
func (s *Server) tryAutoApprove(a *projectAgent, proc *agentProcess, agentID *jsonv.Value, sessionID string, params *jsonv.Value) bool {
	if !s.autoApproves(context.Background(), a.id, sessionID) {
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

// setAutoApprove answers `_acpcode/projects/setAutoApprove {projectId, enabled}`.
func (s *Server) setAutoApprove(ctx context.Context, who audit.Who, params *jsonv.Value) (any, *rpcError) {
	id, ok := params.Get("projectId").StringValue()
	if !ok || id == "" {
		return nil, invalidParams("projectId is required")
	}
	v := params.Get("enabled")
	if v == nil || v.Kind != jsonv.Bool {
		return nil, invalidParams("enabled must be true or false")
	}
	if ws, err := s.projectIsWorkspace(ctx, id); err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read projects"}
	} else if ws {
		s.audit.Log("workspace_refused", with(who, audit.Fields{Project: id, Reason: "auto_approve"}))
		return nil, refusedInWorkspace("auto-approve cannot be set in the productivity workspace")
	}
	p, err := s.store.SetAutoApprove(ctx, id, v.B)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot save the project"}
	}
	if p == nil {
		return nil, invalidParams("unknown project")
	}
	reason := "auto_approve_off"
	if v.B {
		reason = "auto_approve_on"
	}
	s.audit.Log("project_updated", with(who, audit.Fields{Project: id, Reason: reason}))
	return map[string]any{"project": toProjectJSON(*p)}, nil
}

// recordSessionAutoApprove stores the auto-approve a session was created with, once the agent has
// accepted the session (D-124 amended). The agent already has the session, so a store error is
// audited and does not fail it; the session then reads as inherit.
func (s *Server) recordSessionAutoApprove(sid string, on bool) {
	if err := s.store.SetSessionAutoApprove(context.Background(), sid, &on); err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "session_auto_approve"})
	}
}

// setSessionAutoApprove answers `_acpcode/sessions/setAutoApprove {sessionId, enabled}` (D-124
// amended). enabled is true (on), false (off) or null (inherit the project's switch). The result
// gives the stored tri-state and the effective value. Full scope only (scope.go).
func (s *Server) setSessionAutoApprove(ctx context.Context, who audit.Who, params *jsonv.Value) (any, *rpcError) {
	sid, ok := params.Get("sessionId").StringValue()
	if !ok || sid == "" {
		return nil, invalidParams("sessionId is required")
	}
	v := params.Get("enabled")
	if v == nil {
		// An absent key is refused: a client that drops it must not silently reset the owner's choice.
		return nil, invalidParams("enabled is required: true, false or null")
	}
	var val *bool
	switch {
	case v.IsNull():
		val = nil // inherit, sent as an explicit null
	case v.Kind == jsonv.Bool:
		b := v.B
		val = &b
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
	} else if ws {
		s.audit.Log("workspace_refused", with(who, audit.Fields{Project: pid, Reason: "auto_approve"}))
		return nil, refusedInWorkspace("auto-approve cannot be set in the productivity workspace")
	}
	if err := s.store.SetSessionAutoApprove(ctx, sid, val); err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot save the session"}
	}
	reason := "session_inherit"
	if val != nil {
		reason = "session_auto_approve_off"
		if *val {
			reason = "session_auto_approve_on"
		}
	}
	s.audit.Log("session_updated", with(who, audit.Fields{Project: pid, Reason: reason}))
	stored := any(nil)
	if val != nil {
		stored = *val
	}
	effective := s.autoApproves(ctx, pid, sid)
	return map[string]any{"sessionId": sid, "enabled": stored, "effective": effective}, nil
}
