package server

import (
	"testing"

	"acpcode/gateway/internal/store"
)

// A tool the owner reviewed as it is now: the reviewed hash equals the schema hash.
func reviewedTool(name, class, rule string) store.Tool {
	return store.Tool{Name: name, Class: class, Rule: rule, SchemaHash: "h-" + name, ReviewedHash: "h-" + name, Reversible: true}
}

// The counts are what a call gets now: allow, ask or off, and how many tools are new (not reviewed as
// they are now), which the app reads as counts.allow, ask, off and new (D-178).
func TestCountRulesUsesEffectiveRule(t *testing.T) {
	tools := []store.Tool{
		reviewedTool("read_mail", "read", "runs"),
		reviewedTool("send_mail", "send", "runs"), // a send tool that is runs in storage acts as ask
		reviewedTool("write_note", "change", "asks"),
		reviewedTool("delete_all", "change", "off"),
		{Name: "new_tool", Class: "change", Rule: "asks", SchemaHash: "h-new"},                    // never reviewed: ask, and new
		{Name: "moved", Class: "read", Rule: "runs", SchemaHash: "h-new2", ReviewedHash: "h-old"}, // changed: ask, and new
	}
	got := countRules(tools)
	want := ruleCounts{Allow: 1, Ask: 4, Off: 1, New: 2}
	if got != want {
		t.Fatalf("countRules = %+v, want %+v", got, want)
	}
}

// The one choice the app shows: what a call gets now (D-178).
func TestChoiceOfIsWhatACallGetsNow(t *testing.T) {
	cases := map[string]store.Tool{
		"allow": reviewedTool("a", "read", "runs"),
		"ask":   {Name: "b", Class: "change", Rule: "asks", SchemaHash: "h-b"},
		"off":   {Name: "c", Class: "change", Rule: "off", OwnerOff: true, SchemaHash: "h-c", ReviewedHash: "h-c"},
	}
	for want, tl := range cases {
		if got := choiceOf(tl); got != want {
			t.Errorf("choiceOf(%s) = %s, want %s", tl.Name, got, want)
		}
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
		{"send tool allowed, reads", ruleInput{Name: "send_mail", Choice: "allow", Because: "reads", ReviewedHash: "h2", hasReviewed: true}, rpcRefused, "send_cannot_run"},
		{"send tool allowed, undoable", ruleInput{Name: "send_mail", Choice: "allow", Because: "undoable", ReviewedHash: "h2", hasReviewed: true}, rpcRefused, "send_cannot_run"},
		{"allow with no reason", ruleInput{Name: "read_mail", Choice: "allow", ReviewedHash: "h1", hasReviewed: true}, rpcRefused, "needs_reason"},
		{"allow with an unknown reason", ruleInput{Name: "read_mail", Choice: "allow", Because: "trust", ReviewedHash: "h1", hasReviewed: true}, rpcRefused, "needs_reason"},
		{"unknown tool", ruleInput{Name: "ghost", Choice: "off"}, rpcInvalidParams, "unknown_tool"},
		{"unknown choice", ruleInput{Name: "read_mail", Choice: "always"}, rpcInvalidParams, ""},
		{"ask without a hash", ruleInput{Name: "read_mail", Choice: "ask"}, rpcRefused, "review_required"},
		{"reviewed hash of an older schema", ruleInput{Name: "read_mail", Choice: "allow", Because: "reads", ReviewedHash: "h0", hasReviewed: true}, rpcRefused, "changed"},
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

// Allow reads the owner's reason and stores the tool the way the reason says: reads is a read tool,
// undoable a change tool, both reversible and runs (D-178).
func TestBuildRuleChangesAllowStoresTheReason(t *testing.T) {
	tools := map[string]store.Tool{
		"read_mail": {Name: "read_mail", Class: "read", SchemaHash: "h1"},
		"tidy":      {Name: "tidy", Class: "change", SchemaHash: "h2"},
	}
	changes, rerr := buildRuleChanges(tools, []ruleInput{
		{Name: "read_mail", Choice: "allow", Because: "reads", ReviewedHash: "h1", hasReviewed: true},
		{Name: "tidy", Choice: "allow", Because: "undoable", ReviewedHash: "h2", hasReviewed: true},
	})
	if rerr != nil {
		t.Fatalf("refused: %+v", rerr)
	}
	if c := changes[0]; c.Rule != "runs" || c.Class != "read" || c.ReviewedHash != "h1" || c.Reversible == nil || !*c.Reversible {
		t.Fatalf("reads change = %+v", c)
	}
	if c := changes[1]; c.Rule != "runs" || c.Class != "change" || c.ReviewedHash != "h2" || c.Reversible == nil || !*c.Reversible {
		t.Fatalf("undoable change = %+v", c)
	}
}

// Off is the owner's choice and needs no review. It keeps the review the tool had.
func TestBuildRuleChangesOffNeedsNoReview(t *testing.T) {
	tools := map[string]store.Tool{"read_mail": {Name: "read_mail", Class: "read", SchemaHash: "h2", ReviewedHash: "h1", Reversible: true}}
	changes, rerr := buildRuleChanges(tools, []ruleInput{{Name: "read_mail", Choice: "off"}})
	if rerr != nil || changes[0].Rule != "off" || changes[0].ReviewedHash != "h1" {
		t.Fatalf("off: %+v %+v", changes, rerr)
	}
}

// The app saves a new tool as Off with the hash the owner read, so that it is no longer marked new. A
// stale hash never stops an Off, and is not recorded as a review (D-178).
func TestBuildRuleChangesOffRecordsTheReviewItWasSent(t *testing.T) {
	tools := map[string]store.Tool{"read_mail": {Name: "read_mail", Class: "read", SchemaHash: "h2", ReviewedHash: "h1"}}
	for sent, want := range map[string]string{"h2": "h2", "h0": "h1", "": "h1"} {
		changes, rerr := buildRuleChanges(tools, []ruleInput{{Name: "read_mail", Choice: "off", ReviewedHash: sent, hasReviewed: sent != ""}})
		if rerr != nil || changes[0].Rule != "off" || changes[0].ReviewedHash != want {
			t.Errorf("off with hash %q: %+v %+v, want review %q", sent, changes, rerr, want)
		}
	}
}

func TestBuildRuleChangesRejectsEmptyName(t *testing.T) {
	if _, rerr := buildRuleChanges(map[string]store.Tool{}, []ruleInput{{Name: "", Choice: "off"}}); rerr == nil || rerr.Code != rpcInvalidParams {
		t.Fatalf("empty tool name: %+v", rerr)
	}
}

func TestNoRuleIsSavedForAnUnseenDefinition(t *testing.T) {
	tools := map[string]store.Tool{"read_mail": {Name: "read_mail", Class: "read", SchemaHash: "h2", ReviewedHash: "h1", Reversible: true}}
	for _, choice := range []string{"ask", "allow"} {
		_, rerr := buildRuleChanges(tools, []ruleInput{{Name: "read_mail", Choice: choice, Because: "reads"}})
		if rerr == nil || rerr.Data.(map[string]string)["reason"] != "review_required" {
			t.Errorf("%s without a hash: %+v", choice, rerr)
		}
	}
}
