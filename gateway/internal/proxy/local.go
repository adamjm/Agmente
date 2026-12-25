package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// LocalTool is the one tool a local session offers. Name is the name the agent sees; InputSchema
// is a JSON object schema, and nil means an empty object.
type LocalTool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
}

// LocalHandler runs the local tool. args is the exact argument object the agent sent. Its text is
// returned to the agent. A non-nil error is returned to the agent as the tool's error text, so it
// must hold no secret.
type LocalHandler func(ctx context.Context, args json.RawMessage) (string, error)

// localTool is a local session's tool, checked when it is minted.
type localTool struct {
	tool    LocalTool
	handler LocalHandler
}

const maxLocalNameBytes = 100

// MintLocal gives a session one gateway-local tool and no upstream server. The session's token is
// kept as a hash, like any other, and Revoke and a new token end it. Its tools/list holds only the
// tool; a call of any other name is refused and runs nothing. A local session has no catalogue
// entry and no store row. It returns the token once.
func (p *Proxy) MintLocal(sessionKey string, tool LocalTool, handler LocalHandler) (string, error) {
	if err := checkLocalTool(tool); err != nil {
		return "", err
	}
	if handler == nil {
		return "", errors.New("the local tool needs a handler")
	}
	if len(tool.InputSchema) == 0 {
		tool.InputSchema = json.RawMessage(`{"type":"object","properties":{}}`)
	}
	return p.mint(sessionKey, nil, "unknown", nil, &localTool{tool: tool, handler: handler}, false), nil
}

func checkLocalTool(tool LocalTool) error {
	n := tool.Name
	if n == "" || len(n) > maxLocalNameBytes || !utf8.ValidString(n) || strings.TrimSpace(n) != n {
		return errors.New("the local tool name is empty, too long, or has a space at an end")
	}
	for _, r := range n {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return errors.New("the local tool name has a control character or a space")
		}
	}
	if len(tool.InputSchema) > 0 {
		t := bytes.TrimSpace(tool.InputSchema)
		if len(t) == 0 || t[0] != '{' || !json.Valid(t) {
			return errors.New("the local tool schema must be a JSON object")
		}
	}
	return nil
}

// listLocal answers tools/list of a local session: its one tool, and nothing else.
func (p *Proxy) listLocal(sess *session) (any, *rpcError) {
	t := sess.local.tool
	return map[string]any{"tools": []map[string]any{{
		"name":        t.Name,
		"description": t.Description,
		"inputSchema": t.InputSchema,
	}}}, nil
}

// callLocal answers tools/call of a local session. Only the session's own tool name runs; every
// other name gets a tool error and no handler call. The handler's context ends when the session is
// revoked or replaced, and when the agent hangs up.
func (p *Proxy) callLocal(ctx context.Context, sess *session, params json.RawMessage) (any, *rpcError) {
	p.mu.Lock()
	sess.calls++
	count := sess.calls
	p.mu.Unlock()

	var req map[string]json.RawMessage
	var name string
	if json.Unmarshal(params, &req) != nil || json.Unmarshal(req["name"], &name) != nil || name == "" {
		return nil, &rpcError{Code: -32602, Message: "tools/call needs a tool name"}
	}
	args := req["arguments"]
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	if args[0] != '{' {
		return nil, &rpcError{Code: -32602, Message: "arguments must be an object"}
	}
	t := sess.local
	if name != t.tool.Name {
		p.audit("proxy_refused", "", "")
		return toolError(msgNotAllowed), nil
	}
	if count > p.callCap {
		p.audit("proxy_refused", "", "")
		return toolError(msgCapReached), nil
	}
	return p.runLocal(ctx, sess, t, args)
}

// runLocal runs a gateway-owned tool's handler for a live session and returns its text to the agent.
// The caller has checked the name and the cap.
func (p *Proxy) runLocal(ctx context.Context, sess *session, t *localTool, args json.RawMessage) (any, *rpcError) {
	if !p.live(sess) {
		p.audit("proxy_refused", "", "")
		return toolError(msgNotAllowed), nil
	}
	// The handler ends with the session (revoke or replace) but not with the agent's hang-up.
	hctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(sess.ctx, cancel)
	defer stop()
	text, err := t.handler(hctx, append(json.RawMessage(nil), args...))
	if err != nil {
		return toolError(err.Error()), nil
	}
	if len(text) > maxResultBytes {
		return toolError(msgResultTooLarge), nil
	}
	return map[string]any{"content": []map[string]string{{"type": "text", "text": text}}}, nil
}
