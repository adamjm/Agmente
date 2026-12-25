package config

import (
	"strings"
	"testing"

	"acpcode/gateway/internal/jsonv"
)

func TestBuilderBlockChecks(t *testing.T) {
	roots := []string{"/Users/owner/projects"}
	ok := []string{
		`{}`,
		`{"path": "/Users/owner/projects/acpcode-agents"}`,
		`{"node": "/opt/homebrew/bin/node", "python": "/usr/bin/python3"}`,
	}
	for _, text := range ok {
		v, err := jsonv.Parse([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		if _, errs := validateBuilder(v, roots, "/Users/owner/projects/assistant"); len(errs) != 0 {
			t.Fatalf("%s: %v", text, errs)
		}
	}
	bad := map[string]string{
		"unknown key":       `{"extra": 1}`,
		"outside roots":     `{"path": "/Users/owner/elsewhere"}`,
		"in workspace":      `{"path": "/Users/owner/projects/assistant/agents"}`,
		"relative path":     `{"path": "projects/agents"}`,
		"node in a root":    `{"node": "/Users/owner/projects/bin/node"}`,
		"node not absolute": `{"node": "node"}`,
	}
	for name, text := range bad {
		t.Run(name, func(t *testing.T) {
			v, err := jsonv.Parse([]byte(text))
			if err != nil {
				t.Fatal(err)
			}
			if _, errs := validateBuilder(v, roots, "/Users/owner/projects/assistant"); len(errs) == 0 {
				t.Fatalf("%s must be refused", text)
			} else if !strings.HasPrefix(errs[0], "builder") {
				t.Fatalf("the message must name the block: %q", errs[0])
			}
		})
	}
}
