package store

import "context"

// SessionHasOpenProposal reports whether a proposal of the session is pending or executing. The
// event retention sweep keeps such a session: an approval the owner has not answered is still owed.
func (s *Store) SessionHasOpenProposal(ctx context.Context, sessionID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM proposals WHERE session_id = ? AND state IN ('pending', 'executing')`, sessionID).Scan(&n)
	return n > 0, err
}
