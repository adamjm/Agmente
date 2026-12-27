package store

import (
	"context"
	"path/filepath"
	"testing"
)

// Schema 25 (D-178): a row the owner set off stays off, and every other row follows the new rule,
// which is ask. The test rebuilds the state of a schema 24 database, where a new tool was stored as
// off, and checks what the migration makes of each row.
func TestSchema25KeepsOwnerOffAndAsksTheRest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := st.UpsertTools(ctx, "srv", []ToolInput{
		{Name: "never-touched", SchemaHash: "h1"},
		{Name: "owner-set-off", SchemaHash: "h1"},
		{Name: "owner-set-off-reviewed", SchemaHash: "h1"},
	}, "2026-12-01T00:00:00Z", "cli"); err != nil {
		t.Fatal(err)
	}
	// What schema 24 stored: every row off, owner_off not set. The owner's write is the phone's
	// identity/device, and the reviewed row keeps its hash.
	if _, err := st.db.Exec(`UPDATE tool_catalog SET rule = 'off', owner_off = 0, reviewed_hash = NULL WHERE server_id = 'srv'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE tool_catalog SET updated_by = 'owner/phone' WHERE tool_name = 'owner-set-off'`); err != nil {
		t.Fatal(err)
	}
	// A reviewed row set off after schema 23 already carries owner_off (SetToolRules writes it).
	if _, err := st.db.Exec(`UPDATE tool_catalog SET reviewed_hash = 'h1', owner_off = 1, rule = 'off' WHERE tool_name = 'owner-set-off-reviewed'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`PRAGMA user_version = 24`); err != nil {
		t.Fatal(err)
	}
	st.Close()

	again, err := Open(path)
	if err != nil {
		t.Fatalf("a schema 24 database must open: %v", err)
	}
	defer again.Close()
	tools, err := again.ListTools(ctx, "srv")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Tool{}
	for _, tl := range tools {
		got[tl.Name] = tl
	}
	if tl := got["never-touched"]; tl.OwnerOff || tl.Rule != RuleAsks {
		t.Fatalf("a row the owner never set = owner-off %v, rule %q; want asks", tl.OwnerOff, tl.Rule)
	}
	for _, name := range []string{"owner-set-off", "owner-set-off-reviewed"} {
		if tl := got[name]; !tl.OwnerOff || tl.Rule != RuleOff {
			t.Fatalf("%s = owner-off %v, rule %q; want off, kept", name, tl.OwnerOff, tl.Rule)
		}
	}
}

// Schema 25, the two cases the migration cannot tell apart by who wrote a row (D-178):
//   - a definition that changed after first sight: its updated time moved, and sync wrote it. The
//     owner may have set it off before the change, so it is kept off (the safe side).
//   - a row set off by the host command: tool-rule set writes updated_by "cli", the same as sync,
//     so only the moved updated time tells it apart. It is kept off.
//
// A row only synced, never changed, is asks. Known limit: if the owner's host set lands in the same
// RFC 3339 second as the first sight, it is read as never set and becomes asks.
func TestSchema25ChangedAndHostSetRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const first = "2026-12-01T00:00:00Z"
	const later = "2026-12-02T00:00:00Z"
	if _, err := st.UpsertTools(ctx, "srv", []ToolInput{
		{Name: "changed-after-sight", SchemaHash: "h1"},
		{Name: "host-set-off", SchemaHash: "h1"},
		{Name: "only-synced", SchemaHash: "h1"},
	}, first, "cli"); err != nil {
		t.Fatal(err)
	}
	// Schema 24 stored every row off. The changed row and the host-set row both moved their updated
	// time after first sight; the host-set row's writer is "cli", the same as sync.
	if _, err := st.db.Exec(`UPDATE tool_catalog SET rule = 'off', owner_off = 0, reviewed_hash = NULL WHERE server_id = 'srv'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE tool_catalog SET updated = ?, updated_by = 'cli' WHERE tool_name IN ('changed-after-sight', 'host-set-off')`, later); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`PRAGMA user_version = 24`); err != nil {
		t.Fatal(err)
	}
	st.Close()

	again, err := Open(path)
	if err != nil {
		t.Fatalf("a schema 24 database must open: %v", err)
	}
	defer again.Close()
	tools, err := again.ListTools(ctx, "srv")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Tool{}
	for _, tl := range tools {
		got[tl.Name] = tl
	}
	for _, name := range []string{"changed-after-sight", "host-set-off"} {
		if tl := got[name]; !tl.OwnerOff || tl.Rule != RuleOff {
			t.Fatalf("%s = owner-off %v, rule %q; want off, kept (updated moved after first sight)", name, tl.OwnerOff, tl.Rule)
		}
	}
	if tl := got["only-synced"]; tl.OwnerOff || tl.Rule != RuleAsks {
		t.Fatalf("only-synced = owner-off %v, rule %q; want asks", tl.OwnerOff, tl.Rule)
	}
}

// A row an import turned off, or that a person classed or marked reversible, was touched on purpose.
// It stays off even when the write fell in the same second as the first sight.
func TestSchema25KeepsImportedAndClassedRowsOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := st.UpsertTools(ctx, "srv", []ToolInput{
		{Name: "imported-off", SchemaHash: "h1"},
		{Name: "classed-send-off", SchemaHash: "h1"},
		{Name: "classed-read-off", SchemaHash: "h1"},
		{Name: "reversible-off", SchemaHash: "h1"},
	}, "2026-12-01T00:00:00Z", "cli"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE tool_catalog SET rule = 'off', owner_off = 0, reviewed_hash = NULL`,
		`UPDATE tool_catalog SET updated_by = 'agent_import' WHERE tool_name = 'imported-off'`,
		`UPDATE tool_catalog SET class = 'send' WHERE tool_name = 'classed-send-off'`,
		`UPDATE tool_catalog SET class = 'read' WHERE tool_name = 'classed-read-off'`,
		`UPDATE tool_catalog SET reversible = 1 WHERE tool_name = 'reversible-off'`,
		`PRAGMA user_version = 24`,
	} {
		if _, err := st.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()
	again, err := Open(path)
	if err != nil {
		t.Fatalf("a schema 24 database must open: %v", err)
	}
	defer again.Close()
	tools, err := again.ListTools(ctx, "srv")
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools {
		if !tl.OwnerOff || tl.Rule != RuleOff {
			t.Errorf("%s = owner-off %v, rule %q; want off, kept", tl.Name, tl.OwnerOff, tl.Rule)
		}
	}
}
