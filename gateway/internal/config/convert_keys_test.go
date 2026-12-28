package config

// Every key the version 1 loader accepts is carried into the new file, named in a note, or refused
// (simplify-build-plan 2.3: nothing is dropped in silence). The last part of the test walks the key
// sets of the loader, so a new key cannot be added without a case here.

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"acpcode/gateway/internal/ompmodel"
)

type m = map[string]any

// keyBase is one old config shape, in a temp folder.
type keyBase struct {
	dir  string
	body m
	opt  ConvertOptions
}

func newKeyBase(t *testing.T, shape string) keyBase {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{"projects/workspace", "projects/builder", "more", "state", "tools"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	secrets := filepath.Join(dir, "tool.env")
	if err := os.WriteFile(secrets, []byte("TOOL_KEY="+convSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ompmodel.Save(filepath.Join(dir, "state"), ompmodel.Settings{BaseURL: "http://localhost:4000/v1", Models: []string{"a"}, Default: "a"}); err != nil {
		t.Fatal(err)
	}
	bob := func() m {
		return m{"command": []any{"/opt/x/bob", "acp", "--accept-license", "--log-level", "warn"},
			"envPassthrough": []any{"PATH", "LANG", "BOB_API_KEY"}}
	}
	tool := func() m {
		return m{"command": []any{"/opt/x/tool"}, "envPassthrough": []any{"PATH", "TOOL_KEY"}, "secretsFile": secrets}
	}
	omp := func(name string) m {
		return m{"name": name, "command": []any{"/opt/x/omp", "acp"}, "envPassthrough": []any{"PATH", "LANG"}}
	}
	body := m{
		"listen":   m{"host": "127.0.0.1", "port": 8788},
		"tokens":   []any{m{"id": "phone", "identity": "owner", "sha256": strings.Repeat("a", 64)}},
		"projects": m{"roots": []any{filepath.Join(dir, "projects")}},
		"stateDir": filepath.Join(dir, "state"),
	}
	srt := m{"kind": "srt", "srt": "/opt/x/srt", "allowedDomains": []any{"bob.ibm.com", "api.us-east.bob.ibm.com", "iam.cloud.ibm.com"},
		"allowRead": []any{"/opt/x"}, "allowLocalBinding": true}
	runners := m{"bob": bob(), "tool": tool()}
	switch shape {
	case "srt":
		body["runner"], body["runners"], body["defaultRunner"] = srt, runners, "bob"
	case "apple", "podman":
		b, tl := bob(), tool()
		b["command"] = []any{"bob", "acp", "--accept-license", "--log-level", "warn"} // in the image
		b["image"], tl["image"] = "img:1", "img:2"
		body["runner"] = m{"kind": shape}
		body["runners"], body["defaultRunner"] = m{"bob": b, "tool": tl}, "bob"
	case "host":
		body["runner"] = m{"kind": "host", "allowHost": true}
		body["runners"], body["defaultRunner"] = runners, "bob"
	case "agent":
		body["runner"] = m{"kind": "podman", "image": "img:1"}
		a := tool()
		body["agent"] = a
	case "prod":
		runners = m{"bob": bob(), "tool": tool(), "assistant": omp("Assistant"), "assistant-shell": omp("Assistant shell")}
		srt["allowedDomains"] = append(srt["allowedDomains"].([]any), "localhost")
		body["runner"], body["runners"], body["defaultRunner"] = srt, runners, "bob"
		body["productivity"] = m{"workspace": filepath.Join(dir, "projects", "workspace"), "runner": "assistant",
			"shellRunner": "assistant-shell", "proxyPort": 8790, "timezone": systemZone(),
			"workingHours": []any{"09:00", "17:00"}, "earlyBefore": "08:00", "refreshSeconds": 900, "proposalRetentionDays": 7}
	default:
		t.Fatal("unknown shape " + shape)
	}
	paths := map[string]string{"podman": "/opt/x/podman", "container": "/opt/x/container"}
	return keyBase{dir: dir, body: body, opt: ConvertOptions{ConfigPath: filepath.Join(dir, "config.json"), ProgramPaths: paths}}
}

func set(body m, path string, v any) {
	parts := strings.Split(path, ".")
	cur := body
	for _, p := range parts[:len(parts)-1] {
		switch next := cur[p].(type) {
		case m:
			cur = next
		case []any:
			cur = next[0].(m)
		default:
			fresh := m{}
			cur[p] = fresh
			cur = fresh
		}
	}
	cur[parts[len(parts)-1]] = v
}

const (
	carried = "carried" // the text of the new files holds want
	noted   = "noted"   // a note holds want
	refused = "refused" // the error holds want
)

type keyCase struct {
	key   string // the loader's key, for the coverage check
	shape string
	path  string
	value any
	how   string
	want  string
	also  func(t *testing.T, b keyBase)
}

func TestConvertEveryOldKeyIsCarriedNotedOrRefused(t *testing.T) {
	cases := []keyCase{
		{key: "version", shape: "srt", path: "version", value: 1, how: carried, want: `"version": 2`},
		{key: "listen.host", shape: "srt", path: "listen.host", value: "::1", how: noted, want: "127.0.0.1"},
		{key: "listen.port", shape: "srt", path: "listen.port", value: 9999, how: carried, want: "9999"},
		{key: "listen.other", shape: "srt", path: "listen.backlog", value: 5, how: noted, want: "listen.backlog"},
		{key: "trustProxy", shape: "srt", path: "trustProxy", value: true, how: carried, want: "gw.example.com",
			also: func(_ *testing.T, b keyBase) {}},
		{key: "tokens.id", shape: "srt", path: "tokens.id", value: "tablet-9", how: carried, want: "tablet-9"},
		{key: "tokens.identity", shape: "srt", path: "tokens.identity", value: "someone", how: carried, want: "someone"},
		{key: "tokens.sha256", shape: "srt", path: "tokens.sha256", value: strings.Repeat("c", 64), how: carried, want: strings.Repeat("c", 64)},
		{key: "tokens.scope", shape: "srt", path: "tokens.scope", value: "intent", how: carried, want: `"intent"`},
		{key: "tokens.other", shape: "srt", path: "tokens.label", value: "x", how: noted, want: "tokens[0].label"},
		{key: "agent.command", shape: "agent", path: "agent.command", value: []any{"/opt/x/other"}, how: carried, want: "/opt/x/other"},
		{key: "agent.envPassthrough", shape: "agent", path: "agent.envPassthrough", value: []any{"PATH", "TOOL_KEY", "MY_VAR"}, how: carried, want: "MY_VAR"},
		{key: "agent.secretsFile", shape: "agent", path: "agent.secretsFile", value: nil, how: carried, want: "tool.env"},
		{key: "agent.other", shape: "agent", path: "agent.allowedDomains", value: []any{"a.example.com"}, how: noted, want: "agent.allowedDomains"},
		{key: "defaultRunner", shape: "srt", path: "defaultRunner", value: "tool", how: carried, want: "\"agents\": {\n    \"tool\""},
		{key: "defaultRunner (agent)", shape: "agent", path: "defaultRunner", value: "x", how: noted, want: "defaultRunner"},
		{key: "runners.name", shape: "srt", path: "runners.tool.name", value: "Special name", how: carried, want: "Special name"},
		{key: "runners.command", shape: "srt", path: "runners.tool.command", value: []any{"/opt/x/tool", "--serve"}, how: carried, want: "--serve"},
		{key: "runners.envPassthrough", shape: "srt", path: "runners.tool.envPassthrough", value: []any{"PATH", "TOOL_KEY", "MY_VAR"}, how: carried, want: "MY_VAR"},
		{key: "runners.secretsFile", shape: "srt", path: "runners.tool.secretsFile", value: nil, how: carried, want: "tool.env"},
		{key: "runners.image", shape: "apple", path: "runners.tool.image", value: "img:9", how: carried, want: "img:9"},
		{key: "runners.allowedDomains", shape: "srt", path: "runners.tool.allowedDomains", value: []any{"z.example.com"}, how: carried, want: "z.example.com"},
		{key: "runners.allowRead", shape: "srt", path: "runners.tool.allowRead", value: []any{"/opt/zzz"}, how: carried, want: "/opt/zzz"},
		{key: "runners.runner", shape: "srt", path: "runners.tool.runner", value: m{"kind": "srt", "allowLocalBinding": false}, how: noted, want: "tool"},
		{key: "runners.other", shape: "srt", path: "runners.tool.colour", value: "red", how: noted, want: "runners.tool.colour"},
		{key: "projects.roots", shape: "srt", path: "projects.roots", value: []any{"PROJECTS", "MORE"}, how: carried, want: "moreProjects"},
		{key: "projects.other", shape: "srt", path: "projects.depth", value: 3, how: noted, want: "projects.depth"},
		{key: "stateDir", shape: "srt", path: "stateDir", value: "OTHERSTATE", how: carried, want: `"stateDir"`},
		{key: "runner.kind", shape: "podman", path: "runner.kind", value: "podman", how: carried, want: `"container"`},
		{key: "runner.allowHost", shape: "host", path: "runner.allowHost", value: true, how: carried, want: "testHost"},
		{key: "runner.image", shape: "agent", path: "runner.image", value: "img:7", how: carried, want: "img:7"},
		{key: "runner.podman", shape: "podman", path: "runner.podman", value: "/opt/y/podman", how: carried, want: "/opt/y/podman"},
		{key: "runner.container", shape: "apple", path: "runner.container", value: "/opt/y/container", how: carried, want: "/opt/y/container"},
		{key: "runner.dns", shape: "apple", path: "runner.dns", value: "10.0.0.2", how: carried, want: "10.0.0.2"},
		{key: "runner.containerUid", shape: "podman", path: "runner.containerUid", value: 1234, how: carried, want: "1234"},
		{key: "runner.containerGid", shape: "podman", path: "runner.containerGid", value: 1235, how: carried, want: "1235"},
		{key: "runner.srt", shape: "srt", path: "runner.srt", value: "/opt/y/srt", how: carried, want: "/opt/y/srt"},
		{key: "runner.allowedDomains", shape: "srt", path: "runner.allowedDomains", value: []any{"bob.ibm.com", "api.us-east.bob.ibm.com", "iam.cloud.ibm.com", "s.example.com"}, how: carried, want: "s.example.com"},
		{key: "runner.allowedDomains", shape: "srt", path: "runners.tool.allowedDomains", value: []any{"z.example.com"}, how: noted, want: "runner.allowedDomains",
			also: func(_ *testing.T, b keyBase) {
				set(b.body, "runners.bob.allowedDomains", []any{"bob.ibm.com", "api.us-east.bob.ibm.com", "iam.cloud.ibm.com"})
			}},
		{key: "runner.allowRead", shape: "srt", path: "runner.allowRead", value: []any{"/opt/shared-read"}, how: carried, want: "/opt/shared-read"},
		{key: "runner.weakerNetworkIsolation", shape: "srt", path: "runner.weakerNetworkIsolation", value: true, how: refused, want: "weakerNetworkIsolation"},
		{key: "runner.allowLocalBinding", shape: "srt", path: "runner.allowLocalBinding", value: true, how: noted, want: "tool reaches only its own ports"},
		{key: "runner.other", shape: "podman", path: "runner.dns", value: "10.0.0.2", how: noted, want: "runner.dns"},
		{key: "files", shape: "srt", path: "files", value: m{"host": "f.example.com"}, how: noted, want: "files block"},
		{key: "push.keyFile", shape: "srt", path: "push", value: "PUSH", how: carried, want: "AuthKey.p8"},
		{key: "git.hosts", shape: "srt", path: "git", value: m{"hosts": []any{"git.example.com"}}, how: carried, want: "git.example.com"},
		{key: "connector.enabled", shape: "srt", path: "connector", value: m{"enabled": true, "publicOrigin": "https://c.example.com"}, how: carried, want: `"enabled": true`},
		{key: "connector.publicOrigin", shape: "srt", path: "connector", value: m{"publicOrigin": "https://c.example.com"}, how: noted, want: "publicOrigin"},
		{key: "connector.port", shape: "srt", path: "connector", value: m{"enabled": true, "publicOrigin": "https://c.example.com", "port": 8799}, how: carried, want: "8799"},
		{key: "connector.allowedOrigins", shape: "srt", path: "connector", value: m{"enabled": true, "publicOrigin": "https://c.example.com", "allowedOrigins": []any{"https://o.example.com"}}, how: carried, want: "o.example.com"},
		{key: "connector.pairingTimeoutSeconds", shape: "srt", path: "connector", value: m{"enabled": true, "publicOrigin": "https://c.example.com", "pairingTimeoutSeconds": 17}, how: carried, want: "17"},
		{key: "connector.limits", shape: "srt", path: "connector", value: m{"enabled": true, "publicOrigin": "https://c.example.com", "limits": m{"promptsPerHour": 21}}, how: carried, want: `"promptsPerHour": 21`},
		{key: "connector.disabled", shape: "srt", path: "connector", value: m{"enabled": false, "port": 8799}, how: noted, want: "port"},
		{key: "builder.path", shape: "srt", path: "builder", value: "BUILDERPATH", how: carried, want: "projects/builder"},
		{key: "builder.node", shape: "srt", path: "builder", value: m{"node": "/opt/x/node"}, how: carried, want: "/opt/x/node"},
		{key: "builder.python", shape: "srt", path: "builder", value: m{"python": "/opt/x/python"}, how: carried, want: "/opt/x/python"},
		{key: "mcpProxyPort", shape: "srt", path: "mcpProxyPort", value: 8795, how: carried, want: "8795"},
		{key: "productivity.workspace", shape: "prod", path: "productivity.workspace", value: "OTHERWS", how: carried, want: "projects/builder"},
		{key: "productivity.runner", shape: "prod", path: "productivity.runner", value: "assistant-shell", how: refused, want: "productivity.runner"},
		{key: "productivity.shellRunner", shape: "prod", path: "productivity.shellRunner", value: "assistant", how: refused, want: "shellRunner"},
		{key: "productivity.proxyPort", shape: "prod", path: "productivity.proxyPort", value: 8797, how: carried, want: "8797"},
		{key: "productivity.timezone", shape: "prod", path: "productivity.timezone", value: "Pacific/Chatham", how: carried, want: "Pacific/Chatham"},
		{key: "productivity.workingHours", shape: "prod", path: "productivity.workingHours", value: []any{"10:00", "16:00"}, how: carried, want: "16:00"},
		{key: "productivity.earlyBefore", shape: "prod", path: "productivity.earlyBefore", value: "07:15", how: carried, want: "07:15"},
		{key: "productivity.refreshSeconds", shape: "prod", path: "productivity.refreshSeconds", value: 601, how: carried, want: "601"},
		{key: "productivity.proposalRetentionDays", shape: "prod", path: "productivity.proposalRetentionDays", value: 13, how: carried, want: "13"},
		{key: "productivity.runners", shape: "prod", path: "productivity.runners", value: []any{"wc"}, how: carried, want: `"wc"`,
			also: func(_ *testing.T, b keyBase) {
				b.body["runners"].(m)["wc"] = m{"command": []any{"/opt/x/claude-agent-acp"}, "envPassthrough": []any{"PATH"}, "allowedDomains": []any{"w.example.com"}}
			}},
	}
	for _, k := range limitKeys {
		if k == "maxAgentsPerIdentity" {
			cases = append(cases, keyCase{key: "limits." + k, shape: "srt", path: "limits." + k, value: 3, how: noted, want: k})
			continue
		}
		cases = append(cases, keyCase{key: "limits." + k, shape: "srt", path: "limits." + k, value: int(defaultLimits[k]) + 1, how: carried, want: k})
	}
	cases = append(cases, keyCase{key: "limits.eventRetentionDays", shape: "srt", path: "limits.eventRetentionDays", value: 30, how: carried, want: "eventRetentionDays"})

	covered := map[string]bool{}
	for _, tc := range cases {
		covered[tc.key] = true
		t.Run(tc.key, func(t *testing.T) {
			b := newKeyBase(t, tc.shape)
			if tc.also != nil {
				tc.also(t, b)
			}
			value := tc.value
			switch value {
			case nil:
				value = filepath.Join(b.dir, "tool.env")
			case "OTHERSTATE":
				value = filepath.Join(b.dir, "more")
			case "PUSH":
				key := filepath.Join(b.dir, "AuthKey.p8")
				writeTestKey(t, key)
				value = m{"keyFile": key, "keyId": "ABCDE12345", "teamId": "ABCDE12345", "topic": "com.example.app"}
			case "BUILDERPATH":
				value = m{"path": filepath.Join(b.dir, "projects", "builder")}
			case "OTHERWS":
				value = filepath.Join(b.dir, "projects", "builder")
			}
			if list, ok := value.([]any); ok && len(list) > 0 && list[0] == "PROJECTS" {
				value = []any{filepath.Join(b.dir, "projects"), filepath.Join(b.dir, "more")}
			}
			set(b.body, tc.path, value)
			opt := b.opt
			if tc.key == "trustProxy" {
				opt.Address = "gw.example.com"
			}
			body, err := json.Marshal(b.body)
			if err != nil {
				t.Fatal(err)
			}
			conv, err := Convert(body, opt)
			switch tc.how {
			case refused:
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("want a refusal with %q, got %v", tc.want, err)
				}
				return
			default:
				if err != nil {
					t.Fatalf("convert: %v\n%s", err, body)
				}
			}
			if tc.how == noted {
				if !slices.ContainsFunc(conv.Notes, func(n string) bool { return strings.Contains(n, tc.want) }) {
					t.Fatalf("no note holds %q: %v\n%s", tc.want, conv.Notes, conv.Config)
				}
				return
			}
			all := string(conv.Config) + string(conv.Programs) + string(conv.Devices)
			if !strings.Contains(all, tc.want) {
				t.Fatalf("%q is not in the new files:\n%s\nnotes: %v", tc.want, all, conv.Notes)
			}
		})
	}

	// Every key the old loader accepts has a case above.
	var keys []string
	add := func(prefix string, set map[string]bool) {
		for k := range maps.Keys(set) {
			keys = append(keys, prefix+k)
		}
	}
	add("listen.", oldListenKeys)
	add("tokens.", oldTokenKeys)
	add("agent.", oldAgentKeys)
	add("runners.", oldRunnerKeys)
	add("projects.", oldProjectKeys)
	add("connector.", connectorKeys)
	add("productivity.", productivityKeys)
	add("builder.", builderKeys)
	add("git.", map[string]bool{"hosts": true})
	for _, ks := range runnerKeys {
		for _, k := range ks {
			keys = append(keys, "runner."+k)
		}
	}
	keys = append(keys, "runner.kind", "runner.allowHost", "runner.image", "push.keyFile", "files")
	for k := range maps.Keys(oldTopKeys) {
		switch k {
		case "listen", "tokens", "agent", "runners", "projects", "connector", "productivity", "builder", "git", "runner", "limits", "push":
			continue // covered by their own keys
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range slices.Compact(keys) {
		if !covered[k] {
			t.Errorf("no case for the old key %s", k)
		}
	}
}

// writeTestKey makes a placeholder key file: the config check reads only its path.
func writeTestKey(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}
}
