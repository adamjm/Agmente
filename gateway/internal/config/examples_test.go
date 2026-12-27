package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestExampleConfigLoads loads the shipped example through Load, with its placeholder paths swapped
// for a temp folder, a programs file and a secrets file. The example is what a new install starts
// from, so it must load as written apart from those paths.
func TestExampleConfigLoads(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "config.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	// The productivity workspace is a folder inside the projects root (advanced.productivity).
	for _, d := range []string{"projects/workspace", "state"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	secrets := filepath.Join(dir, "claude.env")
	if err := os.WriteFile(secrets, []byte("ANTHROPIC_AUTH_TOKEN="+testSecretValue+"\nANTHROPIC_MODEL=m\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := strings.NewReplacer(
		"/Users/you/acpcode/claude.env", secrets,
		"/Users/you/acpcode/projects", filepath.Join(dir, "projects"),
	).Replace(string(data))
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	programs := `{"version":1,"programs":{
		"bob":{"path":"/opt/homebrew/bin/bob"},
		"claude-agent-acp":{"path":"/opt/homebrew/bin/claude-agent-acp"},
		"omp":{"path":"/opt/homebrew/bin/omp"},
		"srt":{"path":"/opt/homebrew/bin/srt"}}}`
	if err := os.WriteFile(filepath.Join(dir, "state", ProgramsFile), []byte(programs), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("config.example.json does not load: %v", err)
	}
	if cfg.DefaultRunner != "bob" || len(cfg.Runners) != 4 {
		t.Fatalf("default %q runners %d", cfg.DefaultRunner, len(cfg.Runners))
	}
	if cfg.Productivity == nil {
		t.Fatal("the assistant turns productivity on")
	}
}
