package server

// The phone's own MCP list is not used (D-178, simplify-plan K3 and K5). A request may still carry an
// mcpServers list, from an older app or another client. The gateway removes it before routing, so no
// agent sees it, and it audits how many entries it held. Only the count is written: a name, an
// address, a command, a header or a value never is. The agent's list is the gateway's own
// (mcp_servers.go and mcp_code.go). Claude Code's options in _meta are removed for the same reason:
// claude-agent-acp hands them to the Claude Code SDK, which can start the MCP programs they name
// (verify against claude-agent-acp).

import (
	"fmt"
	"strings"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/jsonv"
)

// mcpMethods are the requests that carry an mcpServers list.
var mcpMethods = map[string]bool{"session/new": true, "session/load": true, "session/resume": true}

// ignorePhoneMCP removes from a phone's request, of any method that reaches an agent, everything that
// could give the agent an MCP server: mcpServers (audited as mcp_phone_ignored, with its size) and
// _meta.claudeCode. A session request with positional params, or an mcpServers that is neither null
// nor a list, is refused with -32602, as a broken request is. A session/new also has its _meta ids
// checked (D-107), so a bad id reaches no agent.
func (s *Server) ignorePhoneMCP(who audit.Who, method string, params *jsonv.Value) *rpcError {
	if strings.HasPrefix(method, "session/") && !params.IsNull() && params.Kind != jsonv.Object {
		s.audit.Log("mcp_refused", with(who, audit.Fields{Method: method, Reason: "shape"}))
		return invalidParams("params must be an object")
	}
	list := params.Get("mcpServers")
	if !list.IsNull() {
		if list.Kind != jsonv.Array {
			s.audit.Log("mcp_refused", with(who, audit.Fields{Method: method, Reason: "shape"}))
			return invalidParams("mcpServers must be an array")
		}
		if len(list.Arr) > 0 {
			s.audit.Log("mcp_phone_ignored", with(who, audit.Fields{Method: method, Reason: fmt.Sprintf("count=%d", len(list.Arr))}))
		}
		if mcpMethods[method] {
			removeParam(params, "mcpServers") // the gateway sets its own list
		} else {
			params.Set("mcpServers", emptyList()) // another method's field may be required
		}
	}
	if meta := params.Get("_meta"); meta.Get("claudeCode") != nil {
		removeParam(meta, "claudeCode")
		if len(meta.Keys) == 0 {
			removeParam(params, "_meta")
		}
	}
	if method == "session/new" {
		return s.checkEnabledIDs(who, params) // the gateway's own servers, by id (D-107)
	}
	return nil
}

// removeParam deletes one key of a request's params, keeping the order of the rest.
func removeParam(v *jsonv.Value, key string) {
	if v == nil || v.Kind != jsonv.Object {
		return
	}
	if _, ok := v.Obj[key]; !ok {
		return
	}
	delete(v.Obj, key)
	keys := v.Keys[:0]
	for _, k := range v.Keys {
		if k != key {
			keys = append(keys, k)
		}
	}
	v.Keys = keys
}
