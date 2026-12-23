package routines

import (
	"strings"
	"testing"
)

func TestTemplatesAreThreeAndValid(t *testing.T) {
	ts := Templates()
	if len(ts) != 3 {
		t.Fatalf("want 3 templates, got %d", len(ts))
	}
	ids := map[string]bool{}
	for _, tp := range ts {
		if tp.ID == "" || ids[tp.ID] || tp.Name == "" || tp.Detail == "" {
			t.Errorf("template fields missing or duplicate: %+v", tp.ID)
		}
		ids[tp.ID] = true
		if err := ValidateName(tp.Name); err != nil {
			t.Errorf("%s name: %v", tp.ID, err)
		}
		if tp.Schedule.Days == nil || len(tp.Schedule.Times) == 0 {
			t.Errorf("%s has no schedule", tp.ID)
		}
		if len(tp.Agent) == 0 || len(tp.Agent) > MaxFileBytes || len(tp.Skill) == 0 || len(tp.Skill) > MaxFileBytes {
			t.Errorf("%s file size out of range", tp.ID)
		}
		if _, err := ParseSchedule([]byte(`{"days":[1],"times":["07:00"]}`)); err != nil {
			t.Fatal(err)
		}
	}
}

// Templates hold text only. Nothing in them may try to grant a permission,
// name a server, or change a rule (the gateway decides every tool call).
func TestTemplatesHoldNoPermissions(t *testing.T) {
	banned := []string{"alwaysAllow", "always-allow", "yolo", "auto-approve", "autoApprove", "allow", "runs", "approval", "mcp", "http://", "https://"}
	for _, tp := range Templates() {
		for _, text := range []string{tp.Agent, tp.Skill} {
			low := strings.ToLower(text)
			for _, b := range banned {
				if strings.Contains(low, strings.ToLower(b)) {
					t.Errorf("%s contains %q", tp.ID, b)
				}
			}
		}
	}
}

func TestTemplateByID(t *testing.T) {
	tp, ok := TemplateByID("morning-brief")
	if !ok || tp.ID != "morning-brief" {
		t.Fatal("morning-brief missing")
	}
	if _, ok := TemplateByID("nope"); ok {
		t.Fatal("unknown template found")
	}
}

func TestFirstPromptHoldsBothFiles(t *testing.T) {
	p := FirstPrompt([]byte("AGENT-BODY"), []byte("SKILL-BODY"))
	if !strings.Contains(p, "AGENT-BODY") || !strings.Contains(p, "SKILL-BODY") {
		t.Fatalf("prompt lacks a file: %q", p)
	}
	if strings.Index(p, "AGENT-BODY") > strings.Index(p, "SKILL-BODY") {
		t.Fatal("agent.md should come before SKILL.md")
	}
	if !strings.Contains(p, "cannot grant") {
		t.Fatal("prompt should say the files grant nothing")
	}
}
