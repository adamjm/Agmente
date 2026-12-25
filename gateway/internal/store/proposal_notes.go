package store

// Proposal notes (gateway_note kind "proposal", docs/design/productivity-area-plan.md, plan 12.3,
// D-145). A routine run's agent may give a stored proposal a summary, the item it came from and the
// item it is about. These are model text: the phone shows them as the assistant's. Only a pending
// proposal of the run that stored it can take a note, and each one takes one note, so a run cannot
// rewrite what the owner is asked to approve.

import (
	"context"
	"database/sql"
	"errors"
)

// ErrNoteClosed is returned when the proposal is no longer pending.
var ErrNoteClosed = errors.New("the proposal is no longer pending")

// ErrAlreadyNoted is returned when the proposal already has its note.
var ErrAlreadyNoted = errors.New("the proposal already has its note")

// ErrNoteFull is returned when the run has reached its note limit.
var ErrNoteFull = errors.New("this run has reached its limit of notes")

// AnnotateProposal stores the note of a pending proposal of runID: its summary, source_ref and
// tentative (JSON, already checked by the caller). The count of notes already on the run's proposals
// and the write run in one transaction. A proposal of another run, or an unknown id, is ErrNoProposal.
func (s *Store) AnnotateProposal(ctx context.Context, runID, proposalID, summary, sourceRef, tentative string, maxPerRun int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var runOf, state, existing string
	var revision int
	err = tx.QueryRowContext(ctx, `SELECT run_id, state, summary, revision FROM proposals WHERE id = ?`, proposalID).
		Scan(&runOf, &state, &existing, &revision)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && runOf != runID) {
		return ErrNoProposal
	}
	if err != nil {
		return err
	}
	// An edited proposal holds the owner's arguments, so the run may no longer describe them.
	if state != "pending" || revision != 1 {
		return ErrNoteClosed
	}
	if existing != "" {
		return ErrAlreadyNoted
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM proposals WHERE run_id = ? AND summary <> ''`, runID).Scan(&count); err != nil {
		return err
	}
	if count >= maxPerRun {
		return ErrNoteFull
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE proposals SET summary = ?, source_ref = ?, tentative = ? WHERE id = ?`,
		summary, sourceRef, tentative, proposalID); err != nil {
		return err
	}
	return tx.Commit()
}
