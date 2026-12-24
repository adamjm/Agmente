package store

// Retention reads and deletes for the productivity area (plan 15.5, NFR-20, D-148). Each call is one
// statement or one transaction. Sessions are deleted only by ExpireRunSession, which checks what may
// not be touched.

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"acpcode/gateway/internal/proposals"
)

// RunSessionsEndedBefore returns the session ids of done or failed routine runs and rehearsals that
// ended before the cutoff. A run in any other state is never listed. A run whose end time does not
// parse, or is the zero time, is skipped, so an unreadable row is kept. The list is only a list of
// candidates: ExpireRunSession decides.
func (s *Store) RunSessionsEndedBefore(ctx context.Context, cutoff time.Time) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT session_id, COALESCE(ended, '') FROM routine_runs
		 WHERE state IN (?, ?) AND session_id IS NOT NULL AND session_id <> ''`, RunDone, RunFailed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var sid, ended string
		if err := rows.Scan(&sid, &ended); err != nil {
			return nil, err
		}
		if olderThan(ended, cutoff) {
			out = append(out, sid)
		}
	}
	return out, rows.Err()
}

// olderThan reports whether a stored time is readable, not the zero time, and before the cutoff.
func olderThan(stored string, cutoff time.Time) bool {
	t, err := time.Parse(time.RFC3339Nano, stored)
	return err == nil && !t.IsZero() && t.Before(cutoff)
}

// ExpireRunSession deletes a routine run's session if, in one transaction, all of this holds: every
// run with this session is done or failed and ended before the cutoff; the session was last used
// (recorded, loaded, resumed, or given an event) before the cutoff, so a run the owner continued is
// kept for the same time after its last use; and no proposal of it is pending or executing. The run
// rows are kept and no longer name the session, so no list offers to open it. A time that cannot be
// read keeps the session.
func (s *Store) ExpireRunSession(ctx context.Context, sessionID string, cutoff time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `SELECT state, COALESCE(ended, '') FROM routine_runs WHERE session_id = ?`, sessionID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	runs := 0
	for rows.Next() {
		var state, ended string
		if err := rows.Scan(&state, &ended); err != nil {
			return false, err
		}
		if (state != RunDone && state != RunFailed) || !olderThan(ended, cutoff) {
			return false, nil
		}
		runs++
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	_ = rows.Close()
	if runs == 0 {
		return false, nil // not a run's session
	}

	var lastUse, lastEvent string
	err = tx.QueryRowContext(ctx,
		`SELECT last_activity, COALESCE((SELECT ts FROM events e WHERE e.session_id = s.session_id ORDER BY seq DESC LIMIT 1), '')
		 FROM sessions s WHERE session_id = ?`, sessionID).Scan(&lastUse, &lastEvent)
	exists := !errors.Is(err, sql.ErrNoRows)
	if err != nil && exists {
		return false, err
	}
	if exists {
		if !olderThan(lastUse, cutoff) || (lastEvent != "" && !olderThan(lastEvent, cutoff)) {
			return false, nil
		}
		var open int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM proposals WHERE session_id = ? AND state IN (?, ?)`,
			sessionID, string(proposals.Pending), string(proposals.Executing)).Scan(&open); err != nil {
			return false, err
		}
		if open > 0 {
			return false, nil
		}
		if err := deleteSessionRows(ctx, tx, sessionID); err != nil {
			return false, err
		}
	}
	// Also for a session already deleted by the owner: the run stops naming it.
	if _, err := tx.ExecContext(ctx, `UPDATE routine_runs SET session_id = NULL WHERE session_id = ?`, sessionID); err != nil {
		return false, err
	}
	return exists, tx.Commit()
}

// ItemServerIDs lists every server id that has cached items or a source row.
func (s *Store) ItemServerIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT server_id FROM items UNION SELECT server_id FROM item_sources ORDER BY server_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// DeleteServerItems removes the cached records and source rows of one server (D-155). It leaves its
// tool catalogue and rules alone; those belong to the server's registration.
func (s *Store) DeleteServerItems(ctx context.Context, serverID string) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM items WHERE server_id = ?`, serverID)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM item_sources WHERE server_id = ?`, serverID); err != nil {
		return 0, err
	}
	// The notes of the server's items go with them (gateway_note, run_notes.go).
	if _, err := tx.ExecContext(ctx, `DELETE FROM run_notes WHERE server_id = ?`, serverID); err != nil {
		return 0, err
	}
	return n, tx.Commit()
}
