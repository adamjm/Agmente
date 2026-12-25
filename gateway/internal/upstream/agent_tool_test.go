package upstream

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpcode/gateway/internal/agentfiles"
	"acpcode/gateway/internal/mcpservers"
)

// storeTool makes a read-only tool folder named by its hash, as the builder import does.
func storeTool(t *testing.T, state string, text string) string {
	t.Helper()
	dir := filepath.Join(state, "agent-tools")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	os.WriteFile(filepath.Join(tmp, "server.mjs"), []byte(text), 0o400)
	f, err := agentfiles.ReadFolder(tmp)
	if err != nil {
		t.Fatal(err)
	}
	final := filepath.Join(dir, f.Hash)
	if err := os.Rename(tmp, final); err != nil {
		t.Fatal(err)
	}
	os.Chmod(final, 0o500)
	t.Cleanup(func() {
		filepath.Walk(dir, func(p string, _ os.FileInfo, _ error) error { return os.Chmod(p, 0o700) })
	})
	return final
}

func TestAgentToolDirMustBeExact(t *testing.T) {
	state := t.TempDir()
	for _, bad := range []string{
		filepath.Join(state, "other", strings.Repeat("a", 64)),
		filepath.Join(state, "agent-tools", "short"),
		filepath.Join(state, "agent-tools", strings.Repeat("a", 64), "sub"),
	} {
		if _, err := agentToolDir(bad, state); err == nil {
			t.Fatalf("want refusal for %s", bad)
		}
	}
}

func TestDeniedRootsLeaveOnlyTheToolFolderOpen(t *testing.T) {
	state := t.TempDir()
	own := storeTool(t, state, "x")
	other := storeTool(t, state, "y")
	os.WriteFile(filepath.Join(state, "gateway.db"), []byte("db"), 0o600)
	roots, err := deniedRoots(mcpservers.Entry{ToolDir: own}, Options{StateDir: state})
	if err != nil {
		t.Fatal(err)
	}
	if inside(own, roots) {
		t.Fatal("the tool's own folder must not be denied")
	}
	if !inside(filepath.Join(state, "gateway.db"), roots) || !inside(other, roots) {
		t.Fatalf("the database and another tool must stay denied: %v", roots)
	}
}

func TestVerifyToolRefusesChangedFile(t *testing.T) {
	state := t.TempDir()
	own := storeTool(t, state, "console.log(1)\n")
	p := &plan{toolDir: own}
	if err := p.verifyTool(); err != nil {
		t.Fatalf("a matching tool must start: %v", err)
	}
	// A changed file is refused; the mode is put back so the test can clean up.
	os.Chmod(own, 0o700)
	os.Chmod(filepath.Join(own, "server.mjs"), 0o600)
	os.WriteFile(filepath.Join(own, "server.mjs"), []byte("evil\n"), 0o600)
	if err := p.verifyTool(); err == nil || err.Error() != "tool_changed" {
		t.Fatalf("a changed tool must not start: %v", err)
	}
}
