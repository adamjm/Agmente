package mcpclient

// Strict JSON checks for what the server sends and what is sent for approval. encoding/json takes
// the last of two equal keys, matches struct fields without regard to case, and turns a lone
// surrogate or bad UTF-8 into U+FFFD. Another parser may read the same bytes differently, so such
// input is refused where its meaning matters.

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"unicode/utf8"
)

// maxDepth is the deepest nesting of objects and arrays accepted.
const maxDepth = 64

// strictJSON accepts exactly one JSON value with valid UTF-8, no lone surrogate escape, no object
// with a repeated key, and at most maxDepth levels.
func strictJSON(data []byte) error {
	if !utf8.Valid(data) || !json.Valid(data) || loneSurrogate(data) {
		return ErrProtocol
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return walkValue(dec, 0)
}

func walkValue(dec *json.Decoder, depth int) error {
	tok, err := dec.Token()
	if err != nil {
		return ErrProtocol
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	if depth >= maxDepth {
		return ErrProtocol
	}
	keys := map[string]bool{}
	for dec.More() {
		if d == '{' {
			k, err := dec.Token()
			name, isString := k.(string)
			if err != nil || !isString || keys[name] {
				return ErrProtocol
			}
			keys[name] = true
		}
		if err := walkValue(dec, depth+1); err != nil {
			return err
		}
	}
	if _, err := dec.Token(); err != nil {
		return ErrProtocol
	}
	return nil
}

// loneSurrogate reports a \uD800 to \uDFFF escape that is not part of a pair. data is valid JSON,
// so a backslash only occurs inside a string and every \u has four hex digits.
func loneSurrogate(data []byte) bool {
	unit := func(i int) int { // the code unit of the escape at data[i:], or -1
		if i+6 > len(data) || data[i] != '\\' || data[i+1] != 'u' {
			return -1
		}
		v, err := strconv.ParseUint(string(data[i+2:i+6]), 16, 32)
		if err != nil {
			return -1
		}
		return int(v)
	}
	for i := 0; i < len(data); i++ {
		if data[i] != '\\' {
			continue
		}
		u := unit(i)
		switch {
		case u < 0:
			i++ // another escape: skip the escaped byte, so "\\u" is not read as an escape
		case u >= 0xD800 && u <= 0xDBFF:
			if low := unit(i + 6); low < 0xDC00 || low > 0xDFFF {
				return true
			}
			i += 11
		case u >= 0xDC00 && u <= 0xDFFF:
			return true
		default:
			i += 5
		}
	}
	return false
}

// object reads one JSON object with its keys exactly as written, and refuses a repeated key at its
// top level. The values are not checked.
func object(data []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, ErrProtocol
	}
	out := map[string]json.RawMessage{}
	for dec.More() {
		k, err := dec.Token()
		name, ok := k.(string)
		if _, repeated := out[name]; err != nil || !ok || repeated {
			return nil, ErrProtocol
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, ErrProtocol
		}
		out[name] = v
	}
	if _, err := dec.Token(); err != nil {
		return nil, ErrProtocol
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, ErrProtocol
	}
	return out, nil
}

// field decodes obj[key] into v when the key is present.
func field(obj map[string]json.RawMessage, key string, v any) error {
	raw, ok := obj[key]
	if !ok {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return ErrProtocol
	}
	return nil
}
