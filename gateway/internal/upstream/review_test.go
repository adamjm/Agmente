package upstream

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// An agent tool's sandbox denies the whole state folder, so a file made after the start (a temporary
// copy of the secrets, a new database file) cannot be read, and allows the tool's folder again.
func TestAgentToolSettingsDenyTheWholeStateFolder(t *testing.T) {
	state, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(state, "agent-tools", strings.Repeat("a", 64))
	if err := os.MkdirAll(tool, 0o700); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(tool, "server.mjs")
	if err := os.WriteFile(entry, nil, 0o400); err != nil {
		t.Fatal(err)
	}
	p := &plan{state: state, toolDir: tool, home: filepath.Join(state, "mcp-home", "x"), argv: []string{"/bin/sh", entry}, cmdPath: "/bin/sh", dir: state}
	p.entry.ID = strings.Repeat("b", 32)
	path, err := writeSettings(p)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s settingsView
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.Filesystem.DenyRead, state) {
		t.Errorf("the state folder is not denied: %v", s.Filesystem.DenyRead)
	}
	if !slices.Contains(s.Filesystem.AllowRead, tool) {
		t.Errorf("the tool folder is not readable: %v", s.Filesystem.AllowRead)
	}
}
