package store

// Run notes (gateway_note, docs/design/productivity-area-plan.md, plan 12.3, D-145). A routine run
// attaches a short plain-text note to a cached item. The note is the assistant's, shown as such. It
// is removed with its item (a refresh that no longer returns the item, or a server removal) and with
// its run (the run's retention, retention.go). No note causes an upstream call.

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// schemaV17 adds the notes a routine run attaches to cached items. An item is named by its server,
// kind and id, the same key as the items table; no foreign key, so a note can be checked against
// the cache in one query.
var schemaV17 = []string{
	`CREATE TABLE run_notes (
		id INTEGER PRIMARY KEY,
		run_id TEXT NOT NULL,
		routine_id TEXT NOT NULL,
		server_id TEXT NOT NULL,
		item_kind TEXT NOT NULL,
		item_id TEXT NOT NULL,
		note TEXT NOT NULL,
		created TEXT NOT NULL
	)`,
	`CREATE INDEX run_notes_item ON run_notes (server_id, item_kind, item_id)`,
	`CREATE INDEX run_notes_run ON run_notes (run_id)`,
}

// schemaV20 marks a note the agent wrote as "missing" preparation (gateway_note kind "missing"). The
// flag is "" for an ordinary note. A missing note is stored beside the ordinary ones and kept apart
// from them when the phone reads notes.
var schemaV20 = []string{
	`ALTER TABLE run_notes ADD COLUMN flag TEXT NOT NULL DEFAULT ''`,
}

// RunNote is one stored note.
type RunNote struct {
	ID        int64
	RunID     string
	RoutineID string
	ServerID  string
	ItemKind  string
	ItemID    string
	Note      string
	Created   string
	Flag      string // "" for an ordinary note, "missing" for missing preparation (schema 20)
}

// FlagMissing is the flag of a note that says preparation is missing for an item.
const FlagMissing = "missing"

// AddRunNote stores n unless the run already has maxPerRun notes. The count and the insert run in one
// transaction, so two notes of one run cannot both take the last place. It reports false, and writes
// nothing, when the run is full.
func (s *Store) AddRunNote(ctx context.Context, n RunNote, maxPerRun int) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM run_notes WHERE run_id = ?`, n.RunID).Scan(&count); err != nil {
		return false, err
	}
	if count >= maxPerRun {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO run_notes (run_id, routine_id, server_id, item_kind, item_id, note, created, flag) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		n.RunID, n.RoutineID, n.ServerID, n.ItemKind, n.ItemID, n.Note, n.Created, n.Flag); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// ListRunNotes returns the notes of one kind, of one server or of every server when serverID is
// empty, oldest first, so a later note of one item comes last and wins when the caller keeps one note
// per item.
func (s *Store) ListRunNotes(ctx context.Context, serverID, kind string) ([]RunNote, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, run_id, routine_id, server_id, item_kind, item_id, note, created, flag FROM run_notes
		 WHERE item_kind = ? AND (? = '' OR server_id = ?) ORDER BY id`, kind, serverID, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunNote
	for rows.Next() {
		var n RunNote
		if err := rows.Scan(&n.ID, &n.RunID, &n.RoutineID, &n.ServerID, &n.ItemKind, &n.ItemID, &n.Note, &n.Created, &n.Flag); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// GetRunNote returns one note by its id, or nil when there is none.
func (s *Store) GetRunNote(ctx context.Context, id int64) (*RunNote, error) {
	var n RunNote
	err := s.db.QueryRowContext(ctx,
		`SELECT id, run_id, routine_id, server_id, item_kind, item_id, note, created, flag FROM run_notes WHERE id = ?`, id).
		Scan(&n.ID, &n.RunID, &n.RoutineID, &n.ServerID, &n.ItemKind, &n.ItemID, &n.Note, &n.Created, &n.Flag)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &n, nil
}

// DeleteRunNotesOfRunsEndedBefore removes the notes of every run that ended before cutoff. A run
// still open keeps its notes. A time that cannot be read keeps them.
func (s *Store) DeleteRunNotesOfRunsEndedBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, COALESCE(ended, '') FROM routine_runs WHERE ended IS NOT NULL`)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id, ended string
		if err := rows.Scan(&id, &ended); err != nil {
			rows.Close()
			return 0, err
		}
		if olderThan(ended, cutoff) {
			ids = append(ids, id)
		}
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	var total int64
	for _, id := range ids {
		res, err := s.db.ExecContext(ctx, `DELETE FROM run_notes WHERE run_id = ?`, id)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}
