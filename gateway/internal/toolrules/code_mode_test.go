package toolrules

import "testing"

// A coding session (D-168): an unreviewed or changed tool is held, never listed and called; a tool
// the owner set off is refused, also after its definition changed; a reviewed Runs tool is called.
func TestCodeModeDecisions(t *testing.T) {
	reviewed := Tool{ServerID: "s", Name: "t", Class: ClassRead, Rule: RuleRuns, Reversible: true, SchemaHash: "h1", ReviewedHash: "h1"}
	cases := []struct {
		name string
		tool Tool
		want Decision
	}{
		{"never reviewed, read", Tool{Class: ClassRead, Rule: RuleOff, SchemaHash: "h1"}, DecisionHoldForOwner},
		{"never reviewed, rule runs", Tool{Class: ClassRead, Rule: RuleRuns, Reversible: true, SchemaHash: "h1"}, DecisionHoldForOwner},
		{"changed after review, was runs", Tool{Class: ClassRead, Rule: RuleAsks, Reversible: true, SchemaHash: "h2", ReviewedHash: "h1"}, DecisionHoldForOwner},
		{"changed after review, still runs", Tool{Class: ClassRead, Rule: RuleRuns, Reversible: true, SchemaHash: "h2", ReviewedHash: "h1"}, DecisionHoldForOwner},
		{"owner set off, never reviewed", Tool{Class: ClassRead, Rule: RuleOff, SchemaHash: "h1", OwnerOff: true}, DecisionRefuse},
		{"owner set off, changed after review", Tool{Class: ClassRead, Rule: RuleOff, SchemaHash: "h2", ReviewedHash: "h1", OwnerOff: true}, DecisionRefuse},
		{"reviewed runs", reviewed, DecisionListAndCall},
		{"reviewed asks", Tool{Class: ClassChange, Rule: RuleAsks, SchemaHash: "h1", ReviewedHash: "h1"}, DecisionHoldForOwner},
		{"reviewed send with runs becomes asks", Tool{Class: ClassSend, Rule: RuleRuns, Reversible: true, SchemaHash: "h1", ReviewedHash: "h1"}, DecisionHoldForOwner},
		{"reviewed irreversible runs becomes asks", Tool{Class: ClassRead, Rule: RuleRuns, SchemaHash: "h1", ReviewedHash: "h1"}, DecisionHoldForOwner},
	}
	for _, c := range cases {
		if got := Decide(c.tool, ModeCode, ""); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

// The workspace keeps its rule: a tool nobody reviewed is off, so it is refused there, not held.
func TestWorkspaceSessionStillRefusesUnreviewed(t *testing.T) {
	tool := Tool{Class: ClassRead, Rule: RuleRuns, Reversible: true, SchemaHash: "h1"}
	if got := Decide(tool, ModeSession, ""); got != DecisionRefuse {
		t.Fatalf("workspace session: got %s, want refuse", got)
	}
}

func TestUnreviewedNote(t *testing.T) {
	if !Unreviewed(Tool{SchemaHash: "h1"}) {
		t.Fatal("a never reviewed tool is not marked unreviewed")
	}
	if Unreviewed(Tool{SchemaHash: "h1", OwnerOff: true}) {
		t.Fatal("an owner-off tool is marked unreviewed")
	}
	if Unreviewed(Tool{SchemaHash: "h1", ReviewedHash: "h1"}) {
		t.Fatal("a reviewed tool is marked unreviewed")
	}
}
