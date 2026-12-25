package store

import (
	"context"
)

// Reads for the tail subscribe (docs/design/goals-build-plan.md, phase 23). Each query is bounded
// by an index on (session_id, seq) or on a partial kind, so none reads a whole session.

// TurnStartSeqs returns the seqs of the last n turn_started events of a session, oldest first.
// Fewer come back when the session has fewer turns. It reads the partial index events_turn_started.
func (s *Store) TurnStartSeqs(ctx context.Context, sessionID string, n int) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT seq FROM events WHERE session_id = ? AND kind = 'turn_started' ORDER BY seq DESC LIMIT ?`,
		sessionID, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var seq int64
		if err := rows.Scan(&seq); err != nil {
			return nil, err
		}
		out = append([]int64{seq}, out...) // oldest first
	}
	return out, rows.Err()
}

// TurnStartsBefore counts the turn_started events of a session with a seq below seq. It is the
// number of turns the session had before that point, so turn numbers stay right in a tail replay.
func (s *Store) TurnStartsBefore(ctx context.Context, sessionID string, seq int64) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM events WHERE session_id = ? AND kind = 'turn_started' AND seq < ?`,
		sessionID, seq).Scan(&n)
	return n, err
}

// EventsBefore returns up to limit events of a session with a seq below before, newest first.
// It reads backwards from the key, so it touches only the rows it returns.
func (s *Store) EventsBefore(ctx context.Context, sessionID string, before int64, limit int) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT seq, ts, kind, message FROM events WHERE session_id = ? AND seq < ? ORDER BY seq DESC LIMIT ?`,
		sessionID, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e := Event{SessionID: sessionID}
		if err := rows.Scan(&e.Seq, &e.TS, &e.Kind, &e.Message); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
