package store

import (
	"context"
	"database/sql"
	"errors"
)

// The gateway's own task list (docs/design/simplify-build-plan.md section 6, D-180). Tasks work with no
// MCP server: they are kept here. Schema 27 adds the table. A task is open until it is done; a done task
// is removed 30 days after it was finished. The client id is unique, so a resend of one add cannot make
// a second task even if the act record were lost.

// schemaV27 adds the own task table.
var schemaV27 = []string{
	// IF NOT EXISTS, as the other late tables do (tool_marks, ask_sessions): the migration tests roll a
	// database back to an older version by hand and migrate it again, and the table may still be there.
	`CREATE TABLE IF NOT EXISTS own_tasks (
		id TEXT PRIMARY KEY,
		title TEXT NOT NULL,
		due TEXT,
		done_at TEXT,
		created TEXT NOT NULL,
		updated TEXT NOT NULL,
		client_id TEXT
	) WITHOUT ROWID`,
	`CREATE UNIQUE INDEX IF NOT EXISTS own_tasks_client ON own_tasks(client_id) WHERE client_id IS NOT NULL`,
	`CREATE INDEX IF NOT EXISTS own_tasks_done ON own_tasks(done_at)`,
}

// OwnTaskLimit is the most open tasks the gateway's own list holds (D-180).
const OwnTaskLimit = 5000

// ErrOwnTasksFull is returned by AddOwnTask when the list already holds OwnTaskLimit open tasks.
var ErrOwnTasksFull = errors.New("the task list is full")

// OwnTask is one task of the gateway's own list. Due is a calendar date (YYYY-MM-DD) or "". DoneAt is
// an UTC time in the store's fixed-width form, or "" while the task is open.
type OwnTask struct {
	ID       string
	Title    string
	Due      string
	DoneAt   string
	Created  string
	Updated  string
	ClientID string
}

// AddOwnTask stores a new open task. It refuses, with ErrOwnTasksFull, when the list is full. The count
// and the insert run in one transaction, so two adds at once cannot pass the limit together.
func (s *Store) AddOwnTask(ctx context.Context, t OwnTask) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var open int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM own_tasks WHERE done_at IS NULL`).Scan(&open); err != nil {
		return err
	}
	if open >= OwnTaskLimit {
		return ErrOwnTasksFull
	}
	var client any
	if t.ClientID != "" {
		client = t.ClientID
	}
	var due any
	if t.Due != "" {
		due = t.Due
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO own_tasks (id, title, due, done_at, created, updated, client_id) VALUES (?, ?, ?, NULL, ?, ?, ?)`,
		t.ID, t.Title, due, t.Created, t.Updated, client); err != nil {
		return err
	}
	return tx.Commit()
}

// OwnTaskOf returns the task with this id, or nil.
func (s *Store) OwnTaskOf(ctx context.Context, id string) (*OwnTask, error) {
	var t OwnTask
	var due, done, client sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT id, title, due, done_at, created, updated, client_id FROM own_tasks WHERE id = ?`, id).
		Scan(&t.ID, &t.Title, &due, &done, &t.Created, &t.Updated, &client)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t.Due, t.DoneAt, t.ClientID = due.String, done.String, client.String
	return &t, nil
}

// OwnTasks returns every task of the list, open ones first, then by due date and creation.
func (s *Store) OwnTasks(ctx context.Context) ([]OwnTask, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, title, due, done_at, created, updated, client_id FROM own_tasks
		 ORDER BY done_at IS NOT NULL, due IS NULL, due, created, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OwnTask{}
	for rows.Next() {
		var t OwnTask
		var due, done, client sql.NullString
		if err := rows.Scan(&t.ID, &t.Title, &due, &done, &t.Created, &t.Updated, &client); err != nil {
			return nil, err
		}
		t.Due, t.DoneAt, t.ClientID = due.String, done.String, client.String
		out = append(out, t)
	}
	return out, rows.Err()
}

// SetOwnTaskDone finishes a task (done true) or reopens it (done false). Finishing a task that is
// already finished keeps its first time. It reports whether the task exists.
func (s *Store) SetOwnTaskDone(ctx context.Context, id, at string, done bool) (bool, error) {
	var res sql.Result
	var err error
	if done {
		res, err = s.db.ExecContext(ctx,
			`UPDATE own_tasks SET done_at = ?, updated = ? WHERE id = ? AND done_at IS NULL`, at, at, id)
	} else {
		res, err = s.db.ExecContext(ctx,
			`UPDATE own_tasks SET done_at = NULL, updated = ? WHERE id = ? AND done_at IS NOT NULL`, at, id)
	}
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return true, nil
	}
	t, err := s.OwnTaskOf(ctx, id)
	return t != nil, err
}

// PruneOwnTasks removes the done tasks finished before the given time (same form as DoneAt). It returns
// how many it removed. Open tasks are never removed.
func (s *Store) PruneOwnTasks(ctx context.Context, before string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM own_tasks WHERE done_at IS NOT NULL AND done_at < ?`, before)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CountOpenOwnTasks returns how many tasks of the list are open.
func (s *Store) CountOpenOwnTasks(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM own_tasks WHERE done_at IS NULL`).Scan(&n)
	return n, err
}
