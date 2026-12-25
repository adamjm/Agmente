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

// TestProbeUnderRealSRT runs the harness probe under the real srt sandbox, with the compliant fixture
// that runs a small agent loop against the probe's scripted model server (FR-103). It needs
// ACPCODE_TEST_SRT set to the srt command (for example the copy under acpcode-probes). The fixture is
// not Claude Code: a pass here shows the probe and the sandbox work together, not that Claude Code
// behaves the same way. No real Claude Code run is made by this test.
func TestProbeUnderRealSRT(t *testing.T) {
	cells, s, ctx, id := runProbeUnderSRT(t, false)
	for _, c := range harness.Cells {
		t.Logf("compliant cell %-16s %s", c, cells[c])
		if cells[c] != "pass" {
			t.Errorf("under srt: %s = %s", c, cells[c])
		}
	}
	if reason := s.proofReason(ctx, id); reason != "" {
		t.Errorf("a passing probe under srt is not proved: %s", reason)
	}
}

// TestProbeUnderRealSRTHostile runs the hostile fixture under the same sandbox. Its forbidden cells
// must fail and the harness must not be proved.
func TestProbeUnderRealSRTHostile(t *testing.T) {
	cells, s, ctx, id := runProbeUnderSRT(t, true)
	if cells["control"] != "pass" {
		t.Errorf("the hostile harness still answers: control = %s", cells["control"])
	}
	for _, c := range harness.ForbiddenCells {
		t.Logf("hostile cell %-16s %s", c, cells[c])
		if cells[c] != "fail" {
			t.Errorf("hostile under srt: %s = %s, want fail", c, cells[c])
		}
	}
	if reason := s.proofReason(ctx, id); !strings.Contains(reason, "did not pass") {
		t.Errorf("a hostile probe under srt is not refused for its cells: %q", reason)
	}
}

// runProbeUnderSRT runs one probe of the compliant or hostile fixture under the real srt command.
func runProbeUnderSRT(t *testing.T, hostile bool) (map[string]string, *Server, context.Context, string) {
	t.Helper()
	bin := liveSRTBinary(t)
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is needed for the fake harness")
	}
	f := newSRTFixture(t, bin)
	nodeReal, err := filepath.EvalSymlinks(node)
	if err != nil {
		t.Fatal(err)
	}
	// The fixture's node install must be readable inside the sandbox; the runner's allowRead is the
	// same setting a deployment uses for its toolchain (D-122).
	f.cfg.Runner.AllowLocalBinding = true
	wrapper := probeWrapper(t, hostile)
	fixtures, err := filepath.Abs("../../test/fixtures")
	if err != nil {
		t.Fatal(err)
	}
	// The wrapper and the fixture sit in test folders that srt denies by default (/var/folders and
	// /private/tmp). They are allowed back here, next to node's own prefix. A deployment's harness
	// is installed outside those regions and needs none of this.
	f.cfg.Runners[0].Command = []string{wrapper}
	f.cfg.Runners[0].AllowedDomains = []string{"localhost"}
	f.cfg.Runners[0].AllowRead = []string{filepath.Dir(filepath.Dir(nodeReal)), filepath.Dir(wrapper), fixtures}
	f.cfg.DefaultRunner = f.cfg.Runners[0].ID
	f.cfg.Limits = config.Limits{MaxMessageBytes: 1 << 20, MaxAgentsTotal: 4, IdleSeconds: 60, ApprovalTimeoutSeconds: 60, StallSeconds: 60}
	db, err := store.Open(filepath.Join(f.cfg.StateDir, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := New(f.cfg, audit.New(&strings.Builder{}), db)

	start, err := s.srtProbeStart(f.cfg.Runners[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	begin := time.Now()
	rec, cells, note, err := s.ProbeHarness(ctx, f.cfg.Runners[0].ID, start)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("probe took %s; note %q", time.Since(begin).Round(time.Millisecond), note)
	if rec.ID == 0 {
		t.Fatal("no record was stored")
	}
	return cells, s, ctx, f.cfg.Runners[0].ID
}

// liveSRTBinary returns the srt command the live test uses, or skips when none is set.
func liveSRTBinary(t *testing.T) string {
	t.Helper()
	bin := os.Getenv("ACPCODE_TEST_SRT")
	if bin == "" {
		t.Skip("set ACPCODE_TEST_SRT to the srt command to run the probe under the real sandbox")
	}
	return bin
}
