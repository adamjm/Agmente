package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"acpcode/gateway/internal/proposals"
)

// ErrStaleRoutine: the routine changed since the version being saved was worked out.
var ErrStaleRoutine = errors.New("the routine changed")

// SaveRoutineVersion writes a routine's definition and its new version in one transaction, so the
// definition can never be read beside an older rehearsed version. v.Version 1 creates the routine; a
// later one needs the current version to be v.Version-1 (ErrStaleRoutine). The routine is left off,
// with paused reason "edited" after version 1. Its files must already be on disk.
func (s *Store) SaveRoutineVersion(ctx context.Context, r Routine, v RoutineVersion) error {
	if r.ID == "" || v.Version < 1 || v.SHA256 == "" || !json.Valid([]byte(r.Schedule)) || !json.Valid([]byte(r.Limits)) {
		return errors.New("a routine id, a schedule, limits, a version and a digest are required")
	}
	for k, rule := range r.Narrow {
		if rule != RuleAsks && rule != RuleOff {
			return fmt.Errorf("a routine may only narrow a rule: %q must be asks or off", k)
		}
	}
	servers, err := json.Marshal(nonNilStrings(r.ServerIDs))
	if err != nil {
		return err
	}
	narrow, err := json.Marshal(nonNilMap(r.Narrow))
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if v.Version == 1 {
		_, err = tx.ExecContext(ctx,
			`INSERT INTO routines (id, name, enabled, schedule, timezone, runner, server_ids, narrow, limits, current_version, rehearsed_version, created, updated)
			 VALUES (?, ?, 0, ?, ?, ?, ?, ?, ?, 1, 0, ?, ?)`,
			r.ID, r.Name, r.Schedule, r.Timezone, r.Runner, string(servers), string(narrow), r.Limits, r.Created, r.Updated)
		if err != nil {
			return err
		}
	} else {
		res, err := tx.ExecContext(ctx,
			`UPDATE routines SET name = ?, enabled = 0, paused_reason = 'edited', schedule = ?, timezone = ?, runner = ?,
			   server_ids = ?, narrow = ?, limits = ?, current_version = ?, updated = ?
			 WHERE id = ? AND current_version = ?`,
			r.Name, r.Schedule, r.Timezone, r.Runner, string(servers), string(narrow), r.Limits, v.Version, r.Updated,
			r.ID, v.Version-1)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			return ErrStaleRoutine
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO routine_versions (routine_id, version, sha256, note, created) VALUES (?, ?, ?, ?, ?)`,
		r.ID, v.Version, v.SHA256, v.Note, v.Created); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteRoutine removes a routine's rows: its runs, its version hashes and the routine. In the same
// transaction its pending proposals are discarded, so none can be claimed afterwards. The routine's
// files are removed by the routines package. A missing routine is ErrNoRoutine. The caller refuses
// the delete while a run is open (D-143); this function does not check it.
func (s *Store) DeleteRoutine(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var found string
	err = tx.QueryRowContext(ctx, `SELECT id FROM routines WHERE id = ?`, id).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoRoutine
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE proposals SET state = ?, decided_by = 'routine_deleted', decided_at = ? WHERE routine_id = ? AND state = ?`,
		string(proposals.Discarded), formatProposalTime(time.Now()), id, string(proposals.Pending)); err != nil {
		return fmt.Errorf("delete routine: %w", err)
	}
	for _, q := range []string{
		`DELETE FROM run_notes WHERE routine_id = ?`,
		`DELETE FROM routine_runs WHERE routine_id = ?`,
		`DELETE FROM routine_versions WHERE routine_id = ?`,
		`DELETE FROM routines WHERE id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return fmt.Errorf("delete routine: %w", err)
		}
	}
	return tx.Commit()
}
