package server

// The run queue (D-141, FR-57, FR-58, plan 12.3). A routine run's Asks call is not run: the proxy
// hands it here, and it is stored as a pending proposal for the owner to approve, with its exact
// arguments and a hash. A rehearsal's call is stored as a rehearsal row, which can never run. Nothing
// here calls upstream.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/proposals"
	"acpcode/gateway/internal/proxy"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/toolrules"
)

// Fixed texts the agent is told. They never name the arguments.
const (
	msgProposalRecorded = "This action is recorded only. In a rehearsal nothing runs, and this record can never run."
)

// queueMu serialises the count against MaxActions and the insert, so two calls of one run cannot
// both see room for the last action. The store has one connection, so this costs nothing extra.
var queueMu sync.Mutex

// runQueue is the proxy's proxy.Queue for the productivity workspace.
type runQueue struct{ s *Server }

// Queue stores c as a pending proposal of the run the call's session key belongs to. A call from a
// key with no run, an arguments value that is not one JSON object, a run with no expiry, or a run
// that has already stored MaxActions actions is refused with an error and nothing is written.
func (q runQueue) Queue(ctx context.Context, c proxy.Call, rehearsal bool) (string, error) {
	return q.s.queueRunCall(ctx, c, rehearsal)
}

func (s *Server) queueRunCall(ctx context.Context, c proxy.Call, rehearsal bool) (string, error) {
	run, ok := s.runs.get(c.SessionKey)
	if !ok {
		return "", errors.New("the call is not from a routine run")
	}
	// A rehearsal run stores rehearsal rows whatever the proxy said: the stricter answer wins.
	rehearsal = rehearsal || run.Rehearsal
	if run.ExpiryHours <= 0 {
		return "", errors.New("the run has no expiry for its actions")
	}

	// The routine may have narrowed this tool to off (FR-60). An unknown value counts as off. A
	// narrowing of runs narrows nothing: the tool may since have become asks (an irreversible tool),
	// and its call is then stored for approval.
	if n, ok := run.Narrow[c.ServerID+"/"+c.Tool]; ok && n != string(toolrules.RuleAsks) && n != string(toolrules.RuleRuns) {
		s.audit.Log("proposal_refused", audit.Fields{Reason: "narrowed_off"})
		return "", errors.New("the routine does not allow this tool")
	}
	queueMu.Lock()
	defer queueMu.Unlock()

	// MaxActions is a hard cap: zero stores nothing (NFR-19, D-141).
	stored, err := s.store.ListProposals(ctx, "", run.RunID)
	if err != nil {
		return "", err
	}
	if len(stored) >= run.MaxActions {
		s.audit.Log("proposal_refused", audit.Fields{Reason: "max_actions"})
		return "", errors.New("the run has reached its action limit")
	}

	now := time.Now().UTC()
	p, err := proposals.NewProposal(proposals.NewInput{
		ID:         newProposalID(),
		GroupID:    proposals.GroupID(run.RunID, c.ServerID, c.Tool),
		RunID:      run.RunID,
		RoutineID:  run.RoutineID,
		SessionID:  run.SessionID,
		ServerID:   c.ServerID,
		Tool:       c.Tool,
		Args:       c.Args,
		SchemaHash: c.SchemaHash, // the definition the call was made for (executor.go)
		Rehearsal:  rehearsal,
		Created:    now,
		Expires:    now.Add(time.Duration(run.ExpiryHours) * time.Hour),
	})
	if err != nil {
		// The error text of NewProposal names the rule, never the arguments.
		return "", err
	}
	if err := s.store.InsertProposal(ctx, store.StoredProposal{Proposal: p}); err != nil {
		return "", err
	}
	s.noteChanged(changedProposals)

	event, msg := "proposal_stored", fmt.Sprintf("This action is stored for the owner's approval (proposal %s). It has not run.", p.ID)
	if rehearsal {
		event, msg = "proposal_recorded", msgProposalRecorded
	}
	s.audit.Log(event, audit.Fields{Reason: c.ServerName + "/" + c.Tool})
	return msg, nil
}

// newProposalID is 16 hex digits from 8 random bytes (plan 4.2).
func newProposalID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand does not fail on a working system; if it does, no id is safer than a guess.
		panic("proposal id: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}
