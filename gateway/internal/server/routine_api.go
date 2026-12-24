package server

// The contract between the routine files: proxy_queue.go stores what a run may not do, scheduler.go
// starts and ends runs, proposals.go and executor.go answer the owner, routines.go and rules.go
// serve the app. Change it only with the files that use it.

import (
	"context"
	"sync"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/jsonv"
)

// runContext is what one routine run or rehearsal is, as the proxy's queue needs it.
type runContext struct {
	RunID       string
	RoutineID   string
	SessionID   string // empty until the agent has answered session/new
	Rehearsal   bool
	Narrow      map[string]string // "<serverId>/<tool>" to asks or off
	ExpiryHours int               // how long a stored action waits for the owner
	MaxActions  int               // most stored actions in one run
}

// runRegistry maps a proxy session key to its run. A key with no entry is a live session.
type runRegistry struct {
	mu   sync.Mutex
	byID map[string]runContext
}

func (r *runRegistry) set(key string, c runContext) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byID == nil {
		r.byID = map[string]runContext{}
	}
	r.byID[key] = c
}

func (r *runRegistry) get(key string) (runContext, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.byID[key]
	return c, ok
}

func (r *runRegistry) drop(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.byID, key)
}

// Changed kinds of the _acpcode/productivity/changed notification.
const (
	changedProposals = "proposals"
	changedRoutines  = "routines"
	changedRules     = "rules"
)

// serveProductivity answers the productivity, rules, proposals and routines methods. handled is
// false for any other method. Each serve function is in its own file.
func (s *Server) serveProductivity(ctx context.Context, who audit.Who, method string, params *jsonv.Value) (any, *rpcError, bool) {
	if result, rerr, handled := s.serveRules(ctx, who, method, params); handled {
		return result, rerr, true
	}
	if result, rerr, handled := s.serveProposals(ctx, who, method, params); handled {
		return result, rerr, true
	}
	if result, rerr, handled := s.serveAgenda(ctx, who, method, params); handled {
		return result, rerr, true
	}
	if result, rerr, handled := s.serveRoutines(ctx, who, method, params); handled {
		return result, rerr, true
	}
	return nil, nil, false
}
