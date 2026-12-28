package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestShortFormatCounts holds the numbers that docs/design/simplify-plan.md 5.4 promises for the
// short format: the values in the example, the keys a person meets, and the example files. The count
// of listed commands is in cmd/acpcode-gateway, which holds the help. The test reads the real example
// and the real key tables, so a new key, value or example fails here until the number is changed on
// purpose (D-181).
func TestShortFormatCounts(t *testing.T) {
	// Values in the example: every number and string, at any depth. An empty object holds none.
	data, err := os.ReadFile(filepath.Join("..", "..", "config.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("config.example.json: %v", err)
	}
	if got := countValues(doc); got != 5 {
		t.Errorf("values in config.example.json = %d, want 5", got)
	}

	// Keys a person meets: the top-level keys a person writes (version is set by setup, advanced is
	// counted apart) and the keys an agent entry takes.
	top := 0
	for k := range v2TopKeys {
		if k != "version" && k != "advanced" {
			top++
		}
	}
	if !v2TopKeys["advanced"] {
		t.Error("advanced is not a top-level key")
	}
	if got := top + len(v2AgentKeys); got != 8 {
		t.Errorf("keys a person meets = %d, want 8 (plus advanced)", got)
	}

	// Example files: the config examples in the gateway and deploy folders. There is one.
	var examples []string
	for _, pattern := range []string{
		filepath.Join("..", "..", "config*.json"), filepath.Join("..", "..", "*.example.json"),
		filepath.Join("..", "..", "..", "deploy", "config*.json"), filepath.Join("..", "..", "..", "deploy", "*.example.json"),
	} {
		found, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		examples = append(examples, found...)
	}
	slices.Sort(examples)
	if examples = slices.Compact(examples); len(examples) != 1 {
		t.Errorf("example config files = %d, want 1: %v", len(examples), examples)
	}
}

// countValues counts the scalar values of a decoded JSON document.
func countValues(v any) int {
	switch x := v.(type) {
	case map[string]any:
		n := 0
		for _, child := range x {
			n += countValues(child)
		}
		return n
	case []any:
		n := 0
		for _, child := range x {
			n += countValues(child)
		}
		return n
	case nil:
		return 0
	default:
		return 1
	}
}
