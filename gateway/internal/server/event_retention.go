package server

// The event retention sweep (docs/design/goals-build-plan.md, phase 23, FR-93; T-121). When
// limits.eventRetentionDays is set (0 is off, the default; 7 to 3650), a session whose last use is
// older than that is removed, with its events, through the same store path as _acpcode/sessions/delete.
//
// A session is kept while anything in it is open: a turn, an approval, an elicitation, a load, a
// subscriber or a pending proposal. The productivity workspace's sessions keep their own rule
// (routine runs, D-148), so they are left alone here. The sweep runs at most once a day and never
// starts an agent.

import (
	"context"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/store"
)

const eventRetentionInterval = 24 * time.Hour

// eventRetentionDue reports whether the daily sweep should run at now, and records that it did when
// it is due. The sweep runs from the retention goroutine only, so no lock is needed.
func (s *Server) eventRetentionDue(now time.Time) bool {
	if s.cfg.Limits.EventRetentionDays <= 0 {
		return false
	}
	if !s.lastEventSweep.IsZero() && now.Sub(s.lastEventSweep) < eventRetentionInterval {
		return false
	}
	s.lastEventSweep = now
	return true
}

// eventRetentionSweep removes the expired sessions and returns how many it removed. Each candidate is
// checked and deleted under its delete mark (expireIfIdle), so a prompt, a load or a subscribe admitted
// for the session is either before the check (and kept) or after the delete (and finds no session); it
// cannot slip in between.
func (s *Server) eventRetentionSweep(ctx context.Context, now time.Time) (int, error) {
	days := s.cfg.Limits.EventRetentionDays
	cutoff := now.Add(-time.Duration(days) * 24 * time.Hour)
	acts, err := s.store.SessionActivities(ctx)
	if err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "retention_events"})
		return 0, err
	}
	removed := 0
	for _, a := range acts {
		if a.Kind == "productivity" || !olderThanCutoff(a.Activity, cutoff) {
			continue
		}
		ok, err := s.expireIfIdle(ctx, a)
		if err != nil {
			return removed, err
		}
		if ok {
			removed++
		}
	}
	return removed, nil
}

// expireIfIdle deletes one session if nothing in it is open. It claims the deleting mark first, so
// a request for the session admitted during the check is refused (delete_mark.go), and it releases
// the mark on every path. It reports whether the session was deleted.
func (s *Server) expireIfIdle(ctx context.Context, a store.SessionActivity) (bool, error) {
	if !s.claimDelete(a.SessionID) {
		return false, nil // a delete of it is already running
	}
	defer s.releaseDelete(a.SessionID)
	busy, err := s.deleteBusy(ctx, a.SessionID, a.ProjectID, true)
	if err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "retention_events"})
		return false, err
	}
	if busy {
		return false, nil
	}
	if err := s.store.DeleteSession(ctx, a.SessionID); err != nil {
		s.audit.Log("store_error", audit.Fields{Project: a.ProjectID, Reason: "retention_events"})
		return false, err
	}
	if s.wsMCP != nil {
		s.wsMCP.revoke(a.SessionID) // a removed session's proxy token is refused (FR-54)
	}
	s.audit.Log("session_expired", audit.Fields{Project: a.ProjectID})
	return true, nil
}

// olderThanCutoff is true for a time before cutoff. An empty or unreadable time is not older: a
// session whose age is unknown is kept.
func olderThanCutoff(stored string, cutoff time.Time) bool {
	t, err := time.Parse(time.RFC3339Nano, stored)
	return err == nil && !t.IsZero() && t.Before(cutoff)
}
