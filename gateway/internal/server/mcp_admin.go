package server

// The signed admin methods of the gateway's MCP server list (D-163, FR-72, FR-75). `put` and `delete`
// are accepted from a socket only with a device signature (signature.go). A sandboxed server (srt, the
// default) can be changed from a socket. A server with sandbox "none" runs outside the sandbox (D-147),
// so it is set up on the host only: a socket can neither add one, move one to or from that setting, nor
// edit one. It can still delete one. The host command (`mcp-server put|delete`) uses ApplyMCPPut too.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/mapping"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/upstream"
)

// Refusal reasons of the admin methods, in data.reason (fixed words).
const (
	reasonHostOnly      = "host_only"
	reasonSecretsNeeded = "secrets_needed"
	reasonSecretMissing = "secret_missing"
	reasonUnknownID     = "unknown_id"
)

// contentHash is the SHA-256 of the exact text a signed change carries, in hex.
func contentHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// hostOnlyRefusal is the -32001 refusal for a change to a server that runs outside the sandbox.
func hostOnlyRefusal() *rpcError {
	return &rpcError{Code: rpcRefused, Message: "this server runs outside the sandbox and is set up on the gateway host", Data: map[string]any{"reason": reasonHostOnly}}
}

// mcpAdminPut answers _acpcode/mcp/servers/put {entry, signature}. entry is the entry as JSON text;
// the signature covers its exact text. It returns {id}.
func (s *Server) mcpAdminPut(ctx context.Context, who audit.Who, params *jsonv.Value) (any, *rpcError) {
	text, ok := params.Get("entry").StringValue()
	if !ok || text == "" || len(text) > mcpservers.MaxEntryBytes {
		return nil, invalidParams("entry must be the entry as JSON text")
	}
	if rerr := s.verifySignature(ctx, who, actionMCPServerPut, contentHash(text), params); rerr != nil {
		return nil, rerr
	}
	sub, err := mcpservers.ParseSubmitted([]byte(text))
	if err != nil {
		s.audit.Log("mcp_refused", with(who, audit.Fields{Method: "_acpcode/mcp/servers/put", Reason: "invalid_entry"}))
		return nil, invalidParams("%s", err.Error())
	}
	if sub.In.Sandbox == "none" {
		s.audit.Log("mcp_refused", with(who, audit.Fields{Method: "_acpcode/mcp/servers/put", Reason: reasonHostOnly}))
		return nil, hostOnlyRefusal()
	}
	txn, unlock, err := s.library().Begin()
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the MCP server list"}
	}
	defer unlock()
	if sub.In.ID != "" {
		if old, ok := txn.Full(sub.In.ID); ok && old.Entry.SandboxMode() == "none" {
			s.audit.Log("mcp_refused", with(who, audit.Fields{Method: "_acpcode/mcp/servers/put", Reason: reasonHostOnly}))
			return nil, hostOnlyRefusal()
		}
	}
	entry, rerr := s.applyPut(ctx, txn, sub)
	if rerr != nil {
		s.audit.Log("mcp_refused", with(who, audit.Fields{Method: "_acpcode/mcp/servers/put", Reason: rerr.reasonOr()}))
		return nil, rerr.err
	}
	unlock() // the sync below takes the list's lock again
	s.audit.Log("mcp_server_put", with(who, audit.Fields{Reason: "id=" + entry.ID}))
	if full, _, err := s.library().Resolve([]string{entry.ID}); err == nil && len(full) == 1 {
		s.syncAfterChange(full[0]) // the tools appear on the rules screen as new, asking
	}
	return map[string]string{"id": entry.ID}, nil
}

// planError is a refusal of a planned put, with the reason the audit line carries.
type planError struct {
	err    *rpcError
	reason string
}

func (p *planError) reasonOr() string {
	if p.reason != "" {
		return p.reason
	}
	return "invalid_entry"
}

// applyPut plans and stores one put inside a locked transaction. It maps each planning error to a
// refusal that names the reason and nothing else.
func (s *Server) applyPut(ctx context.Context, txn *mcpservers.Txn, sub mcpservers.Submitted) (mcpservers.Entry, *planError) {
	entry, err := ApplyMCPPut(ctx, txn, sub, s.store, s.cfg.StateDir)
	switch {
	case err == nil:
		return entry, nil
	case errors.Is(err, mcpservers.ErrSecretsNeeded):
		return entry, &planError{err: &rpcError{Code: rpcRefused, Message: "send the secret values again: the server's address or program changed", Data: map[string]any{"reason": reasonSecretsNeeded}}, reason: reasonSecretsNeeded}
	case errors.Is(err, mcpservers.ErrAgentTool):
		return entry, &planError{err: &rpcError{Code: rpcRefused, Message: err.Error(), Data: map[string]any{"reason": "agent_tool"}}, reason: "agent_tool"}
	case errors.Is(err, mcpservers.ErrSecretMissing):
		return entry, &planError{err: &rpcError{Code: rpcInvalidParams, Message: "a header or variable has no value, and none is stored", Data: map[string]any{"reason": reasonSecretMissing}}, reason: reasonSecretMissing}
	case errors.Is(err, mcpservers.ErrNotFound):
		return entry, &planError{err: &rpcError{Code: rpcInvalidParams, Message: "unknown MCP server", Data: map[string]any{"reason": reasonUnknownID}}, reason: reasonUnknownID}
	case errors.Is(err, mcpservers.ErrInvalid):
		return entry, &planError{err: invalidParams("%s", err.Error()), reason: "invalid_entry"}
	}
	return entry, &planError{err: &rpcError{Code: rpcInternal, Message: "cannot save the MCP server list"}, reason: "store_error"}
}

// ApplyMCPPut stores one planned put (the host command uses it too). A change to what runs first
// forgets the server's tool rules, so the changed server's tools are new and ask; the send class and
// off stay (D-178). An imported agent tool whose sandbox changes starts off (D-165, D-171). A new entry
// takes the restrictions of a removed one with its name or program. A server that leaves the sandbox
// loses its home folder, so nothing it wrote inside the sandbox loads outside it. The caller holds the
// list.
func ApplyMCPPut(ctx context.Context, txn *mcpservers.Txn, sub mcpservers.Submitted, rules *store.Store, stateDir string) (mcpservers.Entry, error) {
	in, ch, err := txn.Plan(sub)
	if err != nil {
		return mcpservers.Entry{}, err
	}
	if err := txn.CheckAgentTool(in); err != nil {
		return mcpservers.Entry{}, err // before a rule is forgotten or a home removed
	}
	old, existed := txn.Full(in.ID)
	existed = existed && in.ID != ""
	if existed && ch.Forget {
		if strings.HasPrefix(old.Entry.Source, "agent:") {
			if err := rules.SetAllOff(ctx, in.ID); err != nil {
				return mcpservers.Entry{}, errForget
			}
		}
		if err := rules.ForgetServer(ctx, in.ID, mcpservers.MarkKeys(old.Entry, old.Secrets)...); err != nil {
			return mcpservers.Entry{}, errForget
		}
	}
	if existed && old.Entry.SandboxMode() == "srt" && in.Sandbox == "none" {
		if err := os.RemoveAll(filepath.Join(stateDir, "mcp-home", upstream.HomeName(in.ID, old.Entry.ToolDir))); err != nil {
			return mcpservers.Entry{}, errForget
		}
	}
	entry, err := txn.Put(in)
	if err != nil || existed {
		return entry, err
	}
	if err := rules.AdoptMarks(ctx, entry.ID, mcpservers.MarkKeys(entry, mcpservers.Secrets{Args: in.Args})...); err != nil {
		return mcpservers.Entry{}, errForget
	}
	return entry, nil
}

// errForget is a failure to forget the rules or empty a home: the change is not stored.
var errForget = errors.New("cannot forget the server's tool rules")

// mcpAdminDelete answers _acpcode/mcp/servers/delete {id, signature}; the signature covers the id text.
// It returns {deleted}. A server that runs outside the sandbox can be deleted from a socket.
func (s *Server) mcpAdminDelete(ctx context.Context, who audit.Who, params *jsonv.Value) (any, *rpcError) {
	id, ok := params.Get("id").StringValue()
	if !ok || !mcpservers.ValidID(id) {
		return nil, invalidParams("id must be the id of an MCP server")
	}
	if rerr := s.verifySignature(ctx, who, actionMCPServerDelete, contentHash(id), params); rerr != nil {
		return nil, rerr
	}
	txn, unlock, err := s.library().Begin()
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the MCP server list"}
	}
	defer unlock()
	old, ok := txn.Full(id)
	if !ok {
		s.audit.Log("mcp_refused", with(who, audit.Fields{Method: "_acpcode/mcp/servers/delete", Reason: reasonUnknownID}))
		return nil, &rpcError{Code: rpcInvalidParams, Message: "unknown MCP server", Data: map[string]any{"reason": reasonUnknownID}}
	}
	if err := s.store.ForgetServer(ctx, id, mcpservers.MarkKeys(old.Entry, old.Secrets)...); err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot forget the server's tool rules"}
	}
	if err := mapping.Delete(mapping.Dir(s.cfg.StateDir), id); err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot delete the server's mapping"}
	}
	if _, err := txn.Delete(id); err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot save the MCP server list"}
	}
	s.audit.Log("mcp_server_deleted", with(who, audit.Fields{Reason: "id=" + id}))
	return map[string]string{"deleted": id}, nil
}
