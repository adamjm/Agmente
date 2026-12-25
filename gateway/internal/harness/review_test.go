package harness

import (
	"os"
	"path/filepath"
	"testing"
)

// A node adapter is many files. A change to one it imports must end the proof.
func TestIdentitySeesAChangeInAnImportedFile(t *testing.T) {
	dir := t.TempDir()
	pkg := filepath.Join(dir, "lib", "node_modules", "@x", "claude-agent-acp")
	dep := filepath.Join(pkg, "node_modules", "sdk", "cli.js")
	entry := filepath.Join(pkg, "dist", "index.js")
	for _, f := range []string{dep, entry} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("//\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(dir, "claude-agent-acp")
	if err := os.Symlink(entry, bin); err != nil {
		t.Fatal(err)
	}
	before, err := Identify([]string{bin})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dep, []byte("// changed\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if cached, _ := Identify([]string{bin}); !before.Same(cached) {
		t.Fatal("the package was walked again within the cache time")
	}
	Refresh()
	after, err := Identify([]string{bin})
	if err != nil {
		t.Fatal(err)
	}
	if before.Same(after) {
		t.Fatal("a replaced dependency kept the identity")
	}
}
