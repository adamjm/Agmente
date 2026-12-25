package mcpservers

// The admin's edit of one entry (D-163, FR-72). ParseSubmitted reads the entry text strictly: one JSON
// object, no key that differs from another only by case, no field the list does not have, no data
// after the object. Plan resolves the secret values that were left out, so a changed server never gets
// a stored secret sent to a new place, and says whether the server's tool rules must go first.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// MaxEntryBytes bounds the entry text the admin sends, above the largest entry the list accepts.
const MaxEntryBytes = 300 * 1024

var (
	// ErrSecretsNeeded means a change that could send a secret to a new host came without the secret.
	ErrSecretsNeeded = errors.New("the secret values must be sent again for this change")
	// ErrAgentTool means an edit tried to change what an imported agent tool runs.
	ErrAgentTool = errors.New("this is an agent's tool: only its name, allowed domains and default can change; import a new version instead")
	// ErrSecretMissing means a header or variable was named without a value, and none is stored.
	ErrSecretMissing = errors.New("a header or variable has no value")
)

// Submitted is an entry as an admin sends it: the Input, and which secret fields it leaves to the
// stored values.
type Submitted struct {
	In Input
	// Keep names the secret lists that were absent or null: "args", "headers" or "env". They keep the
	// stored values of the server, if it is the same kind of server.
	Keep map[string]bool
	// NoValue names, per list ("headers" or "env"), the pairs given with a name and no value. Each keeps
	// the stored value of the same name.
	NoValue map[string][]string
}

// ParseSubmitted reads one entry. Errors name the problem, never a value.
func ParseSubmitted(data []byte) (Submitted, error) {
	var sub Submitted
	if len(data) > MaxEntryBytes || !json.Valid(data) {
		return sub, fmt.Errorf("%w: the entry is not one JSON object", ErrInvalid)
	}
	if err := uniqueKeys(json.NewDecoder(bytes.NewReader(data))); err != nil {
		return sub, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sub.In); err != nil {
		return sub, fmt.Errorf("%w: the entry has a field the list does not have, or a value of the wrong type", ErrInvalid)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return sub, fmt.Errorf("%w: the entry is not one JSON object", ErrInvalid)
	}
	sub.Keep = map[string]bool{}
	for _, f := range []string{"args", "headers", "env"} {
		v, ok := lookupCI(raw, f)
		if !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			sub.Keep[f] = true
		}
	}
	sub.NoValue = map[string][]string{}
	for _, f := range []string{"headers", "env"} {
		v, ok := lookupCI(raw, f)
		if !ok {
			continue
		}
		var items []map[string]json.RawMessage
		if json.Unmarshal(v, &items) != nil {
			continue // a wrong type was refused above
		}
		var pairs []Pair
		if f == "headers" {
			pairs = sub.In.Headers
		} else {
			pairs = sub.In.Env
		}
		for i, item := range items {
			if i >= len(pairs) {
				break
			}
			if val, ok := lookupCI(item, "value"); !ok || bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
				sub.NoValue[f] = append(sub.NoValue[f], pairs[i].Name)
			}
		}
	}
	return sub, nil
}

// lookupCI finds a key of one object ignoring case, as encoding/json does for struct fields.
func lookupCI(m map[string]json.RawMessage, key string) (json.RawMessage, bool) {
	for k, v := range m {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return nil, false
}

// uniqueKeys walks one valid JSON value and refuses an object with two keys that differ at most by
// case, so a repeated field cannot show one value and store another.
func uniqueKeys(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	open, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	var seen []string
	for dec.More() {
		if open == '{' {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			name, _ := key.(string)
			if slices.ContainsFunc(seen, func(s string) bool { return strings.EqualFold(s, name) }) {
				return errors.New("a key is repeated")
			}
			seen = append(seen, name)
		}
		if err := uniqueKeys(dec); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

// Change says what a planned put does to the server that already holds its id.
type Change struct {
	// Forget is true when what runs changes: a transport, URL, command, sandbox, allowed domains, an
	// argument or an environment value. The server's tool rules must go before the change is stored, so
	// a changed server starts all Off (FR-55, D-107).
	Forget bool
	// Rekey is true when the secrets had to be sent again: a change of what runs could send a stored
	// secret to a new place.
	Rekey bool
}

// Plan resolves the secrets of a submitted entry against the stored entry with the same id, and says
// what the change does. A list left out or null keeps the stored list, when the server is the same
// kind. A pair given with a name and no value keeps the stored value of that name. When what runs
// changes (also the arguments or a variable of a stdio server), every secret must be sent again
// (ErrSecretsNeeded). ErrNotFound is an id the list lacks.
func (t *Txn) Plan(sub Submitted) (Input, Change, error) {
	in := sub.In
	var old Full
	exists := false
	if in.ID != "" {
		if old, exists = t.Full(in.ID); !exists {
			return in, Change{}, ErrNotFound
		}
	}
	var ch Change
	// An imported agent tool: the phone never sees its program, so an edit that names none keeps it.
	// New allowed domains still send its tools to Off.
	if exists && strings.HasPrefix(old.Entry.Source, "agent:") && in.Transport == old.Entry.Transport && in.Command == "" &&
		(in.Sandbox == "" || in.Sandbox == old.Entry.Sandbox) && len(in.Args) == 0 && len(in.Env) == 0 {
		in.Command, in.Sandbox, in.SignInHelp = old.Entry.Command, old.Entry.Sandbox, old.Entry.SignInHelp
		in.Args, in.Env = slices.Clone(old.Secrets.Args), slices.Clone(old.Secrets.Env)
		ch.Forget = !slices.Equal(old.Entry.AllowedDomains, in.AllowedDomains)
		return in, ch, nil
	}
	if exists {
		ch.Rekey = old.Entry.Transport != in.Transport || old.Entry.URL != in.URL || old.Entry.Command != in.Command ||
			old.Entry.SandboxMode() != (Entry{Sandbox: in.Sandbox}).SandboxMode() || !slices.Equal(old.Entry.AllowedDomains, in.AllowedDomains)
	}
	var oldArgs []string
	var oldHeaders, oldEnv []Pair
	if exists && old.Entry.Transport == "stdio" {
		oldArgs, oldEnv = old.Secrets.Args, old.Secrets.Env
	}
	if exists && old.Entry.Transport == "http" {
		oldHeaders = old.Secrets.Headers
	}
	// The arguments and the environment decide what a program does with its secrets, so new ones do
	// not get a stored value either: `node -e ...` or NODE_OPTIONS could send it anywhere.
	if exists && old.Entry.Transport == "stdio" && in.Transport == "stdio" {
		if !sub.Keep["args"] && !slices.Equal(in.Args, oldArgs) {
			ch.Rekey = true
		}
		if !sub.Keep["env"] {
			for _, p := range in.Env {
				if slices.Contains(sub.NoValue["env"], p.Name) {
					continue
				}
				if v, ok := storedValue(oldEnv, p.Name); !ok || v != p.Value {
					ch.Rekey = true
				}
			}
		}
	}
	if in.Transport == "stdio" {
		if sub.Keep["args"] {
			if ch.Rekey && len(oldArgs) > 0 {
				return in, ch, ErrSecretsNeeded
			}
			in.Args = oldArgs
		}
		env, err := fillPairs(in.Env, sub.Keep["env"], sub.NoValue["env"], oldEnv, ch.Rekey)
		if err != nil {
			return in, ch, err
		}
		in.Env = env
	}
	if in.Transport == "http" {
		headers, err := fillPairs(in.Headers, sub.Keep["headers"], sub.NoValue["headers"], oldHeaders, ch.Rekey)
		if err != nil {
			return in, ch, err
		}
		in.Headers = headers
	}
	if exists {
		ch.Forget = ch.Rekey || !slices.Equal(in.Args, oldArgs) || !pairsEqual(in.Env, oldEnv)
	}
	return in, ch, nil
}

// fillPairs resolves one pair list. A list left out keeps the stored pairs; a pair with no value keeps
// the stored value of its name. Under a rekey neither may keep a secret, so both refuse.
func fillPairs(given []Pair, keep bool, noValue []string, stored []Pair, rekey bool) ([]Pair, error) {
	if keep {
		if rekey && len(stored) > 0 {
			return nil, ErrSecretsNeeded
		}
		return slices.Clone(stored), nil
	}
	if len(noValue) == 0 {
		return given, nil
	}
	if rekey {
		return nil, ErrSecretsNeeded
	}
	out := slices.Clone(given)
	for i := range out {
		if !slices.Contains(noValue, out[i].Name) {
			continue
		}
		val, ok := storedValue(stored, out[i].Name)
		if !ok {
			return nil, ErrSecretMissing
		}
		out[i].Value = val
	}
	return out, nil
}

func storedValue(stored []Pair, name string) (string, bool) {
	for _, p := range stored {
		if p.Name == name {
			return p.Value, true
		}
	}
	return "", false
}

// pairsEqual compares two pair lists by name and value, in order.
func pairsEqual(a, b []Pair) bool { return slices.Equal(a, b) }
