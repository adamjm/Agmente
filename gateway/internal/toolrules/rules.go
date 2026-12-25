// Package toolrules holds the pure rules for MCP tools in the productivity
// workspace: what a rule means, what a routine may narrow, and what the
// gateway does with a call. It does no I/O and holds no state, so the store
// and the proxy call it and tests check it alone (FR-55, FR-58, FR-60, D-140).
//
// The gateway never approves a tool call on its own. Every answer here that
// is not "list-and-call" makes the call wait, be recorded, or be refused.
package toolrules

import "errors"

// Rule is what the gateway does with a call to a tool.
type Rule string

const (
	RuleRuns Rule = "runs" // forwarded with no prompt: the owner's standing approval
	RuleAsks Rule = "asks" // held for the owner, or stored as a proposal
	RuleOff  Rule = "off"  // not listed; a call is refused
)

// Class says what a tool does. It is set by the owner.
type Class string

const (
	ClassRead   Class = "read"   // reads only
	ClassChange Class = "change" // changes data inside the owner's accounts
	ClassSend   Class = "send"   // leaves the owner's account, or destroys
)

// Tool is one row of the tool catalogue, as the rules need it.
type Tool struct {
	ServerID     string
	Name         string
	Class        Class
	Rule         Rule
	Reversible   bool   // the owner says a call can be undone; false (the default) makes runs asks
	SchemaHash   string // hash of the tool's current name, description and schema
	ReviewedHash string // hash the owner last reviewed; empty when never reviewed
	OwnerOff     bool   // the owner set the tool to off (D-168); false for a tool never set by the owner
}

// Mode is the kind of session a call happens in.
type Mode string

const (
	ModeSession   Mode = "session"   // a live sandboxed session, with a person present
	ModeRun       Mode = "run"       // a routine run, with no person present
	ModeRehearsal Mode = "rehearsal" // a dry run of a routine, which must not change anything
	// ModeCode is an ordinary coding session (D-168). A tool nobody has reviewed, or whose definition
	// changed since the review, is held for the owner and never runs; a tool the owner set off is refused.
	ModeCode Mode = "code"
)

// Decision is what the gateway does with one call.
type Decision string

const (
	DecisionListAndCall     Decision = "list-and-call"     // forward now, with no prompt
	DecisionHoldForOwner    Decision = "hold-for-owner"    // hold the call until the owner answers
	DecisionQueueAsProposal Decision = "queue-as-proposal" // store it; it runs only after approval
	DecisionRecordOnly      Decision = "record-only"       // write it down; never run it
	DecisionRefuse          Decision = "refuse"            // do not run it and do not hold it
)

// Refusal codes. Each Error() text is the fixed code the wire reports.
var (
	ErrSendCannotRun    = errors.New("send_cannot_run")
	ErrWidensRules      = errors.New("widens_rules")
	ErrUnknownRule      = errors.New("unknown_rule")
	ErrUnknownClass     = errors.New("unknown_class")
	ErrIrreversibleRuns = errors.New("irreversible_runs")
)

func knownRule(r Rule) bool {
	return r == RuleRuns || r == RuleAsks || r == RuleOff
}

func knownClass(c Class) bool {
	return c == ClassRead || c == ClassChange || c == ClassSend
}

// strictness orders rules: a higher number is stricter.
func strictness(r Rule) int {
	switch r {
	case RuleRuns:
		return 1
	case RuleAsks:
		return 2
	default: // RuleOff
		return 3
	}
}

// Effective is the rule that applies to a call to the tool, given a routine's
// narrowing (empty for none). It is the stricter of the tool's rule and the
// narrowing, so a narrowing can only make the result stricter.
//
// Anything unknown or unreadable is Off: a tool whose schema changed or was
// never reviewed, an unknown rule or class, and an unknown narrowing.
// A send tool, and an irreversible one, is never Runs; it acts as Asks.
func Effective(t Tool, narrow Rule) Rule {
	if t.SchemaHash == "" || t.ReviewedHash == "" || t.SchemaHash != t.ReviewedHash {
		return RuleOff
	}
	if !knownClass(t.Class) || !knownRule(t.Rule) {
		return RuleOff
	}
	base := t.Rule
	if (t.Class == ClassSend || !t.Reversible) && base == RuleRuns {
		base = RuleAsks
	}
	if narrow == "" {
		return base
	}
	if !knownRule(narrow) {
		return RuleOff
	}
	if strictness(narrow) > strictness(base) {
		return narrow
	}
	return base
}

// ValidateSet checks a rule the owner is about to save for a tool.
// It refuses a send tool or an irreversible tool set to runs, and any unknown class or rule.
func ValidateSet(t Tool, rule Rule) error {
	if !knownClass(t.Class) {
		return ErrUnknownClass
	}
	if !knownRule(rule) {
		return ErrUnknownRule
	}
	if t.Class == ClassSend && rule == RuleRuns {
		return ErrSendCannotRun
	}
	if rule == RuleRuns && !t.Reversible {
		return ErrIrreversibleRuns
	}
	return nil
}

// ValidateNarrow checks a routine's narrowing of a tool. An empty narrow is
// no narrowing. A narrowing looser than the tool's effective rule (what a
// call gets with no narrowing) is a widening and is refused (FR-60).
func ValidateNarrow(t Tool, narrow Rule) error {
	if narrow == "" {
		return nil
	}
	if !knownRule(narrow) {
		return ErrUnknownRule
	}
	global := Effective(t, "")
	if strictness(narrow) < strictness(global) {
		return ErrWidensRules
	}
	return nil
}

// Decide says what the gateway does with a call to the tool in a mode, given
// a routine's narrowing (empty for none).
//
//   - Off is always refused, in every mode.
//   - A session: runs is forwarded; asks is held for the owner.
//   - A run: runs is forwarded; asks is stored as a proposal.
//   - A rehearsal: a read tool runs if it runs; every other call is recorded
//     and never run, even when its rule is runs.
//
// An unknown mode is refused.
func Decide(t Tool, mode Mode, narrow Rule) Decision {
	if mode == ModeCode {
		return decideCode(t, narrow)
	}
	eff := Effective(t, narrow)
	if eff == RuleOff {
		return DecisionRefuse
	}
	switch mode {
	case ModeSession:
		if eff == RuleRuns {
			return DecisionListAndCall
		}
		return DecisionHoldForOwner
	case ModeRun:
		if eff == RuleRuns {
			return DecisionListAndCall
		}
		return DecisionQueueAsProposal
	case ModeRehearsal:
		if t.Class != ClassRead {
			return DecisionRecordOnly
		}
		if eff == RuleRuns {
			return DecisionListAndCall
		}
		return DecisionRecordOnly
	default:
		return DecisionRefuse
	}
}

// Reviewed says the owner reviewed the tool's current definition (D-168).
func Reviewed(t Tool) bool {
	return t.SchemaHash != "" && t.ReviewedHash == t.SchemaHash
}

// Unreviewed says a coding session must hold this tool with a note that it was not reviewed: the
// owner has not set it off, and it has no review of its current definition.
func Unreviewed(t Tool) bool {
	return !t.OwnerOff && !Reviewed(t)
}

// decideCode is the rule of an ordinary coding session (D-168, FR-55 as amended). A tool the owner
// set off is refused, also after its definition changed. Any other tool without a review of its
// current definition is held and is never run. A reviewed tool follows its rule: runs is listed and
// called, asks is held, and anything that does not resolve to one of those is refused.
func decideCode(t Tool, narrow Rule) Decision {
	if t.OwnerOff {
		return DecisionRefuse
	}
	if Unreviewed(t) {
		return DecisionHoldForOwner
	}
	switch Effective(t, narrow) {
	case RuleRuns:
		return DecisionListAndCall
	case RuleAsks:
		return DecisionHoldForOwner
	}
	return DecisionRefuse
}
