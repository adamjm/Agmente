package config

// K3: nothing an agent can write may become the config, the programs, the devices or a secrets
// file, whose ANTHROPIC_BASE_URL sets Claude's allowed host.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpcode/gateway/internal/devices"
)

func TestV2RefusesFilesAnAgentCouldWrite(t *testing.T) {
	outside := func(t *testing.T) string {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return dir
	}
	cases := map[string]func(t *testing.T, path, dir string) (load, want string){
		"config linked into a project": func(t *testing.T, path, dir string) (string, string) {
			inside := filepath.Join(dir, "projects", "config.json")
			must(t, os.Rename(path, inside))
			must(t, os.Symlink(inside, path))
			return path, "config file"
		},
		"config behind a link that a project holds": func(t *testing.T, path, dir string) (string, string) {
			elsewhere := outside(t)
			must(t, os.Rename(path, filepath.Join(elsewhere, "config.json")))
			must(t, os.Rename(filepath.Join(dir, "state"), filepath.Join(elsewhere, "state")))
			link := filepath.Join(dir, "projects", "link")
			must(t, os.Symlink(elsewhere, link))
			return filepath.Join(link, "config.json"), "config file"
		},
		"secrets behind a link that a project holds": func(t *testing.T, path, dir string) (string, string) {
			link := filepath.Join(dir, "projects", "s")
			must(t, os.Symlink(dir, link))
			body, err := os.ReadFile(path)
			must(t, err)
			must(t, os.WriteFile(path, []byte(strings.Replace(string(body), filepath.Join(dir, "claude.env"), filepath.Join(link, "claude.env"), 1)), 0o600))
			return path, "agents.claude.secrets"
		},
		"secrets in an agent's home": func(t *testing.T, path, dir string) (string, string) {
			home := filepath.Join(dir, "state", "homes", "p1")
			must(t, os.MkdirAll(home, 0o700))
			must(t, os.Rename(filepath.Join(dir, "claude.env"), filepath.Join(home, "claude.env")))
			body, err := os.ReadFile(path)
			must(t, err)
			must(t, os.WriteFile(path, []byte(strings.Replace(string(body), filepath.Join(dir, "claude.env"), filepath.Join(home, "claude.env"), 1)), 0o600))
			return path, "agents.claude.secrets"
		},
		"config in an agent's home": func(t *testing.T, path, dir string) (string, string) {
			home := filepath.Join(dir, "state", "homes", "p1")
			must(t, os.MkdirAll(home, 0o700))
			body, err := os.ReadFile(path)
			must(t, err)
			moved := strings.Replace(string(body), `"version": 2,`, `"version": 2, "advanced": {"stateDir": "`+filepath.Join(dir, "state")+`"},`, 1)
			must(t, os.WriteFile(filepath.Join(home, "config.json"), []byte(moved), 0o600))
			return filepath.Join(home, "config.json"), "config file"
		},
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			written := writeV2(t, v2Body)
			dir, err := filepath.EvalSymlinks(filepath.Dir(written))
			must(t, err)
			path := filepath.Join(dir, "config.json")
			body, err := os.ReadFile(path)
			must(t, err)
			must(t, os.WriteFile(path, []byte(strings.ReplaceAll(string(body), filepath.Dir(written), dir)), 0o600))
			load, want := arrange(t, path, dir)
			_, err = Load(load)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("want a refusal naming %q, got %v", want, err)
			}
		})
	}
}

// A version 1 file keeps working with its state folder inside a project root, but not once that
// folder holds a device list an agent could add to.
func TestV1DevicesInsideAProjectAreRefused(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	state := filepath.Join(dir, "projects", "state")
	must(t, os.MkdirAll(state, 0o700))
	body := `{"listen": {"host": "127.0.0.1", "port": 0}, "tokens": [{"id": "p", "identity": "owner", "sha256": "` + strings.Repeat("a", 64) + `"}],
		"agent": {"command": ["/bin/cat"]}, "projects": {"roots": ["` + filepath.Join(dir, "projects") + `"]}, "stateDir": "` + state + `",
		"runner": {"kind": "host", "allowHost": true}}`
	path := filepath.Join(dir, "config.json")
	must(t, os.WriteFile(path, []byte(body), 0o600))
	if _, err := Load(path); err != nil {
		t.Fatalf("a version 1 file without a device list: %v", err)
	}
	must(t, devices.Write(state, []devices.Device{{ID: "x", Identity: "owner", SHA256: strings.Repeat("b", 64)}}))
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "devices.json") {
		t.Fatalf("want a refusal, got %v", err)
	}
}

// A device list that is missing or empty is allowed; an empty or damaged file stops the start.
func TestV2DeviceListAtLoad(t *testing.T) {
	for name, tc := range map[string]struct {
		content *string
		ok      bool
	}{
		"missing":    {nil, true},
		"empty list": {ptr(`{"version":1,"devices":[]}`), true},
		"zero bytes": {ptr(""), false},
		"damaged":    {ptr(`{"version":1,"devices":[`), false},
		"trailing":   {ptr(`{"version":1,"devices":[]}]`), false},
		"version":    {ptr(`{"version":2,"devices":[]}`), false},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeV2(t, v2Body)
			state := filepath.Join(filepath.Dir(path), "state")
			if tc.content != nil {
				must(t, os.WriteFile(devices.Path(state), []byte(*tc.content), 0o600))
			}
			cfg, err := Load(path)
			if tc.ok != (err == nil) {
				t.Fatalf("err = %v", err)
			}
			if tc.ok && len(cfg.Tokens) != 0 {
				t.Fatalf("tokens: %v", cfg.Tokens)
			}
		})
	}
}

func ptr(s string) *string { return &s }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Claude's one host comes from ANTHROPIC_BASE_URL in its secrets file, else Anthropic's. The value
// is never shown.
func TestClaudeHostFromSecrets(t *testing.T) {
	for name, tc := range map[string]struct{ base, want, refused string }{
		"no base URL":       {"", "api.anthropic.com", ""},
		"port and path":     {"http://models.example.com:8080/api/v1", "models.example.com:8080", ""},
		"https":             {"https://Models.Example.com/", "models.example.com", ""},
		"localhost":         {"http://localhost:4000", "localhost:4000", ""},
		"localhost no port": {"http://localhost", "localhost:80", ""},
		"loopback IP":       {"http://127.0.0.1:4000/v1", "localhost:4000", ""},
		"remote IP":         {"http://10.1.2.3:4000", "", "agents.claude.secrets"},
		"not a URL":         {"models.example.com", "", "agents.claude.secrets"},
		"user in URL":       {"https://k-secretvalue@models.example.com", "", "agents.claude.secrets"},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeV2(t, v2Body)
			body := "ANTHROPIC_AUTH_TOKEN=x\n"
			if tc.base != "" {
				body += "ANTHROPIC_BASE_URL=" + tc.base + "\n"
			}
			must(t, os.WriteFile(filepath.Join(filepath.Dir(path), "claude.env"), []byte(body), 0o600))
			cfg, err := Load(path)
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("want a refusal naming %q, got %v", tc.refused, err)
				}
				if strings.Contains(err.Error(), "secretvalue") || strings.Contains(err.Error(), "10.1.2.3") {
					t.Fatalf("the value is shown: %v", err)
				}
				return
			}
			must(t, err)
			claude, _ := cfg.Agent("claude")
			if len(claude.AllowedDomains) != 1 || claude.AllowedDomains[0] != tc.want {
				t.Fatalf("hosts %v, want %s", claude.AllowedDomains, tc.want)
			}
		})
	}
}
