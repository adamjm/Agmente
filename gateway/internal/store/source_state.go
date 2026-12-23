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
