package proposals

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"
)

// Refusal reasons for CanApprove and Edit. They are the wire reasons of plan section 5.
const (
	ReasonChanged        = "changed"
	ReasonExpired        = "expired"
	ReasonRehearsal      = "rehearsal"
	ReasonRuleOff        = "rule_off"
	ReasonAlreadyDecided = "already_decided"
	ReasonInvalidArgs    = "invalid_args"
)

// RefusalError names why an approval or edit was refused. Use errors.As to read Reason.
type RefusalError struct {
	Reason string
}

func (e *RefusalError) Error() string { return "proposal refused: " + e.Reason }

func refuse(reason string) error { return &RefusalError{Reason: reason} }

// Limits from the plan: a summary is at most 200 characters (section 4.2), and an approve call
// holds 1 to 20 items (section 5).
const (
	MaxSummaryChars = 200
	MaxApproveItems = 20
)

// Proposal is one stored Asks call. Store columns map to these fields (plan 4.2).
type Proposal struct {
	ID           string
	GroupID      string
	RunID        string
	RoutineID    string
	SessionID    string
	ServerID     string
	Tool         string
	Args         json.RawMessage // exact arguments, as approved
	ArgsHash     string          // ArgsHash(Args)
	OriginalArgs json.RawMessage // arguments as the agent first sent them; never changed
	SchemaHash   string          // the tool definition the call was made for; "" is not recorded
	Revision     int             // starts at 1, +1 per edit
	State        State
	Rehearsal    bool // a rehearsal row is never executable
	Created      time.Time
	Expires      time.Time
}

// NewInput is what a run gives when it stores an Asks call.
type NewInput struct {
	ID, GroupID, RunID, RoutineID, SessionID, ServerID, Tool string
	Args                                                     json.RawMessage
	Rehearsal                                                bool
	Created, Expires                                         time.Time
	SchemaHash                                               string // the definition of the tool that was called
}

// NewProposal returns a pending proposal at revision 1. The arguments must be a JSON object
// with no repeated key.
func NewProposal(in NewInput) (Proposal, error) {
	if err := checkObject(in.Args); err != nil {
		return Proposal{}, err
	}
	h, err := ArgsHash(in.Args)
	if err != nil {
		return Proposal{}, err
	}
	return Proposal{
		ID: in.ID, GroupID: in.GroupID, RunID: in.RunID, RoutineID: in.RoutineID,
		SessionID: in.SessionID, ServerID: in.ServerID, Tool: in.Tool,
		Args: copyBytes(in.Args), ArgsHash: h,
		OriginalArgs: copyBytes(in.Args),
		SchemaHash:   in.SchemaHash,
		Revision:     1, State: Pending, Rehearsal: in.Rehearsal,
		Created: in.Created, Expires: in.Expires,
	}, nil
}

// CanApprove decides whether the owner's approval of the arguments with hash shownHash may run
// the proposal now. It returns nil, or a *RefusalError with one reason. Checks run in this
// order: rehearsal (a rehearsal row never runs), already decided, changed arguments, expiry, and
// the tool's current rule. A rule that is not exactly "runs" or "asks" counts as off. The stored
// arguments are hashed again, so args_json that no longer matches args_hash counts as changed.
func CanApprove(p Proposal, shownHash string, now time.Time, currentRule string) error {
	if p.Rehearsal {
		return refuse(ReasonRehearsal)
	}
	if p.State != Pending {
		return refuse(ReasonAlreadyDecided)
	}
	if h, err := ArgsHash(p.Args); err != nil || h != p.ArgsHash || !sameHash(h, shownHash) {
		return refuse(ReasonChanged)
	}
	if pastDeadline(now, p.Expires) {
		return refuse(ReasonExpired)
	}
	if currentRule != "runs" && currentRule != "asks" {
		return refuse(ReasonRuleOff)
	}
	return nil
}

// Edit replaces the arguments of a pending proposal. The owner must have seen the current hash.
// The result has revision + 1 and the new arguments and hash. OriginalArgs is kept. The input
// is not changed.
func Edit(p Proposal, shownHash string, newArgs json.RawMessage, now time.Time) (Proposal, error) {
	if p.State != Pending {
		return p, refuse(ReasonAlreadyDecided)
	}
	if !sameHash(p.ArgsHash, shownHash) {
		return p, refuse(ReasonChanged)
	}
	if pastDeadline(now, p.Expires) {
		return p, refuse(ReasonExpired)
	}
	if err := checkObject(newArgs); err != nil {
		return p, fmt.Errorf("%w: %w", refuse(ReasonInvalidArgs), err)
	}
	h, err := ArgsHash(newArgs)
	if err != nil {
		return p, fmt.Errorf("%w: %w", refuse(ReasonInvalidArgs), err)
	}
	p.Args = copyBytes(newArgs)
	p.ArgsHash = h
	p.Revision++
	return p, nil
}

// GroupID is the group of the calls one run makes to one tool (16 hex digits, plan 4.2). It is a
// hash, so it needs no randomness and is the same for every call of that run and tool.
func GroupID(runID, serverID, tool string) string {
	sum := sha256.Sum256([]byte(runID + "\x00" + serverID + "\x00" + tool))
	return hex.EncodeToString(sum[:])[:16]
}

// CheckSummary refuses a summary over 200 characters (counted as runes).
func CheckSummary(s string) error {
	if utf8.RuneCountInString(s) > MaxSummaryChars {
		return fmt.Errorf("summary holds more than %d characters", MaxSummaryChars)
	}
	return nil
}

// CheckBatchSize accepts 1 to 20 items in one approve call.
func CheckBatchSize(n int) error {
	if n < 1 || n > MaxApproveItems {
		return fmt.Errorf("an approve call holds 1 to %d items", MaxApproveItems)
	}
	return nil
}

// pastDeadline compares wall clock times. Round(0) drops the monotonic reading, which does not
// advance while a Mac sleeps. A zero now is refused.
func pastDeadline(now, expires time.Time) bool {
	return now.IsZero() || !now.Round(0).Before(expires.Round(0))
}

func checkObject(args json.RawMessage) error {
	canon, err := canonicalBytes(args)
	if err != nil {
		return err
	}
	if len(canon) == 0 || canon[0] != '{' {
		return errors.New("arguments must be a JSON object")
	}
	return nil
}

func sameHash(stored, shown string) bool {
	return shown != "" && subtle.ConstantTimeCompare([]byte(stored), []byte(shown)) == 1
}

func copyBytes(b []byte) json.RawMessage {
	return append(json.RawMessage(nil), b...)
}
