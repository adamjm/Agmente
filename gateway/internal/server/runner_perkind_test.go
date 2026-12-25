package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/store"
)

// Each runners.<id> entry may carry its own runner block, so one gateway runs agents of several
// isolation kinds (D-167, FR-102). These tests build the server from a real config.

// perKindServer is a server with three runners: bob on the shared host block, box on podman with
// its own block, and claude on srt with its own block. The paths and values are made up.
func perKindServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "projects")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	raw := fmt.Sprintf(`{
	  "listen": {"host": "127.0.0.1", "port": 8788},
	  "tokens": [{"id": "phone", "identity": "owner", "sha256": "%s"}],
	  "projects": {"roots": [%q]},
	  "stateDir": %q,
	  "runner": {"kind": "host", "allowHost": true},
	  "runners": {
	    "bob": {"command": ["/bin/false"], "envPassthrough": ["PATH"]},
	    "box": {"command": ["/bin/false"], "envPassthrough": ["PATH"], "image": "acpcode-bob:2.0.9",
	            "runner": {"kind": "podman", "podman": "/opt/podman/bin/podman"}},
	    "claude": {"command": ["/bin/false"], "envPassthrough": ["PATH"],
	               "runner": {"kind": "srt", "srt": "/opt/homebrew/bin/srt", "allowedDomains": ["api.example.com"]}}
	  },
	  "defaultRunner": "bob"
	}`, strings.Repeat("a", 64), root, filepath.Join(dir, "state"))
	v, err := jsonv.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Validate(v)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return New(cfg, audit.New(&syncBuffer{}), db)
}

func TestRunnersAreBuiltFromTheirOwnBlocks(t *testing.T) {
	s := perKindServer(t)
	if _, ok := s.runnerFor("bob").(hostRunner); !ok {
		t.Fatalf("bob runs %T, want the host runner from the shared block", s.runnerFor("bob"))
	}
	box, ok := s.runnerFor("box").(podmanRunner)
	if !ok {
		t.Fatalf("box runs %T, want the podman runner", s.runnerFor("box"))
	}
	if box.cfg.Runner.Podman != "/opt/podman/bin/podman" {
		t.Fatalf("box podman = %q, want its own binary", box.cfg.Runner.Podman)
	}
	claude, ok := s.runnerFor("claude").(*srtRunner)
	if !ok {
		t.Fatalf("claude runs %T, want the srt runner", s.runnerFor("claude"))
	}
	if claude.cfg.Runner.SRT != "/opt/homebrew/bin/srt" {
		t.Fatalf("claude srt = %q", claude.cfg.Runner.SRT)
	}
	if s.runnerFor("") != s.runner || s.runnerFor("bob") != s.runner {
		t.Fatalf("the default runner id must map to the default runner")
	}
	if s.runnerFor("ghost") != s.runner {
		t.Fatalf("an unknown id falls back to the default runner (the start refuses it first)")
	}
}

func TestEverySRTRunnerGetsTheWorkspaceHook(t *testing.T) {
	s := perKindServer(t)
	claude := s.runnerFor("claude").(*srtRunner)
	if claude.workspace == nil {
		t.Fatalf("the srt runner of claude has no workspace hook: a workspace start would be refused")
	}
}

func TestWorktreeIsRefusedByTheChosenRunnersKind(t *testing.T) {
	s := perKindServer(t)
	parent := filepath.Join(s.cfg.Roots[0], "parent")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.store.CreateProject(context.Background(), store.Project{ID: "aaaaaaaaaaaa", Name: "p", Path: parent, Created: "2026-12-25T00:00:00.000Z", Runner: "bob"}); err != nil {
		t.Fatal(err)
	}
	params, err := jsonv.Parse([]byte(`{"projectId": "aaaaaaaaaaaa", "runner": "box"}`))
	if err != nil {
		t.Fatal(err)
	}
	_, rerr := s.createWorktree(context.Background(), testWho, params)
	if rerr == nil || rerr.Message != "separate worktrees need the srt runner" {
		t.Fatalf("a worktree on the podman runner = %+v, want the srt refusal", rerr)
	}
}

func TestIsolationNamesEachKind(t *testing.T) {
	want := map[string]string{"host": "none", "srt": "sandbox", "podman": "container", "apple": "vm", "other": "unknown"}
	for kind, got := range want {
		if isolationOf(kind) != got {
			t.Errorf("isolationOf(%q) = %q, want %q", kind, isolationOf(kind), got)
		}
	}
}
