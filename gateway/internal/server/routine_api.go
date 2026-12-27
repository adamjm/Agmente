package server

// The contract between the routine files: proxy_queue.go stores what a run may not do, scheduler.go
// starts and ends runs, proposals.go and executor.go answer the owner, routines.go and rules.go
// serve the app. Change it only with the files that use it.

import (
	"context"
	"sync"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/routines"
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
	Reads       *runReads         // what the run has read, so a note can name it; nil in a rehearsal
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
	changedItems     = "items"
)

// productivityReadMethods are the methods whose caller is told of changes (the changed notice).
var productivityReadMethods = map[string]bool{
	"_acpcode/productivity/info": true, "_acpcode/productivity/today": true, "_acpcode/productivity/upcoming": true,
	"_acpcode/productivity/tasks": true, "_acpcode/mcp/rules/list": true, "_acpcode/mcp/rules/get": true,
	"_acpcode/proposals/list": true, "_acpcode/proposals/get": true, "_acpcode/routines/list": true,
	"_acpcode/routines/get": true, "_acpcode/routines/run": true,
}

// serveProductivity answers the productivity, rules, proposals and routines methods. handled is
// false for any other method. Each serve function is in its own file.
func (s *Server) serveProductivity(ctx context.Context, who audit.Who, method string, params *jsonv.Value) (any, *rpcError, bool) {
	ruleMethod := method == "_acpcode/mcp/rules/list" || method == "_acpcode/mcp/rules/get"
	if who.Scope == config.ScopeFull && (productivityReadMethods[method] && s.cfg.Productivity != nil || ruleMethod && s.proxyConfigured()) {
		s.watchChanges(who.Conn) // this socket reads the productivity state, so it is told when it changes
	}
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
	if result, rerr, handled := s.serveBuilder(ctx, who, method, params); handled {
		return result, rerr, true
	}
	if result, rerr, handled := s.serveSources(ctx, who, method, params); handled {
		return result, rerr, true
	}
	return nil, nil, false
}

// skillView is one extra skill of a routine version, as the app reads it (D-165).
type skillView struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

// readRoutineVersion reads one version's files and its extra skills, checking the stored digest.
func (s *Server) readRoutineVersion(id string, version int64, digest string) ([]byte, []byte, []routines.NamedSkill, error) {
	rs, err := routines.NewStore(s.cfg.StateDir)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rs.Close()
	return rs.ReadVersionSkills(id, version, digest)
}
