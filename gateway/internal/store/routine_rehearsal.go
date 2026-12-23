package store

import (
	"context"
	"errors"
	"fmt"
)

// MarkRehearsed records that a routine's version passed a rehearsal that ended done (D-144). It
// sets routines.rehearsed_version and the version's rehearsed_at. A version that does not exist is
// an error and changes nothing. The routine's enabled state is not changed here: a rehearsal of an
// older version does not make the current one rehearsed, because the caller compares the two.
func (s *Store) MarkRehearsed(ctx context.Context, routineID string, version int64, at string) error {
	if routineID == "" || version < 1 || at == "" {
		return errors.New("a routine, a version and a time are required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx,
		`UPDATE routine_versions SET rehearsed_at = ? WHERE routine_id = ? AND version = ?`, at, routineID, version)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return fmt.Errorf("%w: routine %q has no version %d", ErrNoRoutine, routineID, version)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE routines SET rehearsed_version = MAX(rehearsed_version, ?) WHERE id = ?`, version, routineID); err != nil {
		return err
	}
	return tx.Commit()
}

// IsRunSession reports whether a session was started by a routine run or rehearsal.
func (s *Store) IsRunSession(ctx context.Context, sessionID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM routine_runs WHERE session_id = ?`, sessionID).Scan(&n)
	return n > 0, err
}
