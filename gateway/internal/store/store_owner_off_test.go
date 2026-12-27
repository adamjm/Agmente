package store

import (
	"context"
	"path/filepath"
	"testing"
)

// The owner's rule write records whether the tool was set off (D-168): a coding session refuses an
// owner-off tool and holds one nobody set, so the two must read apart.
func TestSetToolRulesRecordsOwnerOff(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if _, err := st.UpsertTools(ctx, "srv", []ToolInput{{Name: "a", SchemaHash: "h1"}, {Name: "b", SchemaHash: "h1"}}, "t0", "gateway"); err != nil {
		t.Fatal(err)
	}
	rev, err := st.SourceRevision(ctx, "srv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetToolRules(ctx, "srv", rev, []RuleChange{{Name: "a", Rule: RuleOff}}, "t1", "owner"); err != nil {
		t.Fatal(err)
	}
	rev, _ = st.SourceRevision(ctx, "srv")
	if _, err := st.SetToolRules(ctx, "srv", rev, []RuleChange{{Name: "b", Rule: RuleAsks, ReviewedHash: "h1"}}, "t2", "owner"); err != nil {
		t.Fatal(err)
	}
	tools, err := st.ListTools(ctx, "srv")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Tool{}
	for _, tl := range tools {
		got[tl.Name] = tl
	}
	if !got["a"].OwnerOff || got["a"].ReviewedHash != "" {
		t.Fatalf("a: owner off %v, reviewed %q; want owner off and never reviewed", got["a"].OwnerOff, got["a"].ReviewedHash)
	}
	if got["b"].OwnerOff || got["b"].ReviewedHash != "h1" {
		t.Fatalf("b: owner off %v, reviewed %q; want asks, reviewed", got["b"].OwnerOff, got["b"].ReviewedHash)
	}
}

// Schema 23 marks an off tool as owner-set only when it carries a reviewed hash. An off tool with no
// review is held in a coding session, so the backfill leaves it unmarked (the safe side).
func TestSchema23BackfillsOwnerOffFromReviewedRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := st.UpsertTools(ctx, "srv", []ToolInput{{Name: "reviewed-off", SchemaHash: "h1"}, {Name: "plain-off", SchemaHash: "h1"}}, "t0", "gateway"); err != nil {
		t.Fatal(err)
	}
	// Both rows were set off by the owner before schema 23: the rule is off, and only one was reviewed.
	if _, err := st.db.Exec(`UPDATE tool_catalog SET rule = 'off', reviewed_hash = 'h1' WHERE tool_name = 'reviewed-off'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE tool_catalog SET rule = 'off' WHERE tool_name = 'plain-off'`); err != nil {
		t.Fatal(err)
	}
	// Put the database back to schema 22: drop the column and the version.
	if _, err := st.db.Exec(`ALTER TABLE tool_catalog DROP COLUMN owner_off`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`PRAGMA user_version = 22`); err != nil {
		t.Fatal(err)
	}
	st.Close()

	again, err := Open(path)
	if err != nil {
		t.Fatalf("a schema 22 database must open: %v", err)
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
	if !got["reviewed-off"].OwnerOff {
		t.Fatal("a reviewed off tool was not marked owner-set")
	}
	if got["plain-off"].OwnerOff || got["plain-off"].Rule != RuleAsks {
		t.Fatalf("an unreviewed off row with no owner write was marked owner-set (%+v); it should follow the new rule", got["plain-off"])
	}
}
