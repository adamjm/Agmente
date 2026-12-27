package server

// The MCP proxy for ordinary coding sessions (D-168, D-178). A session whose agent can reach the
// gateway's loopback, and that has at least one gateway MCP server, gets one MCP server: the proxy.
// The proxy holds the upstream URLs and secrets, so the agent never sees them. The owner's rules are
// read on each call (proxy.MintMode with ModeSession): Runs passes; Asks, and a tool nobody has
// reviewed, is held for the owner; a tool the owner set off is refused. The token belongs to one
// session and ends with it, as in the workspace (workspace_proxy.go). An agent that cannot reach the
// proxy gets no gateway server at all (K5): its entries carry addresses and secrets, and none is sent.

import (
	"context"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/toolrules"
)

// runnerReachesLoopback says whether a runner's agent can reach the proxy on the gateway's loopback.
// It reads the runner's own block (D-167): a host process reaches loopback, an srt process with its own
// allowLocalBinding or with the proxy's port given to it (PortsOnly, D-175), and a container (podman,
// apple) does not, so it gets no gateway server.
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
// configured, and it is not running (its port could not be bound). Such a session gets no gateway
// server (K5): a fallback would send the entries with their secrets.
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
// ordinary session (ModeSession: a tool nobody has reviewed is held, and one the owner set off is refused).
func (w *workspaceMCP) mintSession(a *projectAgent, key string, ids []string) (string, []string) {
	servers, kept := w.servers(ids)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.owners[key] = a
	return w.proxy.MintMode(key, servers, toolrules.ModeSession), kept
}

// codeSessionNew builds the mcpServers of a coding session/new: the proxy, or none when the session
// has no gateway server. It returns the ids the session takes. The session's key is handed to the
// caller (a.wsKey) and bound once the agent accepts the session.
func (s *Server) codeSessionNew(a *projectAgent, params *jsonv.Value) ([]string, bool) {
	want := s.codeSessionIDs(a, params)
	dropEnabledIDs(params)
	kept := s.codeServers(want)
	if len(kept) == 0 {
		params.Set("mcpServers", emptyList())
		return nil, true
	}
	key := s.wsMCP.newKey()
	token, kept := s.wsMCP.mintSession(a, key, want)
	a.wsKey = key
	params.Set("mcpServers", gatewayEntry(s.wsMCP.url, token))
	return kept, true
}

// codeLoadList is the mcpServers a coding session's load or resume carries: a new token for the
// session's stored set, or none when it has no gateway server. It is also the gateway's own load after
// an idle stop, a restart or a close (a.mu held, as loadMCPList).
func (s *Server) codeLoadList(a *projectAgent, sid string) *jsonv.Value {
	ids, err := s.store.SessionMCP(context.Background(), sid)
	if err != nil {
		s.audit.Log("store_error", a.fields(audit.Fields{Reason: "session_mcp"}))
		ids = nil
	}
	if len(s.codeServers(ids)) == 0 {
		return emptyList()
	}
	token, _ := s.wsMCP.mintSession(a, s.wsMCP.keyFor(sid), ids)
	return gatewayEntry(s.wsMCP.url, token)
}
