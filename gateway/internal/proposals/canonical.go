package proposals

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strconv"
	"unicode/utf8"
)

// ErrDuplicateKey is returned when an object repeats a key. The key is compared after escapes
// are decoded, so "a" and "\u0061" are the same key.
var ErrDuplicateKey = errors.New("duplicate key in arguments")

// Bounds on one argument document. Canonical encoding copies each nested value once per level,
// so both size and depth are limited.
const (
	MaxArgsBytes = 4 << 20
	MaxArgsDepth = 64
)

var errNotJSON = errors.New("arguments are not valid JSON")

// ArgsHash returns the SHA-256 (64 hex digits) of the canonical form of a JSON document.
//
// Canonical form: object keys sorted by their decoded text (byte order), no whitespace, strings
// re-encoded by encoding/json, arrays in their given order, and each number written exactly as
// it appeared (so 1 and 1.0 differ, and 9007199254740993 is not rounded). Invalid UTF-8 and a
// repeated key, and an unpaired \u surrogate escape, are refused rather than repaired, because
// each would let two different documents share a hash. Errors never quote the arguments.
func ArgsHash(args []byte) (string, error) {
	canon, err := canonicalBytes(args)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:]), nil
}

func canonicalBytes(args []byte) ([]byte, error) {
	if len(args) > MaxArgsBytes {
		return nil, errors.New("arguments are too large")
	}
	if !utf8.Valid(args) {
		return nil, errors.New("arguments are not valid UTF-8")
	}
	if !json.Valid(args) {
		return nil, errNotJSON
	}
	// The decoder turns an unpaired surrogate into U+FFFD without an error.
	if unpairedSurrogate(args) {
		return nil, errors.New("arguments hold an unpaired surrogate escape")
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.UseNumber()
	var out bytes.Buffer
	if err := writeCanonical(dec, &out, 0); err != nil {
		return nil, err
	}
	// Exactly one value: anything after it is refused.
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("arguments hold more than one JSON value")
	}
	return out.Bytes(), nil
}

// unpairedSurrogate reports a \uD800-\uDFFF escape that is not part of a high-low pair. data
// must be valid JSON, so a backslash only occurs inside a string and \u has four hex digits.
func unpairedSurrogate(data []byte) bool {
	unit := func(i int) (uint64, bool) {
		if i+6 > len(data) || data[i] != '\\' || data[i+1] != 'u' {
			return 0, false
		}
		n, err := strconv.ParseUint(string(data[i+2:i+6]), 16, 16)
		return n, err == nil
	}
	for i := 0; i < len(data); i++ {
		if data[i] != '\\' {
			continue
		}
		n, ok := unit(i)
		if !ok {
			i++ // a two-byte escape such as \\ or \"
			continue
		}
		i += 5
		if n >= 0xDC00 && n <= 0xDFFF {
			return true
		}
		if n >= 0xD800 && n <= 0xDBFF {
			low, ok := unit(i + 1)
			if !ok || low < 0xDC00 || low > 0xDFFF {
				return true
			}
			i += 6
		}
	}
	return false
}

func writeCanonical(dec *json.Decoder, out *bytes.Buffer, depth int) error {
	if depth > MaxArgsDepth {
		return errors.New("arguments are nested too deeply")
	}
	tok, err := dec.Token()
	if err != nil {
		return errNotJSON
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			return writeObject(dec, out, depth)
		case '[':
			return writeArray(dec, out, depth)
		}
		return errNotJSON
	case string:
		b, err := json.Marshal(t)
		if err != nil {
			return err
		}
		out.Write(b)
	case json.Number:
		out.WriteString(string(t))
	case bool:
		if t {
			out.WriteString("true")
		} else {
			out.WriteString("false")
		}
	case nil:
		out.WriteString("null")
	default:
		return errNotJSON
	}
	return nil
}

type member struct {
	key string
	val []byte
}

func writeObject(dec *json.Decoder, out *bytes.Buffer, depth int) error {
	var members []member
	seen := map[string]bool{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return errNotJSON
		}
		key, ok := kt.(string)
		if !ok {
			return errNotJSON
		}
		if seen[key] {
			return ErrDuplicateKey // the key is content: not quoted
		}
		seen[key] = true
		var v bytes.Buffer
		if err := writeCanonical(dec, &v, depth+1); err != nil {
			return err
		}
		members = append(members, member{key, v.Bytes()})
	}
	if _, err := dec.Token(); err != nil { // the closing brace
		return errNotJSON
	}
	sort.Slice(members, func(i, j int) bool { return members[i].key < members[j].key })
	out.WriteByte('{')
	for i, m := range members {
		if i > 0 {
			out.WriteByte(',')
		}
		k, err := json.Marshal(m.key)
		if err != nil {
			return err
		}
		out.Write(k)
		out.WriteByte(':')
		out.Write(m.val)
	}
	out.WriteByte('}')
	return nil
}

func writeArray(dec *json.Decoder, out *bytes.Buffer, depth int) error {
	out.WriteByte('[')
	first := true
	for dec.More() {
		if !first {
			out.WriteByte(',')
		}
		first = false
		if err := writeCanonical(dec, out, depth+1); err != nil {
			return err
		}
	}
	if _, err := dec.Token(); err != nil { // the closing bracket
		return errNotJSON
	}
	out.WriteByte(']')
	return nil
}
