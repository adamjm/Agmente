package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeV2 writes a version 2 config, a programs file for the known agents and the folders they
// need, and returns the config path. The body is the whole file.
func writeV2(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{"projects/workspace", "state"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	secrets := filepath.Join(dir, "claude.env")
	if err := os.WriteFile(secrets, []byte("ANTHROPIC_AUTH_TOKEN=x\nANTHROPIC_MODEL=m\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	body = strings.ReplaceAll(body, "{DIR}", dir)
	body = strings.ReplaceAll(body, "{SECRETS}", secrets)
	programs := `{"version":1,"programs":{
		"bob":{"path":"/opt/homebrew/bin/bob"},
		"claude-agent-acp":{"path":"/opt/homebrew/bin/claude-agent-acp"},
		"omp":{"path":"/opt/homebrew/bin/omp"},
		"srt":{"path":"/opt/homebrew/bin/srt"}}}`
	if err := os.WriteFile(filepath.Join(dir, "state", ProgramsFile), []byte(programs), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// v2Body is a config with the three known agents, the assistant's model on localhost.
const v2Body = `{
  "version": 2,
  "projects": "{DIR}/projects",
  "agents": {
    "bob": {},
    "claude": {"secrets": "{SECRETS}"},
    "assistant": {"model": "http://localhost:8000/v1"}
  }
}`

// TestPortsOnlyAgentsAreOmpOnly: the assistant gets its own ports only (D-175); Bob and Claude Code
// keep the local binding they need, so they are not ports-only.
func TestPortsOnlyAgentsAreOmpOnly(t *testing.T) {
	cfg, err := Load(writeV2(t, v2Body))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, id := range []string{"bob", "claude"} {
		r, ok := cfg.Agent(id)
		if !ok {
			t.Fatalf("agent %s is missing", id)
		}
		if r.PortsOnly {
			t.Errorf("%s must not be ports-only", id)
		}
	}
	for _, id := range []string{"assistant", "assistant-shell"} {
		r, ok := cfg.Agent(id)
		if !ok {
			t.Fatalf("agent %s is missing", id)
		}
		if !r.PortsOnly {
			t.Errorf("%s must be ports-only", id)
		}
		if r.Runner.AllowLocalBinding {
			t.Errorf("%s must not be given allowLocalBinding (it is ports-only)", id)
		}
	}
}

// TestBareLocalhostHostIsRefused: a host that means every port on this Mac is never written in
// version 2; localhost:PORT is the form.
func TestBareLocalhostHostIsRefused(t *testing.T) {
	body := `{
  "version": 2,
  "projects": "{DIR}/projects",
  "agents": {
    "bob": {},
    "claude": {"secrets": "{SECRETS}"},
    "assistant": {"model": "http://localhost:8000/v1", "hosts": ["localhost"]}
  }
}`
	_, err := Load(writeV2(t, body))
	if err == nil || !strings.Contains(err.Error(), "agents.assistant.hosts") {
		t.Fatalf("want a refusal naming agents.assistant.hosts, got %v", err)
	}
}

// TestLocalhostPortHostIsAccepted: a model server on a port is named as localhost:PORT.
func TestLocalhostPortHostIsAccepted(t *testing.T) {
	body := `{
  "version": 2,
  "projects": "{DIR}/projects",
  "agents": {
    "bob": {},
    "claude": {"secrets": "{SECRETS}"},
    "assistant": {"model": "http://localhost:8000/v1", "hosts": ["localhost:9000"]}
  }
}`
	cfg, err := Load(writeV2(t, body))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	r, _ := cfg.Agent("assistant")
	if !strings.Contains(strings.Join(r.AllowedDomains, " "), "localhost:9000") {
		t.Fatalf("allowed domains %v", r.AllowedDomains)
	}
}

// TestUnknownKeyIsNamed: an unknown key at any level is refused by its name.
func TestUnknownKeyIsNamed(t *testing.T) {
	cases := map[string]string{
		"top level": `{"version": 2, "projects": "{DIR}/projects", "agents": {"bob": {}}, "nope": 1}`,
		"agent":     `{"version": 2, "projects": "{DIR}/projects", "agents": {"bob": {"nope": 1}}}`,
		"advanced":  `{"version": 2, "projects": "{DIR}/projects", "agents": {"bob": {}}, "advanced": {"nope": 1}}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Load(writeV2(t, body))
			if err == nil || !strings.Contains(err.Error(), "nope") {
				t.Fatalf("want a refusal naming nope, got %v", err)
			}
		})
	}
}

// TestFilesBlockIsIgnoredAndNamed: the signed file URLs are removed; a version 1 file that still
// holds the block loads and the key is reported as ignored.
func TestFilesBlockIsIgnoredAndNamed(t *testing.T) {
	body := `{
  "listen": {"host": "127.0.0.1", "port": 0},
  "tokens": [{"id": "p", "identity": "owner", "sha256": "` + strings.Repeat("c", 64) + `"}],
  "agent": {"command": ["/bin/cat"], "envPassthrough": ["PATH", "HOME"]},
  "runner": {"kind": "host", "allowHost": true},
  "projects": {"roots": ["{DIR}/projects"]},
  "stateDir": "{DIR}/state",
  "files": {"host": "files.example.com"}
}`
	cfg, err := Load(writeV2(t, body))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.IgnoredKeys) != 1 || cfg.IgnoredKeys[0] != "files" {
		t.Fatalf("ignored keys %v", cfg.IgnoredKeys)
	}
}
