package server

// The MCP proxy for ordinary coding sessions (D-168, PLAN 24.2). A session whose agent can reach the
// gateway's loopback, and that has at least one gateway MCP server, gets one MCP server: the proxy.
// The proxy holds the upstream URLs and secrets, so the agent never sees them. The owner's rules are
// read on each call (proxy.MintMode with ModeCode): Runs passes; Asks, and a tool nobody has reviewed
// or whose definition changed since the review, is held for the owner; a tool the owner set off is
// refused. The token belongs to one session and ends with it, as in the workspace (workspace_proxy.go).
// The phone's own entries stay first and unchanged. A session with no gateway server gets no proxy.

import (
	"context"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/toolrules"
)

// codeMode is the proxy mode of an ordinary coding session (D-168).
const codeMode = toolrules.ModeCode

// runnerReachesLoopback says whether a runner's agent can reach the proxy on the gateway's loopback.
// It reads the runner's own block (D-167): a host process reaches loopback, an srt process with its own
// allowLocalBinding or with the proxy's port given to it (PortsOnly, D-175), and a container (podman,
// apple) does not, so it keeps the entries.
func (s *Server) runnerReachesLoopback(runnerID string) bool {
	r := s.cfg.RunnerOf(runnerID)
	switch r.Kind {
	case "host":
		return true
	case "srt":
		a, _ := s.cfg.Agent(runnerID)
		return r.AllowLocalBinding || a.PortsOnly
	}
	return false
}

// proxyPort is the loopback port of the MCP proxy, or 0 when none is configured: the productivity
// block's port when that block is present, else mcpProxyPort (D-168). The proxy runs on it.
func (s *Server) proxyPort() int { return s.cfg.ProxyPort() }

// proxyConfigured says whether the proxy is configured, whether or not it could bind its port: the
// productivity block configures it, and so does mcpProxyPort.
func (s *Server) proxyConfigured() bool { return s.cfg.Productivity != nil || s.cfg.MCPProxyPort != 0 }

// codeProxyMissing says that a coding session on this agent's runner must get the proxy, the proxy is
// configured, and it is not running (its port could not be bound). Such a session gets the phone's
// own entries and no gateway server: the gateway's entries carry their secrets, and they must not
// reach the agent by a fallback (D-168).
func (s *Server) codeProxyMissing(a *projectAgent) bool {
	return s.wsMCP == nil && s.proxyConfigured() && s.runnerReachesLoopback(a.runner)
}

// codeProxyOn reports whether an ordinary project's agent may get the proxy. A workspace agent never
// uses this path: its own proxy rules apply (workspace_proxy.go).
func (s *Server) codeProxyOn(a *projectAgent) bool {
	return s.wsMCP != nil && s.runnerReachesLoopback(a.runner)
}

// codeSessionIDs is the set of gateway servers a session/new asks for: the ids in _meta, else the
// defaults. It reads only; the caller removes the _meta key.
func (s *Server) codeSessionIDs(a *projectAgent, params *jsonv.Value) []string {
	given, ok := enabledIDsValue(params)
	if !ok {
		return s.defaultMCPIDs(a)
	}
	want, _ := mcpIDsValue(given)
	return want
}

// codeServers resolves the gateway servers of a set of ids, in order, and returns those that exist.
// A session with none of them gets no proxy.
func (s *Server) codeServers(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	_, kept := s.wsMCP.servers(ids)
	return kept
}

// mintSession gives a coding session's key its token for its servers, with the owner's rules for an
// ordinary session (ModeCode, which holds an unreviewed tool and refuses an off one).
func (w *workspaceMCP) mintSession(a *projectAgent, key string, ids []string) (string, []string) {
	servers, kept := w.servers(ids)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.owners[key] = a
	return w.proxy.MintMode(key, servers, codeMode), kept
}

// codeSessionNew builds the mcpServers of a coding session/new: the phone's entries, then the proxy.
// The session's key is handed to the caller (a.wsKey) and bound once the agent accepts the session.
// The caller has checked that the session has at least one gateway server.
func (s *Server) codeSessionNew(a *projectAgent, params *jsonv.Value) ([]string, bool) {
	want := s.codeSessionIDs(a, params)
	dropEnabledIDs(params)
	key := s.wsMCP.newKey()
	token, kept := s.wsMCP.mintSession(a, key, want)
	a.wsKey = key
	params.Set("mcpServers", s.mergeMCP(a, mcpKept(params), []agentEntry{proxyEntry(s.wsMCP.url, token)}))
	return kept, true
}

// codeLoadList is the mcpServers a coding session's load or resume carries: the phone's entries, then
// a new token for the session's stored set. A session with no gateway server gets no proxy. It is
// also the gateway's own load after an idle stop, a restart or a close (a.mu held, as loadMCPLocked).
func (s *Server) codeLoadList(a *projectAgent, sid string, own *jsonv.Value) *jsonv.Value {
	ids, err := s.store.SessionMCP(context.Background(), sid)
	if err != nil {
		s.audit.Log("store_error", a.fields(audit.Fields{Reason: "session_mcp"}))
		ids = nil
	}
	if len(s.codeServers(ids)) == 0 {
		return s.mergeMCP(a, own, nil)
	}
	token, _ := s.wsMCP.mintSession(a, s.wsMCP.keyFor(sid), ids)
	return s.mergeMCP(a, own, []agentEntry{proxyEntry(s.wsMCP.url, token)})
}

// proxyEntry is the proxy as one agentEntry, under the name the agent sees it.
func proxyEntry(url, token string) agentEntry {
	return agentEntry{name: proxyServerName, value: gatewayEntry(url, token).Arr[0]}
}

// hasNamedEntry says whether a phone list holds an entry with this name.
func hasNamedEntry(list *jsonv.Value, name string) bool {
	if list == nil || list.Kind != jsonv.Array {
		return false
	}
	for _, e := range list.Arr {
		if n, ok := e.Get("name").StringValue(); ok && n == name {
			return true
		}
	}
	return false
}

// codeReservedRefusal refuses a phone list that names its own server "gw" for a session that gets
// the proxy (D-168). A session with no gateway server gets no proxy, so its "gw" is an ordinary name.
// It is checked before a request reaches the agent, with a.mu held. Returns nil when the list is fine.
func (s *Server) codeReservedRefusal(who audit.Who, a *projectAgent, method, sid string, params *jsonv.Value) *rpcError {
	if s.wsMCP == nil || params == nil || !hasNamedEntry(params.Get("mcpServers"), proxyServerName) {
		return nil
	}
	if ws, err := s.projectIsWorkspace(context.Background(), a.id); err != nil || ws || !s.codeProxyOn(a) {
		return nil // the workspace refuses phone entries on its own (FR-53)
	}
	var ids []string
	switch method {
	case "session/new":
		ids = s.codeSessionIDs(a, params)
	case "session/load", "session/resume":
		stored, err := s.store.SessionMCP(context.Background(), sid)
		if err != nil {
			return nil
		}
		ids = stored
	default:
		return nil
	}
	if len(s.codeServers(ids)) == 0 {
		return nil
	}
	s.audit.Log("mcp_refused", with(who, audit.Fields{Method: method, Reason: "reserved_name"}))
	return invalidParams("the name %s is the gateway's MCP proxy; rename the server", proxyServerName)
}
