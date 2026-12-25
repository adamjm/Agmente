package server

import (
	"testing"

	"acpcode/gateway/internal/store"
)

// A tool the owner reviewed as it is now: the reviewed hash equals the schema hash.
func reviewedTool(name, class, rule string) store.Tool {
	return store.Tool{Name: name, Class: class, Rule: rule, SchemaHash: "h-" + name, ReviewedHash: "h-" + name, Reversible: true}
}

func TestCountRulesUsesEffectiveRule(t *testing.T) {
	tools := []store.Tool{
		reviewedTool("read_mail", "read", "runs"),
		reviewedTool("send_mail", "send", "runs"), // a send tool that is runs in storage acts as asks
		reviewedTool("write_note", "change", "asks"),
		reviewedTool("delete_all", "change", "off"),
		{Name: "new_tool", Class: "change", Rule: "runs", SchemaHash: "h-new"},                    // never reviewed: off
		{Name: "moved", Class: "read", Rule: "runs", SchemaHash: "h-new2", ReviewedHash: "h-old"}, // changed: off
	}
	got := countRules(tools)
	want := ruleCounts{Runs: 1, Asks: 2, Off: 3}
	if got != want {
		t.Fatalf("countRules = %+v, want %+v", got, want)
	}
}

func TestToReviewCountsNewAndChangedTools(t *testing.T) {
	tools := []store.Tool{
		reviewedTool("read_mail", "read", "runs"),
		{Name: "new_tool", SchemaHash: "h-new"},
		{Name: "moved", SchemaHash: "h-a", ReviewedHash: "h-b"},
	}
	if got := toReviewCount(tools); got != 2 {
		t.Fatalf("toReviewCount = %d, want 2", got)
	}
}

func TestBuildRuleChangesRefusals(t *testing.T) {
	tools := map[string]store.Tool{
		"read_mail": {Name: "read_mail", Class: "read", SchemaHash: "h1", Reversible: true},
		"send_mail": {Name: "send_mail", Class: "send", SchemaHash: "h2"},
	}
	cases := []struct {
		name   string
		in     ruleInput
		code   int
		reason string
	}{
		{"send tool set to runs", ruleInput{Name: "send_mail", Rule: "runs"}, rpcRefused, "send_cannot_run"},
		{"send tool set to runs by a class change", ruleInput{Name: "read_mail", Rule: "runs", Class: "send"}, rpcRefused, "send_cannot_run"},
		{"unknown tool", ruleInput{Name: "ghost", Rule: "off"}, rpcInvalidParams, "unknown_tool"},
		{"unknown rule", ruleInput{Name: "read_mail", Rule: "always"}, rpcInvalidParams, ""},
		{"unknown class", ruleInput{Name: "read_mail", Rule: "asks", Class: "admin"}, rpcInvalidParams, ""},
		{"reviewed hash of an older schema", ruleInput{Name: "read_mail", Rule: "runs", ReviewedHash: "h0", hasReviewed: true}, rpcRefused, "changed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, rerr := buildRuleChanges(tools, []ruleInput{c.in})
			if rerr == nil {
				t.Fatalf("accepted %+v", c.in)
			}
			if rerr.Code != c.code {
				t.Fatalf("code = %d, want %d (%s)", rerr.Code, c.code, rerr.Message)
			}
			if c.reason != "" {
				data, _ := rerr.Data.(map[string]string)
				if data["reason"] != c.reason {
					t.Fatalf("reason = %q, want %q", data["reason"], c.reason)
				}
			}
		})
	}
}

func TestBuildRuleChangesRequiresTheHashTheOwnerSaw(t *testing.T) {
	tools := map[string]store.Tool{
		"read_mail": {Name: "read_mail", Class: "read", SchemaHash: "h1", Reversible: true},
		"send_mail": {Name: "send_mail", Class: "send", SchemaHash: "h2"},
	}
	changes, rerr := buildRuleChanges(tools, []ruleInput{
		{Name: "read_mail", Rule: "runs", ReviewedHash: "h1", hasReviewed: true},
		{Name: "send_mail", Rule: "asks", Class: "send", ReviewedHash: "h2", hasReviewed: true},
	})
	if rerr != nil {
		t.Fatalf("refused: %+v", rerr)
	}
	if len(changes) != 2 {
		t.Fatalf("changes = %d, want 2", len(changes))
	}
	if changes[0].ReviewedHash != "h1" {
		t.Fatalf("reviewed hash = %q", changes[0].ReviewedHash)
	}
	if changes[1].Class != "send" || changes[1].Rule != "asks" {
		t.Fatalf("send tool change = %+v", changes[1])
	}
}

func TestBuildRuleChangesReversible(t *testing.T) {
	tools := map[string]store.Tool{
		"new":  {Name: "new", Class: "change", SchemaHash: "h1"},
		"read": {Name: "read", Class: "read", SchemaHash: "h1", ReviewedHash: "h1", Reversible: true},
	}
	yes := true
	_, rerr := buildRuleChanges(tools, []ruleInput{{Name: "new", Rule: "off", Reversible: &yes}})
	if rerr == nil || rerr.Data.(map[string]string)["reason"] != "review_required" {
		t.Errorf("reversible on for an unreviewed tool: %+v", rerr)
	}
	_, rerr = buildRuleChanges(tools, []ruleInput{{Name: "read", Rule: "runs", Class: "change", ReviewedHash: "h1", hasReviewed: true}})
	if rerr == nil || rerr.Data.(map[string]string)["reason"] != "irreversible_runs" {
		t.Errorf("a class change keeps the flag: %+v", rerr)
	}
}

func TestBuildRuleChangesRejectsEmptyName(t *testing.T) {
	if _, rerr := buildRuleChanges(map[string]store.Tool{}, []ruleInput{{Name: "", Rule: "off"}}); rerr == nil || rerr.Code != rpcInvalidParams {
		t.Fatalf("empty tool name: %+v", rerr)
	}
}

func TestNoRuleIsSavedForAnUnseenDefinition(t *testing.T) {
	tools := map[string]store.Tool{"read_mail": {Name: "read_mail", Class: "read", SchemaHash: "h2", ReviewedHash: "h1", Reversible: true}}
	for _, rule := range []string{"runs", "asks"} {
		_, rerr := buildRuleChanges(tools, []ruleInput{{Name: "read_mail", Rule: rule}})
		if rerr == nil || rerr.Data.(map[string]string)["reason"] != "review_required" {
			t.Errorf("%s without a hash: %+v", rule, rerr)
		}
	}
	// Off needs no hash, and does not mark the new definition as reviewed.
	changes, rerr := buildRuleChanges(tools, []ruleInput{{Name: "read_mail", Rule: "off"}})
	if rerr != nil || changes[0].ReviewedHash != "h1" {
		t.Fatalf("off: %+v %+v", changes, rerr)
	}
}
