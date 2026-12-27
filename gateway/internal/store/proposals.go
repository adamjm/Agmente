package store

// Stored proposals (plan 4.2, schema 14, D-141, D-148). The state rules are in package proposals;
// every move is checked with the proposals package before it is written,
// and the SQL repeats the condition on the current state, so a write never moves a row that another
// call already moved. The store has one connection, so these run one at a time.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"acpcode/gateway/internal/proposals"
)

// ErrNoProposal: no proposal has this id. Nothing is written.
var ErrNoProposal = errors.New("unknown proposal")

// proposalTimeLayout sorts as text in time order, so the argument cleanup can compare in SQL. It
// is always UTC with nine fraction digits.
const proposalTimeLayout = "2006-01-02T15:04:05.000000000Z"

// StoredProposal is one proposal row: the pure proposal plus the text and decision columns.
// Summary and SourceRef are model text, at most 200 characters for the summary; Tentative is the
// JSON of the item shown before approval. ExecutedAt is zero until the call has finished.
type StoredProposal struct {
	proposals.Proposal
	Summary    string
	SourceRef  string
	Tentative  string
	DecidedBy  string
	DecidedAt  time.Time
	ExecutedAt time.Time
	ResultCode string
}

const proposalColumns = `id, group_id, run_id, routine_id, session_id, server_id, tool_name,
	args_json, args_hash, original_args_json, revision, summary, source_ref, tentative, state, rehearsal,
	created, expires, decided_by, COALESCE(decided_at, ''), COALESCE(executed_at, ''), result_code,
	COALESCE((SELECT schema_hash FROM proposal_tool WHERE proposal_id = proposals.id), '')`

func formatProposalTime(t time.Time) string { return t.UTC().Format(proposalTimeLayout) }

// nullableTime is NULL for the zero time, so an unset column reads back as zero.
func nullableTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return formatProposalTime(t)
}

func parseProposalTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	return time.Parse(proposalTimeLayout, s)
}

func scanProposal(row interface{ Scan(...any) error }) (StoredProposal, error) {
	var (
		p                                   StoredProposal
		args, orig, state, created, expires string
		decided, executed, hash             string
		revision, rehearsal                 int
	)
	err := row.Scan(&p.ID, &p.GroupID, &p.RunID, &p.RoutineID, &p.SessionID, &p.ServerID, &p.Tool,
		&args, &hash, &orig, &revision, &p.Summary, &p.SourceRef, &p.Tentative, &state, &rehearsal,
		&created, &expires, &p.DecidedBy, &decided, &executed, &p.ResultCode, &p.SchemaHash)
	if err != nil {
		return StoredProposal{}, err
	}
	p.Args = json.RawMessage(args)
	p.OriginalArgs = json.RawMessage(orig)
	// Cleared arguments (D-148) read back as nil: an empty, non-nil RawMessage cannot be encoded.
	if args == "" {
		p.Args = nil
	}
	if orig == "" {
		p.OriginalArgs = nil
	}
	p.ArgsHash = hash
	p.Revision = revision
	p.State = proposals.State(state)
	p.Rehearsal = rehearsal != 0
	if p.Created, err = parseProposalTime(created); err != nil {
		return StoredProposal{}, err
	}
	if p.Expires, err = parseProposalTime(expires); err != nil {
		return StoredProposal{}, err
	}
	if p.DecidedAt, err = parseProposalTime(decided); err != nil {
		return StoredProposal{}, err
	}
	if p.ExecutedAt, err = parseProposalTime(executed); err != nil {
		return StoredProposal{}, err
	}
	return p, nil
}

// InsertProposal stores a new proposal. It must be pending, at revision 1 or later, with a deadline
// and arguments whose hash matches. An id already in use is an error and nothing is written.
func (s *Store) InsertProposal(ctx context.Context, p StoredProposal) error {
	if p.ID == "" || p.GroupID == "" || p.ServerID == "" || p.Tool == "" {
		return errors.New("a proposal needs an id, a group, a server and a tool")
	}
	if p.State != proposals.Pending {
		return fmt.Errorf("a new proposal must be pending, not %q", p.State)
	}
	if p.Revision < 1 {
		return errors.New("a proposal starts at revision 1 or later")
	}
	if p.Expires.IsZero() || p.Created.IsZero() {
		return errors.New("a proposal needs a creation and an expiry time")
	}
	if err := proposals.CheckSummary(p.Summary); err != nil {
		return err
	}
	h, err := proposals.ArgsHash(p.Args)
	if err != nil {
		return errors.New("the arguments are not a JSON object")
	}
	if h != p.ArgsHash {
		return errors.New("the arguments do not match their hash")
	}
	rehearsal := 0
	if p.Rehearsal {
		rehearsal = 1
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx,
		`INSERT INTO proposals (id, group_id, run_id, routine_id, session_id, server_id, tool_name,
			args_json, args_hash, original_args_json, revision, summary, source_ref, tentative, state, rehearsal,
			created, expires, decided_by, decided_at, executed_at, result_code)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.GroupID, p.RunID, p.RoutineID, p.SessionID, p.ServerID, p.Tool,
		string(p.Args), p.ArgsHash, string(p.OriginalArgs), p.Revision, p.Summary, p.SourceRef, p.Tentative,
		string(proposals.Pending), rehearsal, formatProposalTime(p.Created), formatProposalTime(p.Expires),
		p.DecidedBy, nullableTime(p.DecidedAt), nullableTime(p.ExecutedAt), p.ResultCode); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO proposal_tool (proposal_id, schema_hash) VALUES (?, ?)`, p.ID, p.SchemaHash); err != nil {
		return err
	}
	return tx.Commit()
}

// GetProposal returns the proposal with this id, or nil.
func (s *Store) GetProposal(ctx context.Context, id string) (*StoredProposal, error) {
	p, err := scanProposal(s.db.QueryRowContext(ctx, `SELECT `+proposalColumns+` FROM proposals WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// ListProposals returns proposals, oldest first. An empty state or run id is no filter. A state
// filter must be one of the seven names.
func (s *Store) ListProposals(ctx context.Context, state, runID string) ([]StoredProposal, error) {
	q := `SELECT ` + proposalColumns + ` FROM proposals WHERE 1 = 1`
	var args []any
	if state != "" {
		st, err := proposals.ParseState(state)
		if err != nil {
			return nil, err
		}
		q += ` AND state = ?`
		args = append(args, string(st))
	}
	if runID != "" {
		q += ` AND run_id = ?`
		args = append(args, runID)
	}
	q += ` ORDER BY created, id`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StoredProposal
	for rows.Next() {
		p, err := scanProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ClaimProposal moves a pending proposal to executing, once. It succeeds only when the row is still
// pending, its revision is the one approved, its stored arguments still hash to the approved hash,
// it is not a rehearsal, and at is before its deadline (a zero at is refused). It returns true only
// when that change is committed. On false or an error the caller must not run the call. The tool's
// current rule is not checked here: that is the executor's (proposals.CanApprove).
//
// The commit is synced to disk before this returns, unlike the rest of the store (D-023): a power
// loss after the upstream call must not bring the row back as pending.
func (s *Store) ClaimProposal(ctx context.Context, id string, revision int, argsHash, by string, at time.Time) (bool, error) {
	if err := proposals.Transition(proposals.Pending, proposals.Executing); err != nil {
		return false, err
	}
	// The store's one connection; synchronous cannot change inside a transaction.
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	defer conn.ExecContext(context.Background(), `PRAGMA synchronous = NORMAL; PRAGMA fullfsync = OFF`)
	if _, err := conn.ExecContext(ctx, `PRAGMA synchronous = FULL; PRAGMA fullfsync = ON`); err != nil {
		return false, err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	cur, err := scanProposal(tx.QueryRowContext(ctx, `SELECT `+proposalColumns+` FROM proposals WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// "asks" stands for "not off": see above.
	if cur.Revision != revision || proposals.CanApprove(cur.Proposal, argsHash, at, "asks") != nil {
		return false, nil
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE proposals SET state = ?, decided_by = ?, decided_at = ?
		 WHERE id = ? AND state = ? AND args_hash = ? AND revision = ? AND rehearsal = 0 AND expires > ?`,
		string(proposals.Executing), by, formatProposalTime(at),
		id, string(proposals.Pending), argsHash, revision, formatProposalTime(at))
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// EditProposal replaces the arguments of a pending proposal, through proposals.Edit. The revision
// goes up by one and OriginalArgs is kept. A refusal from proposals.Edit is returned unchanged
// (a *proposals.RefusalError), and so is ErrNoProposal for an unknown id. Nothing is written then.
func (s *Store) EditProposal(ctx context.Context, id, shownHash string, newArgs json.RawMessage, now time.Time) (StoredProposal, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return StoredProposal{}, err
	}
	defer tx.Rollback()
	cur, err := scanProposal(tx.QueryRowContext(ctx, `SELECT `+proposalColumns+` FROM proposals WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return StoredProposal{}, ErrNoProposal
	}
	if err != nil {
		return StoredProposal{}, err
	}
	next, err := proposals.Edit(cur.Proposal, shownHash, newArgs, now)
	if err != nil {
		return StoredProposal{}, err
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE proposals SET args_json = ?, args_hash = ?, revision = ?, summary = '', tentative = ''
		 WHERE id = ? AND state = ? AND revision = ? AND args_hash = ?`,
		string(next.Args), next.ArgsHash, next.Revision,
		id, string(proposals.Pending), cur.Revision, cur.ArgsHash)
	if err != nil {
		return StoredProposal{}, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		if err != nil {
			return StoredProposal{}, err
		}
		return StoredProposal{}, &proposals.RefusalError{Reason: proposals.ReasonChanged}
	}
	if err := tx.Commit(); err != nil {
		return StoredProposal{}, err
	}
	cur.Proposal = next
	// The run's note described the arguments it sent, not the owner's.
	cur.Summary, cur.Tentative = "", ""
	return cur, nil
}

// DiscardProposal closes a pending proposal as discarded. Any other state is refused with
// proposals.ErrIllegalTransition, and an unknown id with ErrNoProposal.
func (s *Store) DiscardProposal(ctx context.Context, id, by string, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cur, err := loadState(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := proposals.Transition(cur, proposals.Discarded); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE proposals SET state = ?, decided_by = ?, decided_at = ? WHERE id = ? AND state = ?`,
		string(proposals.Discarded), by, formatProposalTime(at), id, string(cur))
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		if err != nil {
			return err
		}
		return proposals.ErrIllegalTransition
	}
	return tx.Commit()
}

// FinishProposal records how an executing call ended: executed, failed or unknown. Only an
// executing proposal can finish, and only to one of those three states (proposals.Transition).
// resultCode is a fixed short code, never content; it is at most 64 characters.
func (s *Store) FinishProposal(ctx context.Context, id string, to proposals.State, resultCode string, at time.Time) error {
	if len(resultCode) > 64 {
		return errors.New("a result code holds at most 64 characters")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cur, err := loadState(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := proposals.Transition(cur, to); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE proposals SET state = ?, executed_at = ?, result_code = ? WHERE id = ? AND state = ?`,
		string(to), formatProposalTime(at), resultCode, id, string(cur))
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		if err != nil {
			return err
		}
		return proposals.ErrIllegalTransition
	}
	return tx.Commit()
}

// RecoverProposals runs once at start. Every executing proposal becomes unknown, because the
// gateway stopped during its call (C-7). Nothing is retried. It returns how many rows changed.
func (s *Store) RecoverProposals(ctx context.Context, at time.Time) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT `+proposalColumns+` FROM proposals WHERE state = ?`, string(proposals.Executing))
	if err != nil {
		return 0, err
	}
	var running []StoredProposal
	for rows.Next() {
		p, err := scanProposal(rows)
		if err != nil {
			rows.Close()
			return 0, err
		}
		running = append(running, p)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	n := 0
	for _, p := range running {
		next, changed := proposals.Recover(p.Proposal)
		if !changed {
			continue
		}
		if err := proposals.Transition(p.State, next.State); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE proposals SET state = ?, executed_at = ?, result_code = ? WHERE id = ? AND state = ?`,
			string(next.State), formatProposalTime(at), "gateway_restart", p.ID, string(p.State)); err != nil {
			return 0, err
		}
		n++
	}
	return n, tx.Commit()
}

// ExpireProposals moves every pending proposal past its deadline to expired (NFR-20). An executing
// proposal is never expired. It returns how many rows changed.
func (s *Store) ExpireProposals(ctx context.Context, now time.Time) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT `+proposalColumns+` FROM proposals WHERE state = ?`, string(proposals.Pending))
	if err != nil {
		return 0, err
	}
	var pending []StoredProposal
	for rows.Next() {
		p, err := scanProposal(rows)
		if err != nil {
			rows.Close()
			return 0, err
		}
		pending = append(pending, p)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	n := 0
	for _, p := range pending {
		next, changed := proposals.Expire(p.Proposal, now)
		if !changed {
			continue
		}
		if err := proposals.Transition(p.State, next.State); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE proposals SET state = ?, decided_at = ? WHERE id = ? AND state = ?`,
			string(next.State), formatProposalTime(now), p.ID, string(p.State)); err != nil {
			return 0, err
		}
		n++
	}
	return n, tx.Commit()
}

// DeleteProposalArguments clears the arguments and quoted text (summary, tentative item) of proposals that closed before the cutoff (NFR-20,
// D-148: seven days after close). The row, its hash and its outcome stay. A proposal is closed when
// it is not pending or executing; its close time is its execution time, or else its decision time.
// It returns how many rows were cleared.
func (s *Store) DeleteProposalArguments(ctx context.Context, closedBefore time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE proposals SET args_json = '', original_args_json = '', summary = '', tentative = ''
		 WHERE state NOT IN (?, ?) AND args_json <> ''
		   AND COALESCE(executed_at, decided_at, expires) < ?`,
		string(proposals.Pending), string(proposals.Executing), formatProposalTime(closedBefore))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// loadState reads one proposal's state inside a transaction. An unknown id is ErrNoProposal.
func loadState(ctx context.Context, tx *sql.Tx, id string) (proposals.State, error) {
	var state string
	err := tx.QueryRowContext(ctx, `SELECT state FROM proposals WHERE id = ?`, id).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNoProposal
	}
	if err != nil {
		return "", err
	}
	return proposals.State(state), nil
}
