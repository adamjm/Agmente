package routines

import (
	"strings"
	"testing"
)

func draftJSON(extra string) string {
	base := `"name":"Morning brief","schedule":{"days":[1,2],"times":["07:00"]},"instructions":"Read the inbox and report."`
	if extra == "" {
		return "{" + base + "}"
	}
	return "{" + base + "," + extra + "}"
}

var chosenServers = []string{"mail", "calendar"}

func TestValidateDraftArgsValid(t *testing.T) {
	a, err := ValidateDraftArgs([]byte(draftJSON("")), chosenServers)
	if err != nil {
		t.Fatalf("valid arguments refused: %v", err)
	}
	if a.Name != "Morning brief" || a.Instructions != "Read the inbox and report." {
		t.Fatalf("fields not kept: %+v", a)
	}
	if a.Servers != nil || a.Skill != "" {
		t.Fatalf("absent servers and skill must stay absent: %+v", a)
	}
	if len(a.Schedule.Days) != 2 || a.Schedule.Times[0] != "07:00" {
		t.Fatalf("schedule not kept: %+v", a.Schedule)
	}
}

func TestValidateDraftArgsServersAndSkill(t *testing.T) {
	a, err := ValidateDraftArgs([]byte(draftJSON(`"servers":["calendar"],"skill":"# Skill\nDo it."`)), chosenServers)
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	if len(a.Servers) != 1 || a.Servers[0] != "calendar" || a.Skill != "# Skill\nDo it." {
		t.Fatalf("servers or skill not kept: %+v", a)
	}
	// An empty list is a choice of no servers, not the absent default.
	e, err := ValidateDraftArgs([]byte(draftJSON(`"servers":[]`)), chosenServers)
	if err != nil || e.Servers == nil || len(e.Servers) != 0 {
		t.Fatalf("empty servers: %+v, %v", e, err)
	}
}

// Design section 12, case 1 and 2: extra keys and servers the owner did not choose are refused.
func TestValidateDraftArgsRefusals(t *testing.T) {
	long := strings.Repeat("a", 200)
	cases := map[string]string{
		"narrow key":          draftJSON(`"narrow":{}`),
		"limits key":          draftJSON(`"limits":{}`),
		"enabled key":         draftJSON(`"enabled":true`),
		"serverIds key":       draftJSON(`"serverIds":["mail"]`),
		"runner key":          draftJSON(`"runner":"omp"`),
		"id key":              draftJSON(`"id":"abc"`),
		"unknown server":      draftJSON(`"servers":["mail","bank"]`),
		"server twice":        draftJSON(`"servers":["mail","mail"]`),
		"servers null":        draftJSON(`"servers":null`),
		"servers not strings": draftJSON(`"servers":[1]`),
		"skill null":          draftJSON(`"skill":null`),
		"blank skill":         draftJSON(`"skill":"   "`),
		"skill too big":       draftJSON(`"skill":"` + strings.Repeat("s", MaxFileBytes+1) + `"`),
		"schedule extra key":  `{"name":"x","schedule":{"days":[1],"times":["07:00"],"zone":"UTC"},"instructions":"y"}`,
		"day zero":            `{"name":"x","schedule":{"days":[0],"times":["07:00"]},"instructions":"y"}`,
		"day eight":           `{"name":"x","schedule":{"days":[8],"times":["07:00"]},"instructions":"y"}`,
		"bad time":            `{"name":"x","schedule":{"days":[1],"times":["25:00"]},"instructions":"y"}`,
		"five times":          `{"name":"x","schedule":{"days":[1],"times":["01:00","02:00","03:00","04:00","05:00"]},"instructions":"y"}`,
		"no schedule":         `{"name":"x","instructions":"y"}`,
		"null schedule":       `{"name":"x","schedule":null,"instructions":"y"}`,
		"name newline":        `{"name":"a\nb","schedule":{"days":[1],"times":["07:00"]},"instructions":"y"}`,
		"name NUL":            `{"name":"a\u0000b","schedule":{"days":[1],"times":["07:00"]},"instructions":"y"}`,
		"name blank":          `{"name":"  ","schedule":{"days":[1],"times":["07:00"]},"instructions":"y"}`,
		"name too long":       `{"name":"` + strings.Repeat("n", MaxNameBytes+1) + `","schedule":{"days":[1],"times":["07:00"]},"instructions":"y"}`,
		"no name":             `{"schedule":{"days":[1],"times":["07:00"]},"instructions":"y"}`,
		"blank instructions":  `{"name":"x","schedule":{"days":[1],"times":["07:00"]},"instructions":" \n\t "}`,
		"instructions NUL":    `{"name":"x","schedule":{"days":[1],"times":["07:00"]},"instructions":"a\u0000b"}`,
		"instructions CR":     `{"name":"x","schedule":{"days":[1],"times":["07:00"]},"instructions":"a\rb"}`,
		"instructions number": `{"name":"x","schedule":{"days":[1],"times":["07:00"]},"instructions":5}`,
		"no instructions":     `{"name":"x","schedule":{"days":[1],"times":["07:00"]}}`,
		"repeated key":        `{"name":"x","name":"y","schedule":{"days":[1],"times":["07:00"]},"instructions":"y"}`,
		"array":               `[{"name":"x"}]`,
		"null":                `null`,
		"string":              `"name"`,
		"empty":               ``,
		"trailing data":       draftJSON("") + ` {}`,
		"not json":            `{name`,
		"long name key":       `{"name":"` + long + `","schedule":{"days":[1],"times":["07:00"]},"instructions":"y","x":"` + long + `"}`,
	}
	for name, raw := range cases {
		if _, err := ValidateDraftArgs([]byte(raw), chosenServers); err == nil {
			t.Errorf("%s: accepted %s", name, raw)
		}
	}
}

// Design section 12, case 5: header plus text at most 64 KiB, checked exactly at the edge.
func TestValidateDraftArgsInstructionsCap(t *testing.T) {
	room := MaxFileBytes - len(DraftInstructionsHeader) - 2
	ok := `{"name":"x","schedule":{"days":[1],"times":["07:00"]},"instructions":"` + strings.Repeat("i", room) + `"}`
	if _, err := ValidateDraftArgs([]byte(ok), nil); err != nil {
		t.Fatalf("instructions at the cap refused: %v", err)
	}
	over := `{"name":"x","schedule":{"days":[1],"times":["07:00"]},"instructions":"` + strings.Repeat("i", room+1) + `"}`
	if _, err := ValidateDraftArgs([]byte(over), nil); err == nil {
		t.Fatal("instructions one byte over the cap accepted")
	}
}

// The error names the field and never echoes the value (design section 5).
func TestValidateDraftArgsErrorNamesFieldNotValue(t *testing.T) {
	_, err := ValidateDraftArgs([]byte(draftJSON(`"servers":["secret-server-xyz"]`)), chosenServers)
	if err == nil || !strings.Contains(err.Error(), "servers") {
		t.Fatalf("error should name the field: %v", err)
	}
	if strings.Contains(err.Error(), "secret-server-xyz") {
		t.Fatalf("error echoes the value: %v", err)
	}
}

// Design section 5: the description cap is 16 KiB.
func TestDescriptionCap16KiB(t *testing.T) {
	if MaxDescriptionBytes != 16<<10 {
		t.Fatalf("MaxDescriptionBytes = %d, want 16384", MaxDescriptionBytes)
	}
	if err := ValidateDescription(strings.Repeat("d", MaxDescriptionBytes)); err != nil {
		t.Fatalf("16 KiB description refused: %v", err)
	}
	if err := ValidateDescription(strings.Repeat("d", MaxDescriptionBytes+1)); err == nil {
		t.Fatal("description one byte over 16 KiB accepted")
	}
}

// Each refusal names the field that failed, and never repeats a value or an unknown key.
func TestValidateDraftArgsNamesTheFailingField(t *testing.T) {
	rest := `,"instructions":"y"}`
	sched := `"schedule":{"days":[1],"times":["07:00"]}`
	for raw, want := range map[string]string{
		`{"name":"x","name":"zzz",` + sched + rest:                                "name: given twice",
		`{"name":"x",` + sched + `,"zzz":1` + rest:                                "arguments: only the keys",
		`{"name":"x","schedule":{"days":[1],"times":["07:00"],"zzz":1}` + rest:    "schedule: only the keys",
		`{"name":"x","schedule":{"days":"zzz","times":["07:00"]}` + rest:          "schedule.days:",
		`{"name":"x","schedule":{"days":[1],"times":"zzz"}` + rest:                "schedule.times:",
		`{"name":"x","schedule":{"days":[1],"days":[2],"times":["07:00"]}` + rest: "days: given twice",
		`{"name":7,` + sched + rest:                                               "name:",
		`{"name":"x",` + sched + `,"instructions":"y","skill":7}`:                 "skill:",
		`{"name":"x","schedule":"zzz"` + rest:                                     "schedule: must be an object",
		`{"name":"x",` + sched + `,"instructions":"y","servers":"zzz"}`:           "servers:",
	} {
		_, err := ValidateDraftArgs([]byte(raw), nil)
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: error %v, want it to start with %q", raw, err, want)
		} else if strings.Contains(err.Error(), "zzz") {
			t.Errorf("%s: the error repeats the input: %v", raw, err)
		}
	}
}
