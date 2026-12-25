package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// schemaV24 holds the probe records of the productivity workspace's harnesses (D-164, FR-103). A
// record is one probe of one runner: the command and binary it ran, and each cell's result. Old
// records stay; the gateway reads only the newest for a runner. The statements are idempotent, so a
// database whose user_version was lowered (the store's downgrade tests) migrates again.
var schemaV24 = []string{
	`CREATE TABLE IF NOT EXISTS harness_records (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		runner TEXT NOT NULL,
		harness TEXT NOT NULL,
		command_hash TEXT NOT NULL,
		binary_path TEXT NOT NULL,
		binary_size INTEGER NOT NULL,
		binary_mtime INTEGER NOT NULL,
		adapter_version TEXT NOT NULL,
		cells TEXT NOT NULL,
		probed TEXT NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS harness_records_runner ON harness_records(runner, id)`,
}

// HarnessRecord is one stored probe. Cells is JSON: {"cell": "pass"|"fail"}.
type HarnessRecord struct {
	ID             int64
	Runner         string
	Harness        string
	CommandHash    string
	BinaryPath     string
	BinarySize     int64
	BinaryMtime    int64
	AdapterVersion string
	Cells          string
	Probed         string
}

// PutHarnessRecord stores a probe and returns its id.
func (s *Store) PutHarnessRecord(ctx context.Context, r HarnessRecord) (int64, error) {
	if r.Runner == "" || r.Harness == "" || r.Cells == "" {
		return 0, errors.New("a harness record needs a runner, a harness and its cells")
	}
	if r.Probed == "" {
		r.Probed = time.Now().UTC().Format(time.RFC3339Nano)
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO harness_records
		(runner, harness, command_hash, binary_path, binary_size, binary_mtime, adapter_version, cells, probed)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Runner, r.Harness, r.CommandHash, r.BinaryPath, r.BinarySize, r.BinaryMtime, r.AdapterVersion, r.Cells, r.Probed)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// LatestHarnessRecord returns the newest probe of a runner, or nil when there is none.
func (s *Store) LatestHarnessRecord(ctx context.Context, runner string) (*HarnessRecord, error) {
	var r HarnessRecord
	err := s.db.QueryRowContext(ctx, `SELECT id, runner, harness, command_hash, binary_path, binary_size,
		binary_mtime, adapter_version, cells, probed FROM harness_records WHERE runner = ? ORDER BY id DESC LIMIT 1`, runner).
		Scan(&r.ID, &r.Runner, &r.Harness, &r.CommandHash, &r.BinaryPath, &r.BinarySize, &r.BinaryMtime, &r.AdapterVersion, &r.Cells, &r.Probed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// HarnessRecords lists every probe of a runner, newest first.
func (s *Store) HarnessRecords(ctx context.Context, runner string) ([]HarnessRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, runner, harness, command_hash, binary_path, binary_size,
		binary_mtime, adapter_version, cells, probed FROM harness_records WHERE runner = ? ORDER BY id DESC`, runner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HarnessRecord
	for rows.Next() {
		var r HarnessRecord
		if err := rows.Scan(&r.ID, &r.Runner, &r.Harness, &r.CommandHash, &r.BinaryPath, &r.BinarySize, &r.BinaryMtime, &r.AdapterVersion, &r.Cells, &r.Probed); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
