package prodsetup

import (
	"fmt"
	"path/filepath"
	"strconv"

	"acpcode/gateway/internal/jsonv"
)

// Fixed settings of the block (section 3.2).
const (
	refreshSeconds  = 900
	retentionDays   = 7
	assistantName   = "Assistant"
	assistantShell  = "Assistant (shell)"
	assistantDomain = "localhost"
)

// build is the set of values the new config takes from the command.
type build struct {
	ws, runnerID, shellID string
	omp, srt              string
	keyEnv, secretsFile   string
	domain                string   // the sandbox domain of the model server
	allowRead             []string // computed by allowReadFor, added to the shared list
	proxyPort             int
	tz, start, end, early string
	withProductivity      bool
}

// prepare is buildConfig plus the change to the workspace runners' domains and key variable. The
// returned list says what that change adds, for the preview.
func prepare(raw *jsonv.Value, b build) (*jsonv.Value, []string, error) {
	out, err := buildConfig(raw, b)
	if err != nil {
		return nil, nil, err
	}
	ids := []string{b.runnerID, b.shellID}
	if b.runnerID == "" {
		return out, nil, nil
	}
	return out, widenRunners(out, ids, b.domain, b.keyEnv, raw.Get("runner")), nil
}

// widenRunners adds the model server's domain and the key variable to the named runners of a config
// value, and never removes one. A runner with no allowedDomains of its own takes a copy of the shared
// list first. The runners object of top is replaced by a copy; the original values are not changed.
func widenRunners(top *jsonv.Value, ids []string, domain, keyEnv string, shared *jsonv.Value) []string {
	runners := top.Get("runners")
	if runners == nil || runners.Kind != jsonv.Object {
		return nil
	}
	var changes []string
	fresh := cloneObj(runners)
	for _, id := range ids {
		entry := runners.Get(id)
		if entry == nil || entry.Kind != jsonv.Object {
			continue
		}
		newEntry := cloneObj(entry)
		var lines []string
		if domain != "" {
			// The list may sit in the runner's own block (D-167); setting it in both places is refused.
			own := entry.Get("runner")
			list, inOwn := entry.Get("allowedDomains"), false
			if list.IsNull() {
				if list, inOwn = own.Get("allowedDomains"), true; list.IsNull() {
					list, inOwn = shared.Get("allowedDomains"), false
				}
			}
			items := []*jsonv.Value{}
			if list != nil && list.Kind == jsonv.Array {
				items = append(items, list.Arr...)
			}
			if !hasString(items, domain) {
				items = append(items, jsonv.Str(domain))
				wide := &jsonv.Value{Kind: jsonv.Array, Arr: items}
				if inOwn {
					block := cloneObj(own)
					block.Set("allowedDomains", wide)
					newEntry.Set("runner", block)
				} else {
					newEntry.Set("allowedDomains", wide)
				}
				lines = append(lines, fmt.Sprintf("runners.%s: allowedDomains gets %s", id, domain))
			}
		}
		if keyEnv != "" {
			env := entry.Get("envPassthrough")
			items := []*jsonv.Value{}
			if env != nil && env.Kind == jsonv.Array {
				items = append(items, env.Arr...)
			}
			if !hasString(items, keyEnv) {
				items = append(items, jsonv.Str(keyEnv))
				newEntry.Set("envPassthrough", &jsonv.Value{Kind: jsonv.Array, Arr: items})
				lines = append(lines, fmt.Sprintf("runners.%s: envPassthrough gets %s", id, keyEnv))
			}
		}
		if len(lines) > 0 {
			fresh.Set(id, newEntry)
			changes = append(changes, lines...)
		}
	}
	if len(changes) > 0 {
		top.Set("runners", fresh)
	}
	return changes
}

func hasString(items []*jsonv.Value, s string) bool {
	for _, v := range items {
		if str, ok := v.StringValue(); ok && str == s {
			return true
		}
	}
	return false
}

// buildConfig returns the config with the change applied, as a new value. The original is never
// changed. A pre-existing key keeps its place, its value and its number text. An error is a refusal
// that names the runner id in the way.
func buildConfig(raw *jsonv.Value, b build) (*jsonv.Value, error) {
	agentForm := raw.Get("runners").IsNull()
	shared := raw.Get("runner")
	newShared := shared
	var runners *jsonv.Value
	if agentForm {
		agent := raw.Get("agent")
		def := cloneObj(agent)
		if img := shared.Get("image"); !img.IsNull() {
			def.Set("image", img)
			newShared = withoutKey(shared, "image")
		}
		runners = jsonv.Obj()
		runners.Set("default", def)
	} else {
		runners = cloneObj(raw.Get("runners"))
	}
	defaultRunner := raw.Get("defaultRunner")
	if agentForm {
		defaultRunner = jsonv.Str("default") // the single-agent form ignores the key
	} else if defaultRunner.IsNull() {
		if len(runners.Keys) == 1 {
			defaultRunner = jsonv.Str(runners.Keys[0])
		}
	}

	if b.runnerID != "" {
		for _, add := range []struct {
			id   string
			name string
		}{{b.runnerID, assistantName}, {b.shellID, assistantShell}} {
			if entry := runners.Obj[add.id]; entry != nil {
				if !reusable(entry, shared) {
					return nil, fmt.Errorf("runners.%s is already in the config for something else. It is not an omp runner under srt with allowLocalBinding. Rename it in the config, then run setup again", add.id)
				}
				continue
			}
			runners.Set(add.id, b.runnerEntry(add.id, add.name, shared))
		}
		if defaultRunner.IsNull() {
			return nil, fmt.Errorf("defaultRunner could not be set: the config names no runner")
		}
	}

	res := jsonv.Obj()
	for _, k := range raw.Keys {
		switch k {
		case "agent":
			if agentForm {
				res.Set("runners", runners)
			}
		case "runners":
			res.Set("runners", runners)
		case "runner":
			res.Set("runner", newShared)
		case "defaultRunner":
			res.Set("defaultRunner", defaultRunner)
		case "productivity":
			// replaced below when the block is written; kept as it was otherwise
			if !b.withProductivity {
				res.Set(k, raw.Obj[k])
			}
		default:
			res.Set(k, raw.Obj[k])
		}
	}
	if _, ok := raw.Obj["runners"]; !ok && !agentForm {
		res.Set("runners", runners)
	}
	if _, ok := raw.Obj["defaultRunner"]; !ok && !defaultRunner.IsNull() {
		res.Set("defaultRunner", defaultRunner)
	}
	if b.withProductivity {
		res.Set("productivity", b.productivity())
	}
	return res, nil
}

// runnerEntry is one omp runner of the workspace (section 3.2).
func (b build) runnerEntry(id, name string, shared *jsonv.Value) *jsonv.Value {
	e := jsonv.Obj()
	e.Set("name", jsonv.Str(name))
	cmd := &jsonv.Value{Kind: jsonv.Array, Arr: []*jsonv.Value{jsonv.Str(b.omp), jsonv.Str("acp")}}
	e.Set("command", cmd)
	env := &jsonv.Value{Kind: jsonv.Array, Arr: []*jsonv.Value{jsonv.Str("PATH"), jsonv.Str("LANG")}}
	if b.keyEnv != "" {
		env.Arr = append(env.Arr, jsonv.Str(b.keyEnv))
	}
	e.Set("envPassthrough", env)
	if b.secretsFile != "" {
		e.Set("secretsFile", jsonv.Str(b.secretsFile))
	}
	domain := b.domain
	if domain == "" {
		domain = assistantDomain
	}
	e.Set("allowedDomains", &jsonv.Value{Kind: jsonv.Array, Arr: []*jsonv.Value{jsonv.Str(domain)}})
	if len(b.allowRead) > 0 {
		var read []*jsonv.Value
		if ar := shared.Get("allowRead"); ar != nil && ar.Kind == jsonv.Array {
			read = append(read, ar.Arr...)
		}
		for _, p := range b.allowRead {
			read = append(read, jsonv.Str(p))
		}
		e.Set("allowRead", &jsonv.Value{Kind: jsonv.Array, Arr: read})
	}
	rb := jsonv.Obj()
	rb.Set("kind", jsonv.Str("srt"))
	rb.Set("srt", jsonv.Str(b.srt))
	rb.Set("allowLocalBinding", &jsonv.Value{Kind: jsonv.Bool, B: true})
	e.Set("runner", rb)
	return e
}

// productivity is the block itself, keys in the order of section 3.2.
func (b build) productivity() *jsonv.Value {
	p := jsonv.Obj()
	p.Set("workspace", jsonv.Str(b.ws))
	p.Set("runner", jsonv.Str(b.runnerID))
	p.Set("shellRunner", jsonv.Str(b.shellID))
	p.Set("proxyPort", number(b.proxyPort))
	p.Set("timezone", jsonv.Str(b.tz))
	p.Set("workingHours", &jsonv.Value{Kind: jsonv.Array, Arr: []*jsonv.Value{jsonv.Str(b.start), jsonv.Str(b.end)}})
	p.Set("earlyBefore", jsonv.Str(b.early))
	p.Set("refreshSeconds", number(refreshSeconds))
	p.Set("proposalRetentionDays", number(retentionDays))
	return p
}

func number(n int) *jsonv.Value { return &jsonv.Value{Kind: jsonv.Number, Num: strconv.Itoa(n)} }

// reusable reports whether an existing runner already is the workspace's omp runner: its command is
// omp acp, it runs under srt, and it allows local binding (the model proxy). Such a runner is kept
// as it is.
func reusable(entry, shared *jsonv.Value) bool {
	cmd := entry.Get("command")
	if cmd == nil || cmd.Kind != jsonv.Array || len(cmd.Arr) != 2 {
		return false
	}
	bin, _ := cmd.Arr[0].StringValue()
	arg, _ := cmd.Arr[1].StringValue()
	if filepath.Base(bin) != "omp" || arg != "acp" {
		return false
	}
	own := entry.Get("runner")
	kind := own.Get("kind")
	if kind.IsNull() {
		kind = shared.Get("kind")
	}
	local := own.Get("allowLocalBinding")
	if local.IsNull() {
		local = shared.Get("allowLocalBinding")
	}
	k, _ := kind.StringValue()
	return k == "srt" && local != nil && local.Kind == jsonv.Bool && local.B
}

// cloneObj copies an object's keys and values into a new object, so the copy can change without
// changing the original.
func cloneObj(v *jsonv.Value) *jsonv.Value {
	out := jsonv.Obj()
	if v == nil || v.Kind != jsonv.Object {
		return out
	}
	for _, k := range v.Keys {
		out.Set(k, v.Obj[k])
	}
	return out
}

// withoutKey is a copy of an object without one key.
func withoutKey(v *jsonv.Value, key string) *jsonv.Value {
	out := jsonv.Obj()
	for _, k := range v.Keys {
		if k != key {
			out.Set(k, v.Obj[k])
		}
	}
	return out
}
