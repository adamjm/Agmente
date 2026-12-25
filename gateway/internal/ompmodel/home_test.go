package ompmodel

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// An agent can put a FIFO where omp's folder belongs. Opening one waits for a writer, so a start that
// opened it would hang for ever.
func TestInstallFailsAtOnceOnAFIFOInTheHome(t *testing.T) {
	for _, at := range []string{".omp", ".omp/agent"} {
		state, home := t.TempDir(), t.TempDir()
		if err := Save(state, Settings{BaseURL: "http://localhost:8000/v1", Default: "m"}); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(home, at)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(filepath.Join(home, at), 0o600); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { _, err := Install(state, home); done <- err }()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s: installed through a FIFO", at)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: Install did not return", at)
		}
		if CheckHome(home) == nil {
			t.Errorf("%s: CheckHome found nothing", at)
		}
	}
}

func TestCheckHomeAcceptsAFreshAndAnInstalledHome(t *testing.T) {
	state, home := t.TempDir(), t.TempDir()
	if err := CheckHome(home); err != nil {
		t.Fatalf("a fresh home: %v", err)
	}
	if err := Save(state, Settings{BaseURL: "http://localhost:8000/v1", Default: "m"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(state, home); err != nil {
		t.Fatal(err)
	}
	if err := CheckHome(home); err != nil {
		t.Fatalf("an installed home: %v", err)
	}
	if err := os.Remove(filepath.Join(home, ".omp/agent/models.yml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, ".omp/agent/models.yml"), 0o700); err != nil {
		t.Fatal(err)
	}
	if CheckHome(home) == nil {
		t.Fatal("a folder at models.yml was not reported")
	}
}

func TestLoadGivesBackWhatSaveWrote(t *testing.T) {
	state := t.TempDir()
	if _, ok, err := Load(state); ok || err != nil {
		t.Fatalf("nothing saved: ok %v, err %v", ok, err)
	}
	want := Settings{BaseURL: "https://models.example/v1", KeyEnv: "MODEL_KEY", Default: "org/m-1"}
	if err := Save(state, want); err != nil {
		t.Fatal(err)
	}
	got, ok, err := Load(state)
	if err != nil || !ok || got.BaseURL != want.BaseURL || got.KeyEnv != want.KeyEnv || got.Default != want.Default {
		t.Fatalf("got %+v, %v, %v", got, ok, err)
	}
	if err := os.WriteFile(filepath.Join(Dir(state), ModelsFile), []byte("providers: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(state); err == nil {
		t.Fatal("a file setup did not write was accepted")
	}
}

// When one file cannot be replaced, the other keeps its old content: never half a change.
func TestSaveChangesBothFilesOrNeither(t *testing.T) {
	for range 10 {
		state := t.TempDir()
		if err := Save(state, Settings{BaseURL: "http://localhost:8000/v1", Default: "old"}); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(Dir(state), ConfigFile)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(filepath.Join(Dir(state), ModelsFile))
		if Save(state, Settings{BaseURL: "http://localhost:9000/v1", Default: "new"}) == nil {
			t.Fatal("saved over a folder")
		}
		after, _ := os.ReadFile(filepath.Join(Dir(state), ModelsFile))
		if string(before) != string(after) {
			t.Fatal("models.yml changed although the save failed")
		}
		if left, _ := os.ReadDir(Dir(state)); len(left) != 2 {
			t.Fatalf("temporary files were left: %v", left)
		}
	}
}
