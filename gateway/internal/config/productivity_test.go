package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpcode/gateway/internal/jsonv"
)

// prodFixture is a full gateway config with an srt runner and three runners: two omp runners
// (the productivity pair) and one Bob runner. Each test copies it and changes one thing.
type prodFixture struct {
	root, state, workspace string
}

func newProdFixture(t *testing.T) prodFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	ws := filepath.Join(root, "assistant")
	if err := os.Mkdir(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	return prodFixture{root: root, state: state, workspace: ws}
}

// base is the full config without a productivity block.
func (f prodFixture) base() map[string]any {
	return map[string]any{
		"listen":   map[string]any{"host": "127.0.0.1", "port": 8788},
		"tokens":   []any{map[string]any{"id": "phone", "identity": "owner", "sha256": strings.Repeat("a", 64)}},
		"projects": map[string]any{"roots": []any{f.root}},
		"stateDir": f.state,
		"runner": map[string]any{
			"kind": "srt", "srt": "/opt/homebrew/bin/srt",
			"allowedDomains":    []any{"api.example.com"},
			"allowLocalBinding": true,
		},
		"runners": map[string]any{
			"assistant":       map[string]any{"name": "Assistant", "command": []any{"omp", "acp"}, "envPassthrough": []any{"PATH", "HOME"}},
			"assistant-shell": map[string]any{"name": "Assistant shell", "command": []any{"/usr/local/bin/omp", "acp"}, "envPassthrough": []any{"PATH"}},
			"bob":             map[string]any{"command": []any{"bob", "acp"}, "envPassthrough": []any{"PATH"}},
		},
		"defaultRunner": "bob",
	}
}

// prod is a valid productivity block for the fixture.
func (f prodFixture) prod() map[string]any {
	return map[string]any{
		"workspace":             f.workspace,
		"runner":                "assistant",
		"shellRunner":           "assistant-shell",
		"proxyPort":             8790,
		"timezone":              "Europe/London",
		"workingHours":          []any{"09:00", "18:00"},
		"earlyBefore":           "08:30",
		"refreshSeconds":        900,
		"proposalRetentionDays": 7,
	}
}

// load writes a config map as JSON and validates it the way Load does.
func load(t *testing.T, m map[string]any) (*Config, error) {
	t.Helper()
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := jsonv.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return Validate(raw)
}

func TestProductivityAbsentBlockChangesNothing(t *testing.T) {
	f := newProdFixture(t)
	cfg, err := load(t, f.base())
	if err != nil {
		t.Fatalf("config without a productivity block refused: %v", err)
	}
	if cfg.Productivity != nil {
		t.Fatalf("absent block must leave Productivity nil, got %+v", cfg.Productivity)
	}
	// A null block is also absent.
	m := f.base()
	m["productivity"] = nil
	cfg, err = load(t, m)
	if err != nil || cfg.Productivity != nil {
		t.Fatalf("null block: err %v, productivity %+v", err, cfg.Productivity)
	}
}

func TestProductivityValidBlockIsRead(t *testing.T) {
	f := newProdFixture(t)
	m := f.base()
	m["productivity"] = f.prod()
	cfg, err := load(t, m)
	if err != nil {
		t.Fatalf("valid productivity block refused: %v", err)
	}
	p := cfg.Productivity
	if p == nil {
		t.Fatal("productivity block not read")
	}
	if p.Workspace != f.workspace || p.Runner != "assistant" || p.ShellRunner != "assistant-shell" {
		t.Fatalf("ids and workspace: %+v", p)
	}
	if p.ProxyPort != 8790 || p.Timezone != "Europe/London" || p.WorkingStart != "09:00" || p.WorkingEnd != "18:00" {
		t.Fatalf("ports, zone and hours: %+v", p)
	}
	if p.EarlyBefore != "08:30" || p.RefreshSeconds != 900 || p.ProposalRetentionDays != 7 {
		t.Fatalf("early, refresh and retention: %+v", p)
	}
}

// Each case changes one thing and must be refused, naming the field the owner has to fix.
func TestProductivityRefusals(t *testing.T) {
	type tc struct {
		name   string
		want   string // a substring of the error
		change func(f prodFixture, m map[string]any)
	}
	setProd := func(m map[string]any, key string, value any) {
		m["productivity"].(map[string]any)[key] = value
	}
	setCommand := func(m map[string]any, id string, argv ...any) {
		m["runners"].(map[string]any)[id].(map[string]any)["command"] = argv
	}
	cases := []tc{
		{"unknown key", "productivity.extra is not a known key", func(f prodFixture, m map[string]any) {
			setProd(m, "extra", true)
		}},
		{"missing workspace", "productivity.workspace", func(f prodFixture, m map[string]any) {
			delete(m["productivity"].(map[string]any), "workspace")
		}},
		{"relative workspace", "productivity.workspace", func(f prodFixture, m map[string]any) {
			setProd(m, "workspace", "assistant")
		}},
		{"workspace does not exist", "productivity.workspace", func(f prodFixture, m map[string]any) {
			setProd(m, "workspace", filepath.Join(f.root, "missing"))
		}},
		{"workspace outside the roots", "productivity.workspace", func(f prodFixture, m map[string]any) {
			outside := t.TempDir()
			setProd(m, "workspace", outside)
		}},
		{"workspace reached through a link outside the roots", "productivity.workspace", func(f prodFixture, m map[string]any) {
			outside := t.TempDir()
			link := filepath.Join(f.root, "linked")
			if err := os.Symlink(outside, link); err != nil {
				t.Fatal(err)
			}
			setProd(m, "workspace", link)
		}},
		{"runner not configured", "productivity.runner", func(f prodFixture, m map[string]any) {
			setProd(m, "runner", "nope")
		}},
		{"runner is not an omp command", "productivity.runner", func(f prodFixture, m map[string]any) {
			setProd(m, "runner", "bob")
		}},
		{"shell runner is not configured", "productivity.shellRunner", func(f prodFixture, m map[string]any) {
			setProd(m, "shellRunner", "ghost")
		}},
		{"shell runner is not an omp command", "productivity.shellRunner", func(f prodFixture, m map[string]any) {
			setProd(m, "shellRunner", "bob")
		}},
		{"runner kind is not srt", "runner.kind", func(f prodFixture, m map[string]any) {
			m["runner"] = map[string]any{"kind": "host", "allowHost": true}
		}},
		{"allowLocalBinding off", "runner.allowLocalBinding", func(f prodFixture, m map[string]any) {
			m["runner"].(map[string]any)["allowLocalBinding"] = false
		}},
		{"proxy port missing", "productivity.proxyPort", func(f prodFixture, m map[string]any) {
			delete(m["productivity"].(map[string]any), "proxyPort")
		}},
		{"proxy port zero", "productivity.proxyPort", func(f prodFixture, m map[string]any) {
			setProd(m, "proxyPort", 0)
		}},
		{"proxy port too large", "productivity.proxyPort", func(f prodFixture, m map[string]any) {
			setProd(m, "proxyPort", 70000)
		}},
		{"proxy port equal to listen.port", "productivity.proxyPort", func(f prodFixture, m map[string]any) {
			setProd(m, "proxyPort", 8788)
		}},
		{"proxy port equal to connector.port", "productivity.proxyPort", func(f prodFixture, m map[string]any) {
			setProd(m, "proxyPort", 8789)
			m["connector"] = map[string]any{"enabled": false, "port": 8789}
		}},
		{"unknown time zone", "productivity.timezone", func(f prodFixture, m map[string]any) {
			setProd(m, "timezone", "Not/AZone")
		}},
		{"empty time zone", "productivity.timezone", func(f prodFixture, m map[string]any) {
			setProd(m, "timezone", "")
		}},
		{"working hours with one time", "productivity.workingHours", func(f prodFixture, m map[string]any) {
			setProd(m, "workingHours", []any{"09:00"})
		}},
		{"working hours not HH:MM", "productivity.workingHours", func(f prodFixture, m map[string]any) {
			setProd(m, "workingHours", []any{"9:00", "18:00"})
		}},
		{"working hours out of range", "productivity.workingHours", func(f prodFixture, m map[string]any) {
			setProd(m, "workingHours", []any{"09:00", "24:00"})
		}},
		{"working hours end before start", "productivity.workingHours", func(f prodFixture, m map[string]any) {
			setProd(m, "workingHours", []any{"18:00", "09:00"})
		}},
		{"working hours equal", "productivity.workingHours", func(f prodFixture, m map[string]any) {
			setProd(m, "workingHours", []any{"09:00", "09:00"})
		}},
		{"early before not HH:MM", "productivity.earlyBefore", func(f prodFixture, m map[string]any) {
			setProd(m, "earlyBefore", "25:00")
		}},
		{"refresh zero", "productivity.refreshSeconds", func(f prodFixture, m map[string]any) {
			setProd(m, "refreshSeconds", 0)
		}},
		{"refresh as text", "productivity.refreshSeconds", func(f prodFixture, m map[string]any) {
			setProd(m, "refreshSeconds", "900")
		}},
		{"retention zero", "productivity.proposalRetentionDays", func(f prodFixture, m map[string]any) {
			setProd(m, "proposalRetentionDays", 0)
		}},
		{"productivity is not an object", "productivity must be an object", func(f prodFixture, m map[string]any) {
			m["productivity"] = "yes"
		}},
		{"same runner twice", "productivity.shellRunner must differ", func(f prodFixture, m map[string]any) {
			setProd(m, "shellRunner", "assistant")
		}},
		{"runner with an extra flag", "productivity.runner", func(f prodFixture, m map[string]any) {
			setCommand(m, "assistant", "omp", "acp", "--approval-mode=yolo")
		}},
		{"runner without acp", "productivity.runner", func(f prodFixture, m map[string]any) {
			setCommand(m, "assistant", "omp")
		}},
		{"relative omp path", "productivity.runner", func(f prodFixture, m map[string]any) {
			setCommand(m, "assistant", "./omp", "acp")
		}},
		{"omp inside a project root", "productivity.runner", func(f prodFixture, m map[string]any) {
			setCommand(m, "assistant", filepath.Join(f.root, "bin", "omp"), "acp")
		}},
		{"omp inside the state folder", "productivity.shellRunner", func(f prodFixture, m map[string]any) {
			setCommand(m, "assistant-shell", filepath.Join(f.state, "omp"), "acp")
		}},
		{"runner secrets inside a project root", "secretsFile must lie outside", func(f prodFixture, m map[string]any) {
			secrets := filepath.Join(f.workspace, "omp.env")
			if err := os.WriteFile(secrets, []byte("PATH_X=1\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			r := m["runners"].(map[string]any)["assistant"].(map[string]any)
			r["secretsFile"] = secrets
			r["envPassthrough"] = []any{"PATH_X"}
		}},
		{"allowRead inside the state folder", "allowRead must not contain", func(f prodFixture, m map[string]any) {
			m["runners"].(map[string]any)["assistant"].(map[string]any)["allowRead"] = []any{filepath.Join(f.state, "homes")}
		}},
		{"shared allowRead above the state folder", "allowRead must not contain", func(f prodFixture, m map[string]any) {
			m["runner"].(map[string]any)["allowRead"] = []any{filepath.Dir(f.state)}
		}},
		{"workspace is a project root", "below a project root", func(f prodFixture, m map[string]any) {
			setProd(m, "workspace", f.root)
		}},
		{"workspace contains another root", "below a project root", func(f prodFixture, m map[string]any) {
			inner := filepath.Join(f.workspace, "code")
			if err := os.Mkdir(inner, 0o755); err != nil {
				t.Fatal(err)
			}
			m["projects"] = map[string]any{"roots": []any{f.root, inner}}
		}},
		{"workspace is a file", "must be a folder", func(f prodFixture, m map[string]any) {
			file := filepath.Join(f.root, "file")
			if err := os.WriteFile(file, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			setProd(m, "workspace", file)
		}},
		{"workspace contains the state folder", "state folder (stateDir)", func(f prodFixture, m map[string]any) {
			m["stateDir"] = filepath.Join(f.workspace, "state") // not made yet
		}},
		{"workspace inside the state folder", "state folder (stateDir)", func(f prodFixture, m map[string]any) {
			m["stateDir"] = f.root
		}},
		{"local time zone", "productivity.timezone", func(f prodFixture, m map[string]any) {
			setProd(m, "timezone", "Local")
		}},
		{"retention too large", "productivity.proposalRetentionDays", func(f prodFixture, m map[string]any) {
			setProd(m, "proposalRetentionDays", 3651)
		}},
		{"refresh too large", "productivity.refreshSeconds", func(f prodFixture, m map[string]any) {
			setProd(m, "refreshSeconds", 86401)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newProdFixture(t)
			m := f.base()
			m["productivity"] = f.prod()
			if c.name == "productivity is not an object" {
				m["productivity"] = "yes"
			}
			c.change(f, m)
			_, err := load(t, m)
			if err == nil {
				t.Fatalf("refused case accepted: %s", c.name)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error does not name %q:\n%v", c.want, err)
			}
		})
	}
}

// A Mac's file system ignores case, so a root written in another case is still that root.
func TestProductivityWorkspaceRootInAnotherCase(t *testing.T) {
	f := newProdFixture(t)
	inner := filepath.Join(f.workspace, "code")
	if err := os.Mkdir(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	upper := filepath.Join(f.root, "ASSISTANT", "code")
	if _, err := os.Stat(upper); err != nil {
		t.Skip("case-sensitive file system")
	}
	m := f.base()
	m["projects"] = map[string]any{"roots": []any{f.root, upper}}
	m["productivity"] = f.prod()
	if _, err := load(t, m); err == nil || !strings.Contains(err.Error(), "below a project root") {
		t.Fatalf("workspace holding a root in another case accepted: %v", err)
	}
}
