package server

// The overlay the workspace agent reads is read-only under its sandbox (plan 10.15, FR-53, D-146).
// The settings the gateway builds for the agent must allow the overlay's file to be read and must
// not allow any write that covers it. The live run under srt is in TestSRTOverlayReadOnly.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/overlay"
	"acpcode/gateway/internal/store"
)

// The overlay that a workspace start writes (plan 10.15, D-146): every call asks unless the owner's
// reviewed tools or the gateway's own local tools are named, built-ins are denied, the shell runner
// asks before bash and write, and the file is private and the only extra path the agent gets.
func TestOverlayContent(t *testing.T) {
	e := newWorkspaceEnv(t)
	omp := filepath.Join(t.TempDir(), "omp")
	if err := os.WriteFile(omp, []byte("#!/bin/sh\necho 19.8.11\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.s.cfg.Runners = []config.AgentRunner{
		{ID: "assistant", Command: []string{omp, "acp"}},
		{ID: "assistant-shell", Command: []string{omp, "acp"}},
	}
	e.s.cfg.Productivity.Runner, e.s.cfg.Productivity.ShellRunner = "assistant", "assistant-shell"
	e.s.wsMCP = &workspaceMCP{s: e.s}
	t.Cleanup(func() { e.s.wsMCP = nil }) // no proxy behind it for Shutdown to close

	for _, tc := range []struct {
		runner  string
		args    []string
		want    []string
		missing []string
	}{
		{"assistant", []string{"--no-tools"},
			[]string{"approvalMode: always-ask", "mcp__gw_gateway_note: allow", "mcp__gw_gateway_draft_routine: allow", " bash: deny", " write: deny", " read: deny", "enabled: false"},
			[]string{"prompt"}},
		{"assistant-shell", []string{"--no-tools", "--tools", "bash,write"},
			[]string{"approvalMode: always-ask", "mcp__gw_gateway_note: allow", " bash: prompt", " write: prompt", " read: deny"},
			[]string{"gateway_draft_routine"}},
	} {
		argv, readOnly, err := e.s.workspaceAgentFiles(store.Project{ID: e.id, Runner: tc.runner, Kind: store.KindProductivity})
		if err != nil {
			t.Fatalf("%s: %v", tc.runner, err)
		}
		path := filepath.Join(e.s.cfg.StateDir, "overlays", tc.runner, overlay.FileName)
		if !slices.Equal(readOnly, []string{path}) {
			t.Errorf("%s: read-only paths = %v, want only %s", tc.runner, readOnly, path)
		}
		if want := append(append([]string{"acp"}, tc.args...), "--config", path); !slices.Equal(argv[1:], want) {
			t.Errorf("%s: arguments = %v, want %v", tc.runner, argv[1:], want)
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("%s: overlay mode = %v, %v", tc.runner, info, err)
		}
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range tc.want {
			if !strings.Contains(string(text), want) {
				t.Errorf("%s: overlay lacks %q:\n%s", tc.runner, want, text)
			}
		}
		for _, no := range tc.missing {
			if strings.Contains(string(text), no) {
				t.Errorf("%s: overlay holds %q:\n%s", tc.runner, no, text)
			}
		}
	}
}

// covers reports whether one of the paths in list is path itself or a folder above it.
func covers(list []string, path string) bool {
	for _, e := range list {
		if path == e || strings.HasPrefix(path, strings.TrimSuffix(e, "/")+"/") {
			return true
		}
	}
	return false
}

func TestOverlayNotWritable(t *testing.T) {
	f := newSRTFixture(t, "/opt/homebrew/bin/srt")
	dir := filepath.Join(f.state, "overlays", "assistant")
	path := filepath.Join(dir, overlay.FileName)
	// The workspace start passes the overlay as a read-only path, as runner_srt.go does.
	s := f.runner.settings(f.project, f.home, srtSpec{agent: true, localhost: true, readOnly: []string{path}})
	if !covers(s.Filesystem.AllowRead, path) {
		t.Fatalf("the agent cannot read its overlay: AllowRead = %v", s.Filesystem.AllowRead)
	}
	if covers(s.Filesystem.AllowWrite, path) {
		t.Fatalf("the agent can write its overlay: AllowWrite = %v", s.Filesystem.AllowWrite)
	}
	if covers(s.Filesystem.AllowWrite, dir) {
		t.Fatalf("the agent can write the overlay folder: AllowWrite = %v", s.Filesystem.AllowWrite)
	}
	if covers(s.Filesystem.AllowWrite, f.state) {
		t.Fatalf("the state folder is writable: AllowWrite = %v", s.Filesystem.AllowWrite)
	}
}
