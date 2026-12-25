package store

import (
	"context"
	"database/sql"
	"testing"
)

// dropItems takes the schema 15 and 16 tables off, for a test that rebuilds an older shape.
func dropItems(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, q := range []string{`DROP TABLE IF EXISTS run_notes`, `DROP TABLE IF EXISTS act_claims`, `DROP TABLE IF EXISTS item_sources`, `DROP TABLE IF EXISTS items`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
}

func itemsSource(server, kind, at string, ok bool) ItemSource {
	return ItemSource{ServerID: server, Kind: kind, FetchedAt: at, Checked: at, OK: ok}
}

// Items are replaced per server and kind, kept when a refresh fails, and removed with the server
// (productivity plan 4.1, v15; docs/design/productivity-area-plan.md 13.2).
func TestReplaceItemsAndSources(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	srv := "0123456789abcdef0123456789abcdef"
	first := []Item{{ServerID: srv, Kind: "event", ItemID: "e1", Data: `{"ID":"e1"}`}, {ServerID: srv, Kind: "event", ItemID: "e2", Data: `{"ID":"e2"}`}}
	if err := s.ReplaceItems(ctx, itemsSource(srv, "event", "2026-12-24T07:00:00Z", true), first); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListItems(ctx, "event")
	if err != nil || len(got) != 2 {
		t.Fatalf("items = %+v, %v", got, err)
	}
	// A failed refresh keeps the rows and records the error word.
	if err := s.MarkItemSourceFailed(ctx, srv, "event", "2026-12-24T08:00:00Z", "no_reply"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ListItems(ctx, "event")
	if len(got) != 2 {
		t.Fatalf("a failed refresh must keep the cached rows, got %d", len(got))
	}
	srcs, err := s.ListItemSources(ctx)
	if err != nil || len(srcs) != 1 || srcs[0].OK || srcs[0].ErrorCode != "no_reply" || srcs[0].FetchedAt != "2026-12-24T07:00:00Z" {
		t.Fatalf("sources = %+v, %v", srcs, err)
	}
	// A good refresh replaces the rows.
	if err := s.ReplaceItems(ctx, itemsSource(srv, "event", "2026-12-24T09:00:00Z", true), []Item{{ServerID: srv, Kind: "event", ItemID: "e3", Data: `{}`}}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ListItems(ctx, "event")
	if len(got) != 1 || got[0].ItemID != "e3" {
		t.Fatalf("after replace = %+v", got)
	}
	// Forgetting a server removes its items and sources, and nothing of another server.
	other := "fedcba9876543210fedcba9876543210"
	if err := s.ReplaceItems(ctx, itemsSource(other, "task", "2026-12-24T09:00:00Z", true), []Item{{ServerID: other, Kind: "task", ItemID: "t1", Data: `{}`}}); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetServer(ctx, srv); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ListItems(ctx, "event"); len(got) != 0 {
		t.Fatalf("items of a removed server remain: %+v", got)
	}
	if got, _ := s.ListItems(ctx, "task"); len(got) != 1 {
		t.Fatalf("another server's items were removed: %+v", got)
	}
	if srcs, _ := s.ListItemSources(ctx); len(srcs) != 1 || srcs[0].ServerID != other {
		t.Fatalf("sources after forget = %+v", srcs)
	}
}

// TestMigrateV15: a schema 14 database opens, gains the item tables, and keeps its data.
func TestMigrateV15(t *testing.T) {
	s, path := open(t)
	dropReversible(t, s.db)
	ctx := context.Background()
	if _, err := s.db.Exec(`DROP TABLE IF EXISTS run_notes`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE act_claims`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE item_sources`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE items`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE device_key_nonces`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE device_keys`); err != nil {
		t.Fatal(err)
	}
	dropOwnerOff(t, s.db)
	if _, err := s.db.Exec(`PRAGMA user_version = 14`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	again, err := Open(path)
	if err != nil {
		t.Fatalf("a schema 14 database must open: %v", err)
	}
	defer again.Close()
	var version, n int
	if err := again.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 24 {
		t.Fatalf("schema version = %d, %v; want 24", version, err)
	}
	for _, name := range []string{"items", "item_sources"} {
		if err := again.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n); err != nil || n != 1 {
			t.Fatalf("%s table count = %d, %v", name, n, err)
		}
	}
	if err := again.ReplaceItems(ctx, itemsSource("0123456789abcdef0123456789abcdef", "event", "2026-12-24T07:00:00Z", true), nil); err != nil {
		t.Fatalf("the migrated tables must accept a refresh: %v", err)
	}
}

// dropReversible takes schema 18's tool_catalog.reversible column off, for a test that rebuilds a
// database from before it. Without this a rebuilt schema would add the column twice.
func dropReversible(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(`ALTER TABLE tool_catalog DROP COLUMN reversible`); err != nil {
		t.Fatal(err)
	}
}
