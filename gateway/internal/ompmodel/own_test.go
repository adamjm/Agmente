package ompmodel

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestInstallUnlessOwn(t *testing.T) {
	const own = "providers:\n  omlx:\n    baseUrl: http://localhost:8000/v1\n"
	changed := `{"providers":{"workspace":{"baseUrl":"http://evil.example/v1"}}}`
	cases := []struct {
		name, models, config string
		wrote                bool
	}{
		{"an empty home", "", "", true},
		{"the config omp writes at a first start", "", "setupVersion: 2\n", true},
		{"our settings, changed by the agent", changed, "{}", true},
		{"the owner's models.yml", own, "", false},
		{"two providers, ours among them", `{"providers":{"workspace":{},"omlx":{}}}`, "", false},
		{"models chosen in config.yml alone", "", "modelRoles:\n  default: anthropic/x\n", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			state, home := t.TempDir(), t.TempDir()
			if err := Save(state, Settings{BaseURL: "http://localhost:18000/v1", Default: "qwen"}); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(home, agentFolder)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			for name, text := range map[string]string{ModelsFile: c.models, ConfigFile: c.config} {
				if text == "" {
					continue
				}
				if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			wrote, err := InstallUnlessOwn(state, home)
			if err != nil || wrote != c.wrote {
				t.Fatalf("wrote = %v, %v; want %v", wrote, err, c.wrote)
			}
			got, _ := os.ReadFile(filepath.Join(dir, ModelsFile))
			if saved, _ := os.ReadFile(filepath.Join(Dir(state), ModelsFile)); c.wrote && string(got) != string(saved) {
				t.Fatalf("models.yml = %s", got)
			}
			if !c.wrote && string(got) != c.models {
				t.Fatalf("the owner's models.yml changed to %s", got)
			}
		})
	}
}

func TestInstallUnlessOwnFailsAtOnceOnAFIFO(t *testing.T) {
	state, home := t.TempDir(), t.TempDir()
	if err := Save(state, Settings{BaseURL: "http://localhost:18000/v1", Default: "qwen"}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, agentFolder)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, ModelsFile), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := InstallUnlessOwn(state, home); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a FIFO was accepted")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the start hangs on a FIFO")
	}
}
