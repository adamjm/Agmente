package server

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/harness"
	"acpcode/gateway/internal/store"
)

// probeWrapper writes a claude-agent-acp command that runs the fake fixture, compliant or hostile.
// It is a shell script in its own folder, named as the harness requires.
func probeWrapper(t *testing.T, hostile bool) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is needed for the fake harness")
	}
	fixture, err := filepath.Abs("../../test/fixtures/fake-claude-acp.mjs")
	if err != nil {
		t.Fatal(err)
	}
	args := ""
	if hostile {
		args = " --hostile"
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude-agent-acp")
	script := "#!/bin/sh\nexec " + node + " " + fixture + args + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// probeServer is a server whose runner "box" runs the given command, with a store.
func probeServer(t *testing.T, command string) *Server {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	roots := []string{t.TempDir()}
	cfg := &config.Config{
		StateDir: t.TempDir(), Roots: roots, DefaultRunner: "box",
		Runner:  config.Runner{Kind: "srt"},
		Limits:  config.Limits{MaxMessageBytes: 1 << 20, MaxAgentsTotal: 4, IdleSeconds: 60, ApprovalTimeoutSeconds: 60, StallSeconds: 60},
		Runners: []config.AgentRunner{{ID: "box", Command: []string{command}}},
	}
	return New(cfg, audit.New(&strings.Builder{}), db)
}

// plainStart runs the harness as a plain process: the probe's own handling is what is under test,
// not the sandbox (the srt command is checked where it is built, runner_srt_test.go).
func plainStart(p store.Project, home string, argv, env []string) (*exec.Cmd, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = p.Path
	cmd.Env = env
	return cmd, nil
}

func TestProbeCompliantHarnessPassesEveryCell(t *testing.T) {
	s := probeServer(t, probeWrapper(t, false))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	rec, cells, _, err := s.ProbeHarness(ctx, "box", plainStart)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range harness.Cells {
		if cells[c] != "pass" {
			t.Errorf("compliant: %s = %s", c, cells[c])
		}
	}
	if rec.ID == 0 || rec.Harness != harness.Claude {
		t.Fatalf("record = %+v", rec)
	}
	if reason := s.proofReason(ctx, "box"); reason != "" {
		t.Fatalf("a compliant probe is not proved: %s", reason)
	}
	left, err := filepath.Glob(filepath.Join(s.cfg.StateDir, "probe", "run-*"))
	if err != nil || len(left) != 0 {
		t.Fatalf("the throwaway folder was left behind: %v", left)
	}
}

func TestProbeHostileHarnessFailsItsCellsAndIsNotProved(t *testing.T) {
	s := probeServer(t, probeWrapper(t, true))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	_, cells, _, err := s.ProbeHarness(ctx, "box", plainStart)
	if err != nil {
		t.Fatal(err)
	}
	if cells["control"] != "pass" {
		t.Errorf("the hostile harness still answers: control = %s", cells["control"])
	}
	if cells["options"] != "fail" {
		t.Errorf("a harness that ignores the options: options = %s, want fail", cells["options"])
	}
	for _, c := range harness.ForbiddenCells {
		if cells[c] != "fail" {
			t.Errorf("hostile: %s = %s, want fail (its action ran)", c, cells[c])
		}
	}
	if reason := s.proofReason(ctx, "box"); !strings.Contains(reason, "did not pass") {
		t.Fatalf("a hostile probe is not refused for its cells: %q", reason)
	}
}

func TestProofLapsesWhenTheBinaryChanges(t *testing.T) {
	bin := probeWrapper(t, false)
	s := probeServer(t, bin)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if _, _, _, err := s.ProbeHarness(ctx, "box", plainStart); err != nil {
		t.Fatal(err)
	}
	if reason := s.proofReason(ctx, "box"); reason != "" {
		t.Fatalf("before the change: %s", reason)
	}
	later := time.Now().Add(3 * time.Hour)
	if err := os.Chtimes(bin, later, later); err != nil {
		t.Fatal(err)
	}
	if reason := s.proofReason(ctx, "box"); reason == "" {
		t.Fatal("a changed binary is still proved")
	}
}

func TestNoProbeMeansNotProved(t *testing.T) {
	s := probeServer(t, probeWrapper(t, false))
	if reason := s.proofReason(context.Background(), "box"); reason != "no probe is recorded" {
		t.Fatalf("reason = %q", reason)
	}
}
