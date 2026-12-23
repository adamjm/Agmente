package mcpclient

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

// SchemaHash returns the SHA-256, in lowercase hex, of a canonical form of one tool: its name, its
// description and its input schema. The canonical form sorts every object's keys and keeps numbers
// as written, so two spellings of one schema give one hash, and any change to a name, a description
// or a schema value gives another. A missing schema hashes as null. Invalid JSON is refused, and so is input
// that two definitions could share a canonical form with: a repeated key, a lone surrogate, bad
// UTF-8, or nesting over 64 levels.
func SchemaHash(name, description string, inputSchema json.RawMessage) (string, error) {
	if !utf8.ValidString(name) || !utf8.ValidString(description) {
		return "", errors.New("the tool name or description is not valid UTF-8")
	}
	var schema any
	if trimmed := bytes.TrimSpace(inputSchema); len(trimmed) > 0 {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&schema); err != nil {
			return "", errors.New("the input schema is not valid JSON")
		}
		var extra any
		if err := dec.Decode(&extra); err != io.EOF {
			return "", errors.New("the input schema holds more than one JSON value")
		}
		if strictJSON(trimmed) != nil {
			return "", errors.New("the input schema is ambiguous or too deep")
		}
	}
	// encoding/json writes map keys in sorted order at every depth.
	canon, err := json.Marshal(map[string]any{"name": name, "description": description, "inputSchema": schema})
	if err != nil {
		return "", errors.New("the tool cannot be encoded")
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:]), nil
}
