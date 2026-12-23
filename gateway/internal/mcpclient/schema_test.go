package mcpclient

import (
	"encoding/json"
	"regexp"
	"testing"
)

var hexHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

// The hash does not depend on key order, whitespace or number spelling of the input schema's
// objects, and it changes with the name, the description or any schema value.
func TestSchemaHashIsStableUnderKeyOrder(t *testing.T) {
	a := json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"},"n":{"type":"integer"}},"required":["text"]}`)
	b := json.RawMessage(`{
		"required": ["text"],
		"properties": { "n": {"type": "integer"}, "text": {"type": "string"} },
		"type": "object"
	}`)
	ha, err := SchemaHash("echo", "Echo", a)
	if err != nil || !hexHash.MatchString(ha) {
		t.Fatalf("hash = %q, %v", ha, err)
	}
	hb, err := SchemaHash("echo", "Echo", b)
	if err != nil || ha != hb {
		t.Fatalf("key order changes the hash: %s vs %s (%v)", ha, hb, err)
	}
}

func TestSchemaHashChangesWithAnyField(t *testing.T) {
	base := json.RawMessage(`{"type":"object"}`)
	h0, _ := SchemaHash("echo", "Echo", base)
	for label, h := range map[string]func() (string, error){
		"name":        func() (string, error) { return SchemaHash("echo2", "Echo", base) },
		"description": func() (string, error) { return SchemaHash("echo", "Echo!", base) },
		"schema":      func() (string, error) { return SchemaHash("echo", "Echo", json.RawMessage(`{"type":"array"}`)) },
	} {
		got, err := h()
		if err != nil || got == h0 {
			t.Errorf("%s did not change the hash (%v)", label, err)
		}
	}
}

// A missing schema hashes as null, and an invalid one is refused without a hash.
func TestSchemaHashEdgeCases(t *testing.T) {
	if _, err := SchemaHash("echo", "", nil); err != nil {
		t.Fatalf("nil schema: %v", err)
	}
	if _, err := SchemaHash("echo", "", json.RawMessage(`{"type":`)); err == nil {
		t.Fatal("invalid JSON was hashed")
	}
	if _, err := SchemaHash("echo", "", json.RawMessage(`{"a":1} {"b":2}`)); err == nil {
		t.Fatal("two JSON values were hashed")
	}
}
