package main

// Deleting a gateway MCP server also deletes its productivity mapping, and its cached records go with
// its catalogue (plan 13.2, D-145).

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/store"
)

func TestMCPServerDeleteRemovesItsMapping(t *testing.T) {
	cfgPath, state := cliFixture(t)
	entry, _, st := seedReviewedTool(t, state)
	ctx := context.Background()
	if err := st.ReplaceItems(ctx, store.ItemSource{ServerID: entry.ID, Kind: "task", FetchedAt: "t1", Checked: "t1", OK: true},
		[]store.Item{{ServerID: entry.ID, Kind: "task", ItemID: "t1", Data: `{}`}}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	var out, errOut bytes.Buffer
	if code := mappingCommand([]string{"--config", cfgPath, "put", entry.ID}, strings.NewReader(cliMapping), &out, &errOut); code != 0 {
		t.Fatalf("mapping put exit %d: %s", code, errOut.String())
	}
	path := filepath.Join(state, "productivity", "mappings", entry.ID+".json")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("mapping not stored: %v", err)
	}
	if code := mcpServerCommand([]string{"--config", cfgPath, "delete", entry.ID}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("delete exit %d: %s", code, errOut.String())
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the server's mapping survived its deletion")
	}
	st2, err := store.Open(filepath.Join(state, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	if items, _ := st2.ListItems(ctx, "task"); len(items) != 0 {
		t.Fatalf("cached items of a deleted server remain: %+v", items)
	}
	entries, err := mcpservers.Open(state).Entries()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.ID == entry.ID {
			t.Fatal("the server is still on the list")
		}
	}
}
