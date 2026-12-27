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
	ErrWidensRules = errors.New("widens_rules")
	ErrUnknownRule = errors.New("unknown_rule")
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

// Effective is the rule that applies to a call to the tool, given a routine's narrowing (empty for
// none). It is the stricter of the tool's own rule and the narrowing, so a narrowing can only make
// the result stricter.
//
// The tool's own rule (baseRule) is Off when the owner set it off, or when the tool is unreadable: an
// empty schema hash, an unknown class, an unknown rule. Otherwise it is Asks unless the owner has
// reviewed the tool as it is now and set it to runs, and it is reversible and not a send tool (D-178).
// So a new or changed tool asks until the owner looks at it, and nothing runs that the owner did not
// allow.
func Effective(t Tool, narrow Rule) Rule {
	base := baseRule(t)
	if base == RuleOff {
		return RuleOff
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

// baseRule is the rule of a call with no routine narrowing (see Effective).
func baseRule(t Tool) Rule {
	if t.OwnerOff || t.Rule == RuleOff || t.SchemaHash == "" || !knownClass(t.Class) || !knownRule(t.Rule) {
		return RuleOff
	}
	if !Reviewed(t) {
		return RuleAsks
	}
	if t.Rule == RuleRuns && t.Class != ClassSend && t.Reversible {
		return RuleRuns
	}
	return RuleAsks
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

// Unreviewed says the owner has not reviewed the tool as it is now and has not set it off. Its call
// is held or queued with a note that it is new or changed (D-178). It is a note only: Effective
// already makes such a tool ask.
func Unreviewed(t Tool) bool {
	return !t.OwnerOff && t.Rule != RuleOff && !Reviewed(t)
}
