package store

import "context"

// MarkAskSession records that the session's writes are always held for the owner. It is never unset.
func (s *Store) MarkAskSession(ctx context.Context, sessionID string) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO ask_sessions (session_id) VALUES (?)`, sessionID)
	return err
}

// IsAskSession reports whether MarkAskSession was called for the session.
func (s *Store) IsAskSession(ctx context.Context, sessionID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ask_sessions WHERE session_id = ?`, sessionID).Scan(&n)
	return n > 0, err
}
