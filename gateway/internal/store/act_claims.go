package store

import (
	"context"
	"database/sql"
	"errors"
)

// schemaV16 adds the record of the productivity act calls (docs/design/productivity-area-plan.md,
// 13.4; D-155). A clientId is claimed before its one upstream call, and the outcome is stored when
// the call ends. A claim with no outcome means the gateway stopped during the call: the server may
// or may not have acted, so the gateway reports no_reply and never calls again for that clientId.
var schemaV16 = []string{
	`CREATE TABLE act_claims (
		client_id TEXT PRIMARY KEY,
		request TEXT NOT NULL,
		state TEXT NOT NULL CHECK (state IN ('claimed', 'done')),
		created TEXT NOT NULL,
		finished TEXT NOT NULL DEFAULT '',
		ok INTEGER NOT NULL DEFAULT 0,
		result TEXT NOT NULL DEFAULT ''
	) WITHOUT ROWID`,
}

// ActRecord is the stored state of one clientId. Done is false for a claim with no outcome. For a
// finished act, Result is the JSON the call answered with (OK) or the JSON error it ended with.
type ActRecord struct {
	ClientID string
	Request  string // digest of who asked for what; a clientId belongs to one request
	Done     bool
	OK       bool
	Result   string
}

// ClaimAct records that clientID's call is about to be made. It reports false, and changes nothing,
// when the clientId already has a record.
func (s *Store) ClaimAct(ctx context.Context, clientID, request, created string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO act_claims (client_id, request, state, created) VALUES (?, ?, 'claimed', ?)`, clientID, request, created)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// FinishAct stores the outcome of a claimed clientID. It changes nothing for a clientId that has no
// claim.
func (s *Store) FinishAct(ctx context.Context, clientID, finished string, ok bool, result string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE act_claims SET state = 'done', finished = ?, ok = ?, result = ? WHERE client_id = ? AND state = 'claimed'`,
		finished, boolInt(ok), result, clientID)
	return err
}

// ActRecord returns the record of clientID, or nil when there is none.
func (s *Store) ActRecord(ctx context.Context, clientID string) (*ActRecord, error) {
	var state string
	var ok int
	rec := &ActRecord{ClientID: clientID}
	err := s.db.QueryRowContext(ctx, `SELECT request, state, ok, result FROM act_claims WHERE client_id = ?`, clientID).
		Scan(&rec.Request, &state, &ok, &rec.Result)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec.Done = state == "done"
	rec.OK = ok == 1
	return rec, nil
}

// PruneActs deletes the finished records that finished before cutoff. A claim with no outcome is
// kept, because its call may still have acted.
func (s *Store) PruneActs(ctx context.Context, cutoff string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM act_claims WHERE state = 'done' AND finished < ?`, cutoff)
	return err
}
