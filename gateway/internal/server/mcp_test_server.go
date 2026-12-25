package server

// `_acpcode/mcp/servers/test {id}` (D-163): starts one server of the gateway's list the way the
// productivity health check does, sends initialize and tools/list only, closes it, and returns the
// tool names. It never calls a tool and never changes the list or the rules. One test runs at a time,
// each has 20 s, and an error is one of a fixed set of words, so no URL, command or secret can show.
// A server with sandbox "none" is not started from a socket (host_only).

import (
	"context"
	"sync"
	"time"
	"unicode/utf8"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/upstream"
)

const (
	mcpTestTimeout        = 20 * time.Second
	mcpTestMaxTools       = 100
	mcpTestMaxDescription = 512 // bytes
)

// mcpTestMu allows one test at a time, in this process.
var mcpTestMu sync.Mutex

func (s *Server) mcpServerTest(ctx context.Context, who audit.Who, params *jsonv.Value) (any, *rpcError) {
	id, ok := params.Get("id").StringValue()
	if !ok || !mcpservers.ValidID(id) {
		return nil, invalidParams("id must be the id of an MCP server")
	}
	full, missing, err := s.library().Resolve([]string{id})
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the MCP server list"}
	}
	if len(missing) > 0 || len(full) != 1 {
		return nil, &rpcError{Code: rpcInvalidParams, Message: "unknown MCP server", Data: map[string]any{"reason": reasonUnknownID}}
	}
	if full[0].Entry.SandboxMode() == "none" {
		s.audit.Log("mcp_refused", with(who, audit.Fields{Method: "_acpcode/mcp/servers/test", Reason: reasonHostOnly}))
		return nil, hostOnlyRefusal()
	}
	if !mcpTestMu.TryLock() {
		return nil, &rpcError{Code: rpcRefused, Message: "another test is running", Data: map[string]any{"reason": "busy"}}
	}
	defer mcpTestMu.Unlock()
	tctx, cancel := context.WithTimeout(ctx, mcpTestTimeout)
	defer cancel()
	result, inputs, ok := s.probeMCPServer(tctx, full[0])
	if ok {
		// A successful test records the tools it listed, as a sync does (the rules screen shows them).
		if _, err := s.recordCatalogue(ctx, id, proxyFingerprint(full[0]), inputs, "gateway"); err != nil {
			s.audit.Log("store_error", audit.Fields{Reason: "catalogue"})
		}
	}
	s.audit.Log("mcp_server_tested", with(who, audit.Fields{Reason: "id=" + id}))
	return result, nil
}

// probeMCPServer runs initialize and tools/list on one server and always closes it. Its errors are
// the fixed words of healthCode, plus start_failed.
func (s *Server) probeMCPServer(ctx context.Context, f mcpservers.Full) (map[string]any, []store.ToolInput, bool) {
	fail := func(code string) (map[string]any, []store.ToolInput, bool) {
		return map[string]any{"ok": false, "tools": []map[string]string{}, "error": code}, nil, false
	}
	c, err := s.healthDial(ctx, f)
	if err != nil || c == nil {
		return fail("start_failed")
	}
	defer func() { _ = c.Close() }()
	if err := c.Initialize(ctx); err != nil {
		return fail(healthCode(err))
	}
	tools, err := c.ListTools(ctx)
	if err != nil {
		return fail(healthCode(err))
	}
	inputs, err := upstream.ToolInputs(tools)
	if err != nil {
		return fail("bad_reply")
	}
	if len(tools) > mcpTestMaxTools {
		tools = tools[:mcpTestMaxTools]
	}
	out := make([]map[string]string, 0, len(tools))
	for _, t := range tools {
		out = append(out, map[string]string{"name": t.Name, "description": cutUTF8(t.Description, mcpTestMaxDescription)})
	}
	return map[string]any{"ok": true, "tools": out}, inputs, true
}

// cutUTF8 shortens s to at most max bytes, on a character boundary.
func cutUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}
