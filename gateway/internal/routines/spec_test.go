package routines

import (
	"strings"
	"testing"

	"acpcode/gateway/internal/toolrules"
)

func TestParseScheduleValid(t *testing.T) {
	s, err := ParseSchedule([]byte(`{"days":[5,1,3],"times":["18:00","07:00"]}`))
	if err != nil {
		t.Fatalf("valid schedule refused: %v", err)
	}
	if len(s.Days) != 3 || s.Days[0] != 1 || s.Days[2] != 5 {
		t.Fatalf("days not sorted: %v", s.Days)
	}
	if s.Times[0] != "07:00" {
		t.Fatalf("times not sorted: %v", s.Times)
	}
}

func TestParseScheduleRefusals(t *testing.T) {
	cases := map[string]string{
		"empty":         ``,
		"not json":      `{days`,
		"unknown key":   `{"days":[1],"times":["07:00"],"zone":"UTC"}`,
		"trailing data": `{"days":[1],"times":["07:00"]} {}`,
		"day zero":      `{"days":[0],"times":["07:00"]}`,
		"day eight":     `{"days":[8],"times":["07:00"]}`,
		"day twice":     `{"days":[1,1],"times":["07:00"]}`,
		"no days":       `{"days":[],"times":["07:00"]}`,
		"no times":      `{"days":[1],"times":[]}`,
		"five times":    `{"days":[1],"times":["01:00","02:00","03:00","04:00","05:00"]}`,
		"bad time":      `{"days":[1],"times":["7:00"]}`,
		"hour 24":       `{"days":[1],"times":["24:00"]}`,
		"time twice":    `{"days":[1],"times":["07:00","07:00"]}`,
		"string day":    `{"days":["1"],"times":["07:00"]}`,
		"missing times": `{"days":[1]}`,
	}
	for name, raw := range cases {
		if _, err := ParseSchedule([]byte(raw)); err == nil {
			t.Errorf("%s: accepted %s", name, raw)
		}
	}
}

func TestParseScheduleErrorNamesFieldNotValue(t *testing.T) {
	_, err := ParseSchedule([]byte(`{"days":[9],"times":["07:00"]}`))
	if err == nil || !strings.Contains(err.Error(), "days") {
		t.Fatalf("error should name the field: %v", err)
	}
	if strings.Contains(err.Error(), "9") {
		t.Fatalf("error should not echo the value: %v", err)
	}
}

func TestParseLimitsDefaultsAndRanges(t *testing.T) {
	d, err := ParseLimits(nil)
	if err != nil {
		t.Fatal(err)
	}
	if d.ExpiryHours != 12 || d.RunMinutes != 10 || d.MaxActions != 15 {
		t.Fatalf("defaults wrong: %+v", d)
	}
	l, err := ParseLimits([]byte(`{"maxActions":20}`))
	if err != nil {
		t.Fatalf("partial limits refused: %v", err)
	}
	if l.MaxActions != 20 || l.ExpiryHours != 12 || l.RunMinutes != 10 {
		t.Fatalf("partial limits not defaulted: %+v", l)
	}
	ok := []string{`{"expiryHours":1}`, `{"expiryHours":48}`, `{"runMinutes":1}`, `{"runMinutes":60}`, `{"maxActions":1}`}
	for _, raw := range ok {
		if _, err := ParseLimits([]byte(raw)); err != nil {
			t.Errorf("%s refused: %v", raw, err)
		}
	}
	bad := []string{`{"expiryHours":0}`, `{"expiryHours":49}`, `{"runMinutes":0}`, `{"runMinutes":61}`,
		`{"maxActions":0}`, `{"maxActions":21}`, `{"expiryHours":"12"}`, `{"runSeconds":600}`, `[]`}
	for _, raw := range bad {
		if _, err := ParseLimits([]byte(raw)); err == nil {
			t.Errorf("%s accepted", raw)
		}
	}
}

func TestParseNarrowValues(t *testing.T) {
	key := strings.Repeat("a", 32) + "/mail_search"
	n, err := ParseNarrow([]byte(`{"` + key + `":"asks"}`))
	if err != nil || n[key] != "asks" {
		t.Fatalf("asks refused: %v", err)
	}
	if n, err := ParseNarrow([]byte(`{}`)); err != nil || len(n) != 0 {
		t.Fatalf("empty narrow refused: %v", err)
	}
	if n, err := ParseNarrow(nil); err != nil || len(n) != 0 {
		t.Fatalf("absent narrow refused: %v", err)
	}
	refused := []string{
		`{"` + key + `":"runs"}`,                     // not a narrowing
		`{"` + key + `":"send"}`,                     // unknown value
		`{"` + key + `":true}`,                       // not a string
		`{"nosep":"off"}`,                            // no server id
		`{"XYZ/mail":"off"}`,                         // server id not hex
		`{"` + strings.Repeat("a", 32) + `/":"off"}`, // empty tool name
		`{"` + strings.Repeat("a", 32) + `/a/b":"off"}`,
		`{"` + strings.Repeat("a", 32) + `/a\u0000":"off"}`,
	}
	for _, raw := range refused {
		if _, err := ParseNarrow([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestWidensReportsLoosening(t *testing.T) {
	a := strings.Repeat("a", 32) + "/t1"
	b := strings.Repeat("a", 32) + "/t2"
	c := strings.Repeat("a", 32) + "/t3"
	old := map[string]string{a: "asks", b: "off"}
	// asks to off is a tightening
	if w := Widens(old, map[string]string{a: "off", b: "off"}); len(w) != 0 {
		t.Fatalf("tightening reported as widening: %v", w)
	}
	// off to asks widens
	if w := Widens(old, map[string]string{a: "asks", b: "asks"}); len(w) != 1 || w[0] != b {
		t.Fatalf("widening not reported: %v", w)
	}
	// dropping a narrowing widens it back to the tool's own rule
	if w := Widens(old, map[string]string{}); len(w) != 2 {
		t.Fatalf("removal of narrowing not reported: %v", w)
	}
	// a new entry is a narrowing, never a widening
	if w := Widens(old, map[string]string{a: "asks", b: "off", c: "asks"}); len(w) != 0 {
		t.Fatalf("new narrowing reported: %v", w)
	}
}

func TestWidensToolsAgainstGlobal(t *testing.T) {
	srv := strings.Repeat("a", 32)
	tools := []toolrules.Tool{
		{ServerID: srv, Name: "read_a", Class: toolrules.ClassRead, Rule: toolrules.RuleRuns, SchemaHash: "h", ReviewedHash: "h", Reversible: true},
		{ServerID: srv, Name: "off_b", Class: toolrules.ClassChange, Rule: toolrules.RuleOff, SchemaHash: "h", ReviewedHash: "h"},
	}
	// asks on a Runs tool narrows it
	if err := WidensTools(map[string]string{srv + "/read_a": "asks"}, tools); err != nil {
		t.Fatalf("narrowing refused: %v", err)
	}
	// off on an Off tool is fine (no change)
	if err := WidensTools(map[string]string{srv + "/off_b": "off"}, tools); err != nil {
		t.Fatalf("off on off refused: %v", err)
	}
	// asks on an Off tool would loosen it
	if err := WidensTools(map[string]string{srv + "/off_b": "asks"}, tools); err == nil {
		t.Fatal("widening of an Off tool accepted")
	}
	// a tool the list does not hold is refused
	if err := WidensTools(map[string]string{srv + "/nope": "off"}, tools); err == nil {
		t.Fatal("unknown tool accepted")
	}
}

func TestValidateNameAndDescription(t *testing.T) {
	if err := ValidateName("Morning brief"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "   ", "a\nb", strings.Repeat("x", MaxNameBytes+1)} {
		if err := ValidateName(bad); err == nil {
			t.Errorf("name accepted: %q", bad)
		}
	}
	if err := ValidateDescription("Line one\nline two\tok"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateDescription("bad\x00char"); err == nil {
		t.Error("control char accepted in description")
	}
	if err := ValidateDescription(strings.Repeat("x", MaxDescriptionBytes+1)); err == nil {
		t.Error("oversize description accepted")
	}
}

func TestRepeatedAndMiscasedKeysAreRefused(t *testing.T) {
	for _, raw := range []string{`{"days":[1],"days":[2],"times":["07:00"]}`, `{"Days":[1],"times":["07:00"]}`} {
		if _, err := ParseSchedule([]byte(raw)); err == nil {
			t.Errorf("schedule %s accepted", raw)
		}
	}
	for _, raw := range []string{`{"maxActions":1,"maxActions":20}`, `{"maxActions":1,"MaxActions":20}`} {
		if _, err := ParseLimits([]byte(raw)); err == nil {
			t.Errorf("limits %s accepted", raw)
		}
	}
	key := "0123456789abcdef0123456789abcdef/send"
	if _, err := ParseNarrow([]byte(`{"` + key + `":"off","` + key + `":"asks"}`)); err == nil {
		t.Error("a repeated narrow key was accepted, so the looser value would win")
	}
}
