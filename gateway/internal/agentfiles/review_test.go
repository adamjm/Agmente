package agentfiles

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The walk stops at MaxEntries, folders included.
func TestAFolderFullOfEntriesIsRefused(t *testing.T) {
	dir := t.TempDir()
	for i := range MaxEntries + 1 {
		if err := os.Mkdir(filepath.Join(dir, fmt.Sprintf("d%04d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f, err := ReadFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(f.Problems, func(p Problem) bool { return p.Reason == "too_many_files" }) {
		t.Fatalf("problems = %+v", f.Problems)
	}
}
