package server

// The retention sweep (plan 15.5, NFR-20, D-148, T-81). It removes:
//   - the sessions of routine runs and rehearsals that ended, and were last used, more than
//     runSessionRetention ago and are not in use, with their events, read markers, snapshots, usage
//     and MCP rows (ExpireRunSession);
//   - the cached items of a productivity server that no longer has a mapping (its removal).
//
// Proposal arguments are cleared by the proposal sweep in executor.go (proposalExecutor.sweep), which
// already runs every minute with the configured proposalRetentionDays and never touches a pending or
// executing row. The routine run record (counts, times, state) is kept; its session goes and it no
// longer names it.

import (
	"context"
	"fmt"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/mapping"
)

const (
	// runSessionRetention is how long a finished routine run keeps its session (D-148).
	runSessionRetention = 30 * 24 * time.Hour
	// retentionInterval is how often the sweep runs after start. Ages are compared in wall time, so
	// time the Mac slept counts.
	retentionInterval = 10 * time.Minute
)

// retentionSweep runs one pass. A store error is audited and returned; a mapping that cannot be
// read keeps its items, so a damaged file never deletes cached data.
func (s *Server) retentionSweep(ctx context.Context, now time.Time) error {
	if s.eventRetentionDue(now) {
		if _, err := s.eventRetentionSweep(ctx, now); err != nil {
			return err
		}
	}
	if _, err := s.store.PruneOwnTasks(ctx, actStamp(now.Add(-ownTaskKeep))); err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "retention_tasks"})
		return err
	}
	cutoff := now.Add(-runSessionRetention)
	sids, err := s.store.RunSessionsEndedBefore(ctx, cutoff)
	if err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "retention_runs"})
		return err
	}
	deleted := 0
	inUse := s.sessionsInUse()
	for _, sid := range sids {
		if inUse[sid] {
			continue // a later pass takes it
		}
		ok, err := s.store.ExpireRunSession(ctx, sid, cutoff)
		if err != nil {
			s.audit.Log("store_error", audit.Fields{Reason: "retention_session"})
			return err
		}
		if !ok {
			continue
		}
		if s.wsMCP != nil {
			s.wsMCP.revoke(sid) // a deleted session's proxy token is refused (FR-54)
		}
		deleted++
	}

	// The notes of runs that ended before the cutoff go with them (run_notes.go, D-148).
	if _, err := s.store.DeleteRunNotesOfRunsEndedBefore(ctx, cutoff); err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "retention_notes"})
		return err
	}

	servers, err := s.store.ItemServerIDs(ctx)
	if err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "retention_items"})
		return err
	}
	dir := mapping.Dir(s.cfg.StateDir)
	removedServers := 0
	for _, id := range servers {
		_, ok, err := mapping.Load(dir, id)
		if err != nil || ok {
			continue
		}
		if _, err := s.store.DeleteServerItems(ctx, id); err != nil {
			s.audit.Log("store_error", audit.Fields{Reason: "retention_items"})
			return err
		}
		removedServers++
	}
	if deleted > 0 || removedServers > 0 {
		s.audit.Log("retention_sweep", audit.Fields{Reason: fmt.Sprintf("run_sessions=%d item_servers=%d", deleted, removedServers)})
	}
	return nil
}

// sessionsInUse returns the sessions that must not be deleted now, whatever their age: a turn, a
// request, an approval or an elicitation is open, a load is under way, the agent has the session
// open, or a socket subscribes to it.
func (s *Server) sessionsInUse() map[string]bool {
	running, awaiting := s.liveStatus()
	out := map[string]bool{}
	for _, set := range []map[string]bool{running, awaiting} {
		for sid := range set {
			out[sid] = true
		}
	}
	s.mu.Lock()
	agents := make([]*projectAgent, 0, len(s.agents))
	for _, a := range s.agents {
		agents = append(agents, a)
	}
	s.mu.Unlock()
	for _, a := range agents {
		a.mu.Lock()
		for sid := range a.live {
			out[sid] = true
		}
		for sid := range a.reloads {
			out[sid] = true
		}
		for _, p := range a.pending {
			out[p.sid] = true
			out[p.session] = true
		}
		a.mu.Unlock()
	}
	s.permMu.Lock()
	for _, e := range s.elics {
		if e.closedBy == "" {
			out[e.session] = true
		}
	}
	s.permMu.Unlock()
	s.evMu.Lock()
	for sid, set := range s.subs {
		if len(set) > 0 {
			out[sid] = true
		}
	}
	s.evMu.Unlock()
	return out
}

// startRetention runs the sweep once at start, then every retentionInterval until shutdown.
func (s *Server) startRetention() {
	if err := s.retentionSweep(s.pushCtx, time.Now()); err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "retention_start"})
	}
	go func() {
		t := time.NewTicker(retentionInterval)
		defer t.Stop()
		for {
			select {
			case <-s.pushCtx.Done():
				return
			case now := <-t.C:
				if err := s.retentionSweep(s.pushCtx, now); err != nil {
					s.audit.Log("store_error", audit.Fields{Reason: "retention_tick"})
				}
			}
		}
	}()
}
