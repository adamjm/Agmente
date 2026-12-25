package server

// The deleting mark (phase 23 follow-up): a session that is being deleted cannot be started again
// while the delete runs.
//
// claimDelete sets the mark for one session. Admission (a prompt, a load, a resume, a subscribe or a
// reopen) checks the mark while it holds the lock that guards its registration (a.mu for an agent's
// turns and loads, evMu for subscribers) and refuses the request as an unknown session, so it leaves
// no row and no event. deleteBusy checks what is open, and it runs after the mark is set. So either
// the check sees the registration, or the registration sees the mark:
//   - the mark is set before the check takes any lock, so an admission that registers after the check
//     reads the mark;
//   - an admission that registered before the check is seen by it.
// The mark has its own leaf lock (delMu), so it can be read under any of the others. There is no
// lock across projects: a slow agent of one project does not hold up a request or a delete of another.
//
// The retention sweep (event_retention.go) and _acpcode/sessions/delete use it. Each claims the mark
// and releases it on every path, so a failed delete does not leave a session refused.

import (
	"context"
)

// unknownSessionError is the refusal of a session that is being deleted, or that does not exist.
func unknownSessionError() *rpcError {
	return &rpcError{Code: rpcInvalidParams, Message: "unknown session", Data: map[string]string{"reason": "unknown_session"}}
}

// claimDelete sets the mark for a session. It reports false when a delete of the session is already
// running, and then the caller does nothing.
func (s *Server) claimDelete(sid string) bool {
	s.delMu.Lock()
	defer s.delMu.Unlock()
	if s.deleting[sid] {
		return false
	}
	if s.deleting == nil {
		s.deleting = map[string]bool{}
	}
	s.deleting[sid] = true
	return true
}

// releaseDelete clears the mark. Every claim is released, on every path.
func (s *Server) releaseDelete(sid string) {
	s.delMu.Lock()
	defer s.delMu.Unlock()
	delete(s.deleting, sid)
}

// isDeleting reports whether a session carries the mark.
func (s *Server) isDeleting(sid string) bool {
	s.delMu.Lock()
	defer s.delMu.Unlock()
	return s.deleting[sid]
}

// refusesDeleting is the admission check of forward, made under a.mu: true when the session of this
// request carries the mark. An empty key (a new session) is never refused. The gateway's own
// session/delete is let through by the caller (forward), because the delete sends it.
func (a *projectAgent) refusesDeleting(key string) bool {
	return key != "" && a.s.isDeleting(key)
}

// deleteBusy reports whether the session has work that a delete must not cut off: a turn, a load, an
// approval or an elicitation open. With sweep, a subscriber and a pending proposal count too: the
// retention sweep keeps what anyone is using. Only the agents of the session's own project are
// locked, so another project's slow agent does not delay the check. It must run after claimDelete.
func (s *Server) deleteBusy(ctx context.Context, sid, pid string, sweep bool) (bool, error) {
	s.mu.Lock()
	var agents []*projectAgent
	for _, a := range s.agents {
		if a.id == pid {
			agents = append(agents, a)
		}
	}
	s.mu.Unlock()
	for _, a := range agents {
		a.mu.Lock()
		busy := a.reloads[sid] != nil
		for _, p := range a.pending {
			if p.turn == sid {
				busy = true
			}
		}
		a.mu.Unlock()
		if busy {
			return true, nil
		}
	}
	s.permMu.Lock()
	busy := false
	for _, p := range s.perms {
		if p.session == sid {
			busy = true
		}
	}
	for _, e := range s.elics {
		if e.closedBy == "" && e.session == sid {
			busy = true
		}
	}
	s.permMu.Unlock()
	if busy {
		return true, nil
	}
	if !sweep {
		return false, nil
	}
	s.evMu.Lock()
	subscribed := len(s.subs[sid]) > 0
	s.evMu.Unlock()
	if subscribed {
		return true, nil
	}
	open, err := s.store.SessionHasOpenProposal(ctx, sid)
	if err != nil {
		return false, err
	}
	return open, nil
}
