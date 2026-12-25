package store

import (
	"database/sql"
	"testing"
)

// dropOwnerOff reverses schema 23 (tool_catalog.owner_off) in a test that simulates an older
// database, when the column exists. A database from before schema 3 has no tool_catalog at all.
func dropOwnerOff(t *testing.T, db *sql.DB) {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('tool_catalog') WHERE name = 'owner_off'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		return
	}
	if _, err := db.Exec(`ALTER TABLE tool_catalog DROP COLUMN owner_off`); err != nil {
		t.Fatal(err)
	}
}
