package store

import "context"

// TurnSpan is one turn of a session: the time its turn_started was logged and the time of its
// turn_ended. End is "" while no turn_ended has been logged for it. Times are as logged (D-166).
type TurnSpan struct {
	Turn  int
	Start string
	End   string
}

// TurnSpans returns the turns of a session, oldest first. It reads only the turn_started and
// turn_ended events of that session, not its whole log (D-166). A turn_ended closes the newest turn
// that is still open; one with no open turn is ignored.
func (s *Store) TurnSpans(ctx context.Context, sessionID string) ([]TurnSpan, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT kind, ts FROM events WHERE session_id = ? AND kind IN ('turn_started', 'turn_ended') ORDER BY seq`,
		sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var spans []TurnSpan
	for rows.Next() {
		var kind, ts string
		if err := rows.Scan(&kind, &ts); err != nil {
			return nil, err
		}
		switch kind {
		case "turn_started":
			spans = append(spans, TurnSpan{Turn: len(spans) + 1, Start: ts})
		case "turn_ended":
			if n := len(spans); n > 0 && spans[n-1].End == "" {
				spans[n-1].End = ts
			}
		}
	}
	return spans, rows.Err()
}
