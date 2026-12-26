package server

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/ompmodel"
	"acpcode/gateway/internal/store"
)

// modelServer is a server with a store, a productivity block and an omp runner "assistant" and a
// second runner "other" (a Bob command, which the workspace refuses).
func modelServer(t *testing.T) (*Server, *store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	var buf bytes.Buffer
	s := &Server{
		cfg: &config.Config{
			StateDir:     dir,
			Productivity: &config.Productivity{Runner: "assistant"},
			Runners: []config.AgentRunner{
				{ID: "assistant", Command: []string{"/bin/omp", "acp"}},
				{ID: "other", Command: []string{"/bin/bob", "acp"}},
				{ID: "own-omp", Command: []string{"/bin/omp", "acp"}},
			},
			DefaultRunner: "assistant",
		},
		store: st,
		audit: audit.New(&buf),
	}
	if err := st.CreateProject(context.Background(), store.Project{ID: "wsaaaaaaaaaa", Name: "ws", Path: filepath.Join(dir, "ws"), Created: "2026-12-25T00:00:00Z", Kind: store.KindProductivity}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateProject(context.Background(), store.Project{ID: "codebbbbbbbb", Name: "code", Path: filepath.Join(dir, "code"), Created: "2026-12-25T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	// Registration makes each project's home (workspace.go, projects.go); the install needs it.
	for _, id := range []string{"wsaaaaaaaaaa", "codebbbbbbbb"} {
		if err := os.MkdirAll(s.projectHome(id), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return s, st, dir
}

func saveModel(t *testing.T, dir string) {
	t.Helper()
	if err := ompmodel.Save(dir, ompmodel.Settings{BaseURL: "http://localhost:18000/v1", Models: []string{"qwen"}, Default: "qwen"}); err != nil {
		t.Fatal(err)
	}
}

func TestInstallOmpModelForOmpRunnersOfTheBlock(t *testing.T) {
	s, _, dir := modelServer(t)
	saveModel(t, dir)
	ctx := context.Background()

	// A coding project gets nothing for another harness, nor for an omp runner of the owner's own.
	for _, runner := range []string{"other", "own-omp"} {
		if err := s.installOmpModel(ctx, "codebbbbbbbb", runner); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(filepath.Join(s.projectHome("codebbbbbbbb"), ".omp")); !os.IsNotExist(err) {
			t.Fatalf("a coding project's home was written for %s", runner)
		}
	}
	// It gets the model on the block's omp runner (D-173).
	if err := s.installOmpModel(ctx, "codebbbbbbbb", "assistant"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.projectHome("codebbbbbbbb"), ".omp", "agent", ompmodel.ModelsFile)); err != nil {
		t.Fatalf("a coding project on the assistant has no model: %v", err)
	}
	// The workspace on a non-omp harness gets nothing either.
	if err := s.installOmpModel(ctx, "wsaaaaaaaaaa", "other"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(s.projectHome("wsaaaaaaaaaa"), ".omp")); !os.IsNotExist(err) {
		t.Fatal("a non-omp workspace home was written")
	}
	// The workspace on omp gets both files.
	if err := s.installOmpModel(ctx, "wsaaaaaaaaaa", "assistant"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{ompmodel.ModelsFile, ompmodel.ConfigFile} {
		if _, err := os.Stat(filepath.Join(s.projectHome("wsaaaaaaaaaa"), ".omp", "agent", name)); err != nil {
			t.Fatalf("%s not installed: %v", name, err)
		}
	}
}

func TestInstallOmpModelWithNothingSavedDoesNothing(t *testing.T) {
	s, _, _ := modelServer(t)
	if err := s.installOmpModel(context.Background(), "wsaaaaaaaaaa", "assistant"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(s.projectHome("wsaaaaaaaaaa"), ".omp")); !os.IsNotExist(err) {
		t.Fatal("a home was written with nothing saved")
	}
}

func TestInstallOmpModelFailureIsReturnedWithoutContent(t *testing.T) {
	s, _, dir := modelServer(t)
	saveModel(t, dir)
	home := s.projectHome("wsaaaaaaaaaa")
	outside := t.TempDir()
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, ".omp")); err != nil {
		t.Fatal(err)
	}
	if err := s.installOmpModel(context.Background(), "wsaaaaaaaaaa", "assistant"); err == nil {
		t.Fatal("a planted link was not refused")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatal("a file was written outside the home")
	}
}

func TestProductivityStateIsOnOnlyWithTheBlock(t *testing.T) {
	s, _, _ := modelServer(t)
	if got := s.productivityState(); got != "on" {
		t.Fatalf("with the block = %q", got)
	}
	s.cfg.Productivity = nil
	if got := s.productivityState(); got != "off" {
		t.Fatalf("without the block = %q", got)
	}
}
