package server

// The tool catalogue of one gateway MCP server (FR-55, D-107). The host command `mcp-server sync` and
// the signed socket methods share ListCatalogue, so both list a server the same way. After a signed
// change the gateway lists the server in the background (syncAfterChange), and `servers/test` records
// what it lists on success. A new tool is Off and irreversible until the owner reviews it (FR-83).
// A listing that ends after the entry was changed or removed writes nothing: the entry's fingerprint
// is compared under the list's lock before the write.

import (
	"context"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/upstream"
)

// catalogueListTimeout bounds one listing of a server.
const catalogueListTimeout = 20 * time.Second

// ListCatalogue connects to a server, lists its tools and closes it. It returns the tools as catalogue
// rows, and how many the server listed. It never calls a tool.
func ListCatalogue(ctx context.Context, opts upstream.Options, f mcpservers.Full) ([]store.ToolInput, int, error) {
	c, err := upstream.Connect(f.Entry, f.Secrets, opts)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = c.Close() }()
	tools, err := c.ListTools(ctx)
	if err != nil {
		return nil, 0, err
	}
	inputs, err := upstream.ToolInputs(tools)
	return inputs, len(tools), err
}

// recordCatalogue writes listed tools for the server, if the entry still reads as fp. It is the one
// write path for a listing that runs outside the CLI. The write happens under the list's lock.
func (s *Server) recordCatalogue(ctx context.Context, id, fp string, inputs []store.ToolInput, by string) (bool, error) {
	txn, unlock, err := s.library().Begin()
	if err != nil {
		return false, err
	}
	defer unlock()
	cur, ok := txn.Full(id)
	if !ok || proxyFingerprint(cur) != fp {
		return false, nil // changed again or removed while it was listed: nothing is written
	}
	if _, err := s.store.UpsertTools(ctx, id, inputs, time.Now().UTC().Format(time.RFC3339), by); err != nil {
		return false, err
	}
	s.noteChanged(changedRules)
	return true, nil
}

// syncAfterChange lists a server in the background after a signed change, so its tools appear on the
// rules screen. A server outside the sandbox is never started from a socket (D-147), so it is skipped.
func (s *Server) syncAfterChange(f mcpservers.Full) {
	if f.Entry.SandboxMode() == "none" {
		return
	}
	fp := proxyFingerprint(f)
	parent := s.syncCtx
	if parent == nil {
		parent = context.Background()
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if parent.Err() != nil {
		return // shutting down
	}
	s.syncWG.Add(1)
	go func() {
		defer s.syncWG.Done()
		defer func() { _ = recover() }() // a listing never ends the gateway (D-033)
		ctx, cancel := context.WithTimeout(parent, catalogueListTimeout)
		defer cancel()
		if f.Entry.Transport == "stdio" {
			srtLaunchGate()
		}
		inputs, _, err := ListCatalogue(ctx, s.upstreamOptions(), f)
		if err != nil {
			s.audit.Log("mcp_server_synced", audit.Fields{Reason: "id=" + f.Entry.ID + " failed"})
			return
		}
		if _, err := s.recordCatalogue(ctx, f.Entry.ID, fp, inputs, "gateway"); err != nil {
			s.audit.Log("store_error", audit.Fields{Reason: "catalogue"})
		}
	}()
}

// stopCatalogueSync cancels the background listings and waits for them to end, but not for longer
// than one listing may take.
func (s *Server) stopCatalogueSync() {
	s.syncMu.Lock()
	s.syncStop()
	s.syncMu.Unlock()
	done := make(chan struct{})
	go func() {
		s.syncWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(catalogueListTimeout):
	}
}
