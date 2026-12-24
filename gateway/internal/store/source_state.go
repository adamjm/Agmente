package store

import (
	"context"
	"database/sql"
	"errors"
)

// SourceState is whether a gateway MCP server answered when it was last checked: "ok", "offline", or
// "unknown" when no check is recorded. since is when that state began, "" when not recorded.
func (s *Store) SourceState(ctx context.Context, serverID string) (state, since string, err error) {
	var reachable sql.NullInt64
	err = s.db.QueryRowContext(ctx, `SELECT reachable, COALESCE(since, '') FROM tool_sources WHERE server_id = ?`, serverID).Scan(&reachable, &since)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "unknown", "", nil
	case err != nil:
		return "", "", err
	case !reachable.Valid:
		return "unknown", "", nil
	case reachable.Int64 == 1:
		return "ok", since, nil
	default:
		return "offline", since, nil
	}
}

// ClearSourceHealth makes a server's state unknown again. Rules, tools and the revision are not touched.
func (s *Store) ClearSourceHealth(ctx context.Context, serverID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE tool_sources SET reachable = NULL, error_code = NULL, since = NULL, checked = NULL
		WHERE server_id = ?`, serverID)
	return err
}

// SetSourceHealth records one check of a gateway server (productivity-area-plan, health). reachable
// is whether it answered initialize and tools/list; code is the fixed error word when it did not
// ("" when it did). since moves only when the reachable state changes, so it is the time the
// current state began. Rules, tools and the revision are not touched.
func (s *Store) SetSourceHealth(ctx context.Context, serverID string, reachable bool, code, checked string) error {
	r := int64(0)
	if reachable {
		r = 1
	}
	var errCode any
	if code != "" {
		errCode = code
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO tool_sources (server_id, reachable, error_code, since, checked)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(server_id) DO UPDATE SET
			since = CASE WHEN tool_sources.reachable IS excluded.reachable THEN tool_sources.since ELSE excluded.since END,
			reachable = excluded.reachable,
			error_code = excluded.error_code,
			checked = excluded.checked`, serverID, r, errCode, checked, checked)
	return err
}
