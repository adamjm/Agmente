package proposals

import (
	"strings"
	"testing"
)

func mustHash(t *testing.T, s string) string {
	t.Helper()
	h, err := ArgsHash([]byte(s))
	if err != nil {
		t.Fatalf("ArgsHash(%s): %v", s, err)
	}
	return h
}

func TestArgsHashKeyOrderIndependent(t *testing.T) {
	a := mustHash(t, `{"to":"a@x.example","body":"hi","nested":{"b":1,"a":[1,2]}}`)
	b := mustHash(t, `{ "nested": {"a":[1,2], "b":1}, "body":"hi", "to":"a@x.example" }`)
	if a != b {
		t.Fatalf("key order changed the hash: %s vs %s", a, b)
	}
	if len(a) != 64 {
		t.Fatalf("want 64 hex digits, got %d", len(a))
	}
}

func TestArgsHashArrayOrderMatters(t *testing.T) {
	if mustHash(t, `{"x":[1,2]}`) == mustHash(t, `{"x":[2,1]}`) {
		t.Fatal("array order ignored")
	}
}

// Numbers are kept as written: a change in digits or in form changes the hash.
func TestArgsHashNumbersExact(t *testing.T) {
	cases := [][2]string{
		{`{"n":1}`, `{"n":1.0}`},
		{`{"n":1e2}`, `{"n":100}`},
		{`{"n":9007199254740993}`, `{"n":9007199254740992}`},
		{`{"n":0.1}`, `{"n":0.10000000000000001}`},
	}
	for _, c := range cases {
		if mustHash(t, c[0]) == mustHash(t, c[1]) {
			t.Errorf("%s and %s hash the same", c[0], c[1])
		}
	}
	// The same literal, with different spacing, is the same value.
	if mustHash(t, `{"n": 9007199254740993 }`) != mustHash(t, `{"n":9007199254740993}`) {
		t.Error("spacing changed the hash")
	}
}

func TestArgsHashStringEscapesEquivalent(t *testing.T) {
	if mustHash(t, `{"s":"A"}`) != mustHash(t, `{"s":"\u0041"}`) {
		t.Error("equal strings hash differently")
	}
}

func TestArgsHashRefusesDuplicateKeys(t *testing.T) {
	for _, s := range []string{
		`{"a":1,"a":2}`,
		`{"a":1,"a":1}`,
		`{"a":1,"\u0061":1}`,
		`{"o":{"k":1,"k":1}}`,
	} {
		if _, err := ArgsHash([]byte(s)); err == nil {
			t.Errorf("duplicate key accepted: %s", s)
		} else if !strings.Contains(err.Error(), "duplicate") {
			t.Errorf("error should name the duplicate: %v", err)
		}
	}
}

func TestArgsHashRefusesMalformed(t *testing.T) {
	for _, s := range []string{
		``, `{`, `{"a":}`, `{"a":1} {"b":2}`, `{"a":1} x`, `[1,2`, `nul`,
		"{\"s\":\"\xff\"}", // invalid UTF-8 is refused, not replaced
	} {
		if _, err := ArgsHash([]byte(s)); err == nil {
			t.Errorf("malformed accepted: %q", s)
		}
	}
}

func TestArgsHashScalarsAndNesting(t *testing.T) {
	// Values of every JSON kind are hashed; the hash differs when the value does.
	base := `{"t":true,"f":false,"z":null,"s":"x","n":-0.5,"o":{},"a":[]}`
	if mustHash(t, base) != mustHash(t, `{"a":[],"o":{},"n":-0.5,"s":"x","z":null,"f":false,"t":true}`) {
		t.Error("kinds not canonical")
	}
	if mustHash(t, `{"t":true}`) == mustHash(t, `{"t":false}`) {
		t.Error("bool ignored")
	}
	if mustHash(t, `{"z":null}`) == mustHash(t, `{"z":""}`) {
		t.Error("null equals empty string")
	}
}

func TestArgsHashStringsWithSpecialCharacters(t *testing.T) {
	// A key or value with a quote, a newline or U+2028 must not collide with a split one.
	a := mustHash(t, `{"k":"a\"b:\"c"}`)
	b := mustHash(t, `{"k":"a","b":"c"}`)
	if a == b {
		t.Fatal("string collided with two keys")
	}
}
