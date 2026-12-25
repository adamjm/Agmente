package toolrules

import (
	"errors"
	"strings"
	"testing"
)

// reviewed returns a tool whose schema the owner has reviewed.
func reviewed(class Class, rule Rule) Tool {
	return Tool{ServerID: "srv", Name: "t", Class: class, Rule: rule, SchemaHash: "h1", ReviewedHash: "h1", Reversible: true}
}

func TestNewToolIsOff(t *testing.T) {
	// A new tool has no reviewed hash yet, so whatever rule the row holds, it acts as off.
	tool := Tool{ServerID: "srv", Name: "t", Class: ClassRead, Rule: RuleRuns, SchemaHash: "h1"}
	if got := Effective(tool, ""); got != RuleOff {
		t.Fatalf("new tool effective = %q, want off", got)
	}
	if d := Decide(tool, ModeSession, ""); d != DecisionRefuse {
		t.Fatalf("new tool decision = %q, want refuse", d)
	}
}

func TestChangedToolIsOff(t *testing.T) {
	tool := reviewed(ClassRead, RuleRuns)
	tool.SchemaHash = "h2" // schema changed after review
	if got := Effective(tool, ""); got != RuleOff {
		t.Fatalf("changed tool effective = %q, want off", got)
	}
	if got := Effective(reviewed(ClassRead, RuleRuns), ""); got != RuleRuns {
		t.Fatalf("unchanged reviewed tool effective = %q, want runs", got)
	}
}

func TestEmptySchemaHashIsOff(t *testing.T) {
	tool := Tool{ServerID: "srv", Name: "t", Class: ClassRead, Rule: RuleRuns, ReviewedHash: ""}
	if got := Effective(tool, ""); got != RuleOff {
		t.Fatalf("empty hashes effective = %q, want off", got)
	}
}

func TestUnknownRuleOrClassIsOff(t *testing.T) {
	cases := []Tool{
		{ServerID: "s", Name: "t", Class: ClassRead, Rule: "sometimes", SchemaHash: "h", ReviewedHash: "h"},
		{ServerID: "s", Name: "t", Class: "delete", Rule: RuleRuns, SchemaHash: "h", ReviewedHash: "h"},
		{ServerID: "s", Name: "t", Class: "", Rule: RuleRuns, SchemaHash: "h", ReviewedHash: "h"},
	}
	for _, tool := range cases {
		if got := Effective(tool, ""); got != RuleOff {
			t.Errorf("tool %+v effective = %q, want off", tool, got)
		}
	}
}

func TestSendNeverRuns(t *testing.T) {
	if got := Effective(reviewed(ClassSend, RuleRuns), ""); got != RuleAsks {
		t.Fatalf("send with runs effective = %q, want asks", got)
	}
	if got := Effective(reviewed(ClassSend, RuleAsks), ""); got != RuleAsks {
		t.Fatalf("send with asks effective = %q, want asks", got)
	}
	if got := Effective(reviewed(ClassSend, RuleOff), ""); got != RuleOff {
		t.Fatalf("send with off effective = %q, want off", got)
	}
}

func TestNarrowOnlyMakesStricter(t *testing.T) {
	runs := reviewed(ClassRead, RuleRuns)
	if got := Effective(runs, RuleAsks); got != RuleAsks {
		t.Errorf("runs narrowed to asks = %q, want asks", got)
	}
	if got := Effective(runs, RuleOff); got != RuleOff {
		t.Errorf("runs narrowed to off = %q, want off", got)
	}
	if got := Effective(runs, RuleRuns); got != RuleRuns {
		t.Errorf("runs narrowed to runs = %q, want runs", got)
	}
	// A narrow value looser than the global rule never makes the result looser.
	asks := reviewed(ClassChange, RuleAsks)
	if got := Effective(asks, RuleRuns); got != RuleAsks {
		t.Errorf("asks with narrow runs = %q, want asks", got)
	}
	if got := Effective(asks, ""); got != RuleAsks {
		t.Errorf("asks with no narrow = %q, want asks", got)
	}
}

func TestUnknownNarrowIsOff(t *testing.T) {
	if got := Effective(reviewed(ClassRead, RuleRuns), "maybe"); got != RuleOff {
		t.Fatalf("unknown narrow effective = %q, want off", got)
	}
}

func TestValidateSetRefusesSendRuns(t *testing.T) {
	err := ValidateSet(reviewed(ClassSend, RuleOff), RuleRuns)
	if !errors.Is(err, ErrSendCannotRun) {
		t.Fatalf("send set runs err = %v, want ErrSendCannotRun", err)
	}
	if err.Error() != "send_cannot_run" {
		t.Fatalf("error text = %q, want send_cannot_run", err.Error())
	}
	for _, rule := range []Rule{RuleAsks, RuleOff} {
		if err := ValidateSet(reviewed(ClassSend, RuleOff), rule); err != nil {
			t.Errorf("send set %q err = %v, want nil", rule, err)
		}
	}
	if err := ValidateSet(reviewed(ClassChange, RuleOff), RuleRuns); err != nil {
		t.Errorf("change set runs err = %v, want nil", err)
	}
}

func TestValidateSetRefusesUnknownValues(t *testing.T) {
	if err := ValidateSet(reviewed(ClassRead, RuleOff), "yes"); !errors.Is(err, ErrUnknownRule) {
		t.Errorf("unknown rule err = %v, want ErrUnknownRule", err)
	}
	if err := ValidateSet(Tool{Class: "x"}, RuleOff); !errors.Is(err, ErrUnknownClass) {
		t.Errorf("unknown class err = %v, want ErrUnknownClass", err)
	}
}

func TestValidateNarrowRefusesWidening(t *testing.T) {
	asks := reviewed(ClassChange, RuleAsks)
	err := ValidateNarrow(asks, RuleRuns)
	if !errors.Is(err, ErrWidensRules) {
		t.Fatalf("narrow runs on asks err = %v, want ErrWidensRules", err)
	}
	if err.Error() != "widens_rules" {
		t.Fatalf("error text = %q, want widens_rules", err.Error())
	}
	if err := ValidateNarrow(asks, RuleOff); err != nil {
		t.Errorf("narrow off on asks err = %v, want nil", err)
	}
	if err := ValidateNarrow(asks, RuleAsks); err != nil {
		t.Errorf("narrow asks on asks err = %v, want nil", err)
	}
	if err := ValidateNarrow(asks, ""); err != nil {
		t.Errorf("no narrow err = %v, want nil", err)
	}
	// A tool that is off cannot be narrowed to anything looser.
	off := reviewed(ClassRead, RuleOff)
	if err := ValidateNarrow(off, RuleAsks); !errors.Is(err, ErrWidensRules) {
		t.Errorf("narrow asks on off err = %v, want ErrWidensRules", err)
	}
	// A send tool is effectively asks, so narrowing it to runs widens it.
	if err := ValidateNarrow(reviewed(ClassSend, RuleRuns), RuleRuns); !errors.Is(err, ErrWidensRules) {
		t.Errorf("narrow runs on send err = %v, want ErrWidensRules", err)
	}
	if err := ValidateNarrow(asks, "maybe"); !errors.Is(err, ErrUnknownRule) {
		t.Errorf("unknown narrow err = %v, want ErrUnknownRule", err)
	}
}

func TestDecideBySessionMode(t *testing.T) {
	cases := []struct {
		name string
		tool Tool
		want Decision
	}{
		{"read runs", reviewed(ClassRead, RuleRuns), DecisionListAndCall},
		{"change runs", reviewed(ClassChange, RuleRuns), DecisionListAndCall},
		{"change asks", reviewed(ClassChange, RuleAsks), DecisionHoldForOwner},
		{"send asks", reviewed(ClassSend, RuleAsks), DecisionHoldForOwner},
		{"send runs becomes asks", reviewed(ClassSend, RuleRuns), DecisionHoldForOwner},
		{"off", reviewed(ClassRead, RuleOff), DecisionRefuse},
	}
	for _, c := range cases {
		if got := Decide(c.tool, ModeSession, ""); got != c.want {
			t.Errorf("%s: session decision = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestDecideByRunMode(t *testing.T) {
	cases := []struct {
		name string
		tool Tool
		want Decision
	}{
		{"read runs", reviewed(ClassRead, RuleRuns), DecisionListAndCall},
		{"change asks is a proposal", reviewed(ClassChange, RuleAsks), DecisionQueueAsProposal},
		{"send asks is a proposal", reviewed(ClassSend, RuleAsks), DecisionQueueAsProposal},
		{"off", reviewed(ClassChange, RuleOff), DecisionRefuse},
	}
	for _, c := range cases {
		if got := Decide(c.tool, ModeRun, ""); got != c.want {
			t.Errorf("%s: run decision = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestDecideRehearsalRecordsEveryNonReadCall(t *testing.T) {
	// A rehearsal never executes a tool that is not classed read, even when its rule is runs.
	for _, tool := range []Tool{
		reviewed(ClassChange, RuleRuns),
		reviewed(ClassChange, RuleAsks),
		reviewed(ClassSend, RuleRuns),
		reviewed(ClassSend, RuleAsks),
	} {
		if got := Decide(tool, ModeRehearsal, ""); got != DecisionRecordOnly {
			t.Errorf("rehearsal %+v = %q, want record-only", tool, got)
		}
	}
	if got := Decide(reviewed(ClassRead, RuleRuns), ModeRehearsal, ""); got != DecisionListAndCall {
		t.Errorf("rehearsal read runs = %q, want list-and-call", got)
	}
	if got := Decide(reviewed(ClassRead, RuleAsks), ModeRehearsal, ""); got != DecisionRecordOnly {
		t.Errorf("rehearsal read asks = %q, want record-only", got)
	}
	// Off is always refused, in every mode, including rehearsal.
	if got := Decide(reviewed(ClassChange, RuleOff), ModeRehearsal, ""); got != DecisionRefuse {
		t.Errorf("rehearsal off = %q, want refuse", got)
	}
}

func TestDecideUnknownModeRefuses(t *testing.T) {
	if got := Decide(reviewed(ClassRead, RuleRuns), Mode("batch"), ""); got != DecisionRefuse {
		t.Fatalf("unknown mode = %q, want refuse", got)
	}
}

func TestDecideNarrowApplies(t *testing.T) {
	// A routine narrowing a runs read tool to asks turns it into a proposal in a run.
	if got := Decide(reviewed(ClassRead, RuleRuns), ModeRun, RuleAsks); got != DecisionQueueAsProposal {
		t.Fatalf("narrowed run decision = %q, want queue-as-proposal", got)
	}
}

func TestSentinelErrorTextsAreCodes(t *testing.T) {
	for _, err := range []error{ErrSendCannotRun, ErrWidensRules, ErrUnknownRule, ErrUnknownClass} {
		if strings.ContainsAny(err.Error(), " \n") {
			t.Errorf("error %q is not a code", err.Error())
		}
	}
}

// irreversible returns a reviewed tool the owner has not marked reversible.
func irreversible(class Class, rule Rule) Tool {
	tool := reviewed(class, rule)
	tool.Reversible = false
	return tool
}

// TestIrreversibleNeverRuns: a tool the owner has not marked reversible is never Runs on any path:
// its effective rule is asks, every mode holds or queues it, a routine cannot widen it back, and
// the owner cannot save runs for it (FR-83, T-109).
func TestIrreversibleNeverRuns(t *testing.T) {
	for _, class := range []Class{ClassRead, ClassChange, ClassSend} {
		tool := irreversible(class, RuleRuns)
		if got := Effective(tool, ""); got != RuleAsks {
			t.Errorf("%s irreversible runs: effective = %q, want asks", class, got)
		}
		if got := Effective(tool, RuleRuns); got == RuleRuns {
			t.Errorf("%s irreversible: narrowed to runs is still runs", class)
		}
		if got := Decide(tool, ModeSession, ""); got != DecisionHoldForOwner {
			t.Errorf("%s irreversible session decision = %q, want hold-for-owner", class, got)
		}
		if got := Decide(tool, ModeRun, ""); got != DecisionQueueAsProposal {
			t.Errorf("%s irreversible run decision = %q, want queue-as-proposal", class, got)
		}
		want := ErrIrreversibleRuns
		if class == ClassSend {
			want = ErrSendCannotRun
		}
		if err := ValidateSet(tool, RuleRuns); !errors.Is(err, want) {
			t.Errorf("%s irreversible set runs err = %v, want %v", class, err, want)
		}
		if err := ValidateNarrow(tool, RuleRuns); !errors.Is(err, ErrWidensRules) {
			t.Errorf("%s irreversible narrow runs err = %v, want ErrWidensRules", class, err)
		}
	}
	// A new tool is irreversible until the owner says otherwise, and the owner can still set asks.
	if err := ValidateSet(irreversible(ClassRead, RuleOff), RuleAsks); err != nil {
		t.Errorf("irreversible set asks err = %v, want nil", err)
	}
	// Reversible read tools keep their runs.
	if got := Effective(reviewed(ClassRead, RuleRuns), ""); got != RuleRuns {
		t.Errorf("reversible read runs effective = %q, want runs", got)
	}
	if err := ValidateSet(reviewed(ClassRead, RuleOff), RuleRuns); err != nil {
		t.Errorf("reversible read set runs err = %v, want nil", err)
	}
}

func TestIrreversibleRefusalText(t *testing.T) {
	err := ValidateSet(irreversible(ClassChange, RuleOff), RuleRuns)
	if err == nil || err.Error() != "irreversible_runs" {
		t.Fatalf("error text = %v, want irreversible_runs", err)
	}
}
