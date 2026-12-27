package store

import "context"

// schemaV15 adds the cache of the productivity area's records (docs/design/productivity-area-plan.md,
// 4.1 and 4.2): the events and tasks mapped from the gateway's MCP servers, and one source row per
// server and kind that says when it was last read and whether that read worked. Message items are
// not stored yet.
var schemaV15 = []string{
	`CREATE TABLE items (
		server_id TEXT NOT NULL,
		kind TEXT NOT NULL CHECK (kind IN ('event', 'task', 'message')),
		item_id TEXT NOT NULL,
		data TEXT NOT NULL,
		fetched_at TEXT NOT NULL,
		PRIMARY KEY (server_id, kind, item_id)
	) WITHOUT ROWID`,
	`CREATE TABLE item_sources (
		server_id TEXT NOT NULL,
		kind TEXT NOT NULL CHECK (kind IN ('event', 'task', 'message')),
		fetched_at TEXT NOT NULL DEFAULT '',
		checked TEXT NOT NULL DEFAULT '',
		ok INTEGER NOT NULL DEFAULT 0,
		error_code TEXT NOT NULL DEFAULT '',
		truncated INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (server_id, kind)
	) WITHOUT ROWID`,
}

// Item is one cached record. Data is the normalised record as JSON; the agenda package decodes it.
type Item struct {
	ServerID  string
	Kind      string // event, task or message
	ItemID    string
	Data      string
	FetchedAt string
}

// ItemSource is the last read of one server's kind. FetchedAt is the last read that worked (the
// cached rows are from then); Checked is the last attempt. OK and ErrorCode describe the attempt.
type ItemSource struct {
	ServerID  string
	Kind      string
	FetchedAt string
	Checked   string
	OK        bool
	ErrorCode string
	Truncated bool
}

// ReplaceItems stores a successful read: the server's rows of that kind are replaced by items, and
// the source row records the read. Rows with the same id in one read keep the first. It runs in one
// transaction, so a reader never sees a half replaced kind.
func (s *Store) ReplaceItems(ctx context.Context, src ItemSource, items []Item) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM items WHERE server_id = ? AND kind = ?`, src.ServerID, src.Kind); err != nil {
		return err
	}
	for _, it := range items {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO items (server_id, kind, item_id, data, fetched_at) VALUES (?, ?, ?, ?, ?)`,
			src.ServerID, src.Kind, it.ItemID, it.Data, src.FetchedAt); err != nil {
			return err
		}
	}
	// A note whose item this read no longer returns goes with the item (run_notes.go).
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM run_notes WHERE server_id = ? AND item_kind = ? AND item_id NOT IN
		   (SELECT item_id FROM items WHERE server_id = ? AND kind = ?)`,
		src.ServerID, src.Kind, src.ServerID, src.Kind); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO item_sources (server_id, kind, fetched_at, checked, ok, error_code, truncated) VALUES (?, ?, ?, ?, 1, '', ?)
		 ON CONFLICT (server_id, kind) DO UPDATE SET fetched_at = excluded.fetched_at, checked = excluded.checked,
		   ok = 1, error_code = '', truncated = excluded.truncated`,
		src.ServerID, src.Kind, src.FetchedAt, src.Checked, boolInt(src.Truncated)); err != nil {
		return err
	}
	return tx.Commit()
}

// MarkItemSourceFailed records a read that did not work. The cached rows are kept, so the screens can
// show them with their age. code is a fixed word, never upstream text.
func (s *Store) MarkItemSourceFailed(ctx context.Context, serverID, kind, checked, code string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO item_sources (server_id, kind, fetched_at, checked, ok, error_code, truncated) VALUES (?, ?, '', ?, 0, ?, 0)
		 ON CONFLICT (server_id, kind) DO UPDATE SET checked = excluded.checked, ok = 0, error_code = excluded.error_code`,
		serverID, kind, checked, code)
	return err
}

// SetItemData rewrites one cached record. A record that is not there is not added.
func (s *Store) SetItemData(ctx context.Context, serverID, kind, itemID, data string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE items SET data = ? WHERE server_id = ? AND kind = ? AND item_id = ?`,
		data, serverID, kind, itemID)
	return err
}

// ListItems returns the cached records of one kind, across servers, in id order per server.
func (s *Store) ListItems(ctx context.Context, kind string) ([]Item, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT server_id, kind, item_id, data, fetched_at FROM items WHERE kind = ? ORDER BY server_id, item_id`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Item{}
	for rows.Next() {
		var it Item
		if err := rows.Scan(&it.ServerID, &it.Kind, &it.ItemID, &it.Data, &it.FetchedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ListItemSources returns every source row, by server and kind.
func (s *Store) ListItemSources(ctx context.Context) ([]ItemSource, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT server_id, kind, fetched_at, checked, ok, error_code, truncated FROM item_sources ORDER BY server_id, kind`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ItemSource{}
	for rows.Next() {
		var src ItemSource
		var ok, truncated int
		if err := rows.Scan(&src.ServerID, &src.Kind, &src.FetchedAt, &src.Checked, &ok, &src.ErrorCode, &truncated); err != nil {
			return nil, err
		}
		src.OK = ok == 1
		src.Truncated = truncated == 1
		out = append(out, src)
	}
	return out, rows.Err()
}

// ItemSourceOf returns one server's source row for a kind, or nil when it was never read.
func (s *Store) ItemSourceOf(ctx context.Context, serverID, kind string) (*ItemSource, error) {
	list, err := s.ListItemSources(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ServerID == serverID && list[i].Kind == kind {
			return &list[i], nil
		}
	}
	return nil, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ClearItemsOfKind removes one server's cached records of a kind, its source row, and the notes on
// those records. It is what a source clear does: the server is no longer read for that kind. One
// transaction, so a reader never sees the records without their source.
func (s *Store) ClearItemsOfKind(ctx context.Context, serverID, kind string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, stmt := range []string{
		`DELETE FROM run_notes WHERE server_id = ? AND item_kind = ?`,
		`DELETE FROM items WHERE server_id = ? AND kind = ?`,
		`DELETE FROM item_sources WHERE server_id = ? AND kind = ?`,
	} {
		if _, err := tx.ExecContext(ctx, stmt, serverID, kind); err != nil {
			return err
		}
	}
	return tx.Commit()
}
