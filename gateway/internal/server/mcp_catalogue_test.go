package server

import (
	"context"
	"path/filepath"
	"testing"

	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/store"
)

// A listing that ends after its entry changed or was removed writes nothing (D-168). The fingerprint
// is taken when the listing starts and compared under the list's lock before the write.
func TestStaleListingWritesNothing(t *testing.T) {
	s, _ := testServer(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	s.store = st
	ctx := context.Background()
	tools := []store.ToolInput{{Name: "read_mail", SchemaHash: "h1"}}

	gw, err := s.library().Put(mcpservers.Input{Name: "docs", Transport: "http", URL: "https://mcp.example.test/mcp"})
	if err != nil {
		t.Fatal(err)
	}
	fullOf := func() mcpservers.Full {
		txn, unlock, err := s.library().Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		f, ok := txn.Full(gw.ID)
		if !ok {
			t.Fatal("the entry is not in the list")
		}
		return f
	}
	fp := proxyFingerprint(fullOf())

	// The entry changed after the listing started: nothing is written.
	if _, err := s.library().Put(mcpservers.Input{ID: gw.ID, Name: "docs", Transport: "http", URL: "https://other.example.test/mcp"}); err != nil {
		t.Fatal(err)
	}
	wrote, err := s.recordCatalogue(ctx, gw.ID, fp, tools, "gateway")
	if err != nil || wrote {
		t.Fatalf("a changed entry was written: wrote=%v err=%v", wrote, err)
	}
	if list, _ := st.ListTools(ctx, gw.ID); len(list) != 0 {
		t.Fatalf("the stale listing left %d tools", len(list))
	}

	// The entry was removed after the listing started: nothing is written.
	if _, err := s.library().Delete(gw.ID); err != nil {
		t.Fatal(err)
	}
	wrote, err = s.recordCatalogue(ctx, gw.ID, fp, tools, "gateway")
	if err != nil || wrote {
		t.Fatalf("a removed entry was written: wrote=%v err=%v", wrote, err)
	}
	if list, _ := st.ListTools(ctx, gw.ID); len(list) != 0 {
		t.Fatalf("the removed entry left %d tools", len(list))
	}
}

// A listing whose entry still reads as it did when the listing started is written (the control case
// for the test above: the stale write is refused by the fingerprint, not by a broken write path).
func TestCurrentListingIsWritten(t *testing.T) {
	s, _ := testServer(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	s.store = st
	gw, err := s.library().Put(mcpservers.Input{Name: "docs", Transport: "http", URL: "https://mcp.example.test/mcp"})
	if err != nil {
		t.Fatal(err)
	}
	txn, unlock, err := s.library().Begin()
	if err != nil {
		t.Fatal(err)
	}
	f, _ := txn.Full(gw.ID)
	unlock()
	wrote, err := s.recordCatalogue(context.Background(), gw.ID, proxyFingerprint(f), []store.ToolInput{{Name: "read_mail", SchemaHash: "h1"}}, "gateway")
	if err != nil || !wrote {
		t.Fatalf("a current listing was not written: wrote=%v err=%v", wrote, err)
	}
	list, _ := st.ListTools(context.Background(), gw.ID)
	// A new tool asks until the owner reviews it; it is not off, which only the owner sets (D-178).
	if len(list) != 1 || list[0].Rule != "asks" || list[0].OwnerOff {
		t.Fatalf("a new tool is not asks and unset by the owner: %+v", list)
	}
}
