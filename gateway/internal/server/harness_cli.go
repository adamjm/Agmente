package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/harness"
	"acpcode/gateway/internal/store"
)

// HarnessProbeCLI runs the probe of a runner from the command line (acpcode-gateway harness probe),
// under the runner's own srt command, and returns the lines to print. The probe is recorded whatever
// it finds; a cell that failed says so.
func HarnessProbeCLI(ctx context.Context, cfg *config.Config, st *store.Store, log io.Writer, runner string) (string, error) {
	s := New(cfg, audit.New(log), st)
	start, err := s.srtProbeStart(runner)
	if err != nil {
		return "", err
	}
	rec, cells, note, err := s.ProbeHarness(ctx, runner, start)
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "probe %d for runner %s (%s)\n", rec.ID, runner, rec.Harness)
	for _, c := range harness.Cells {
		fmt.Fprintf(&b, "  %-15s %s\n", c, cells[c])
	}
	if note != "" {
		fmt.Fprintf(&b, "note: %s\n", note)
	}
	if reason := s.proofReason(ctx, runner); reason == "" {
		b.WriteString("proved: the runner may run in the productivity workspace\n")
	} else {
		fmt.Fprintf(&b, "not proved: %s\n", reason)
	}
	return b.String(), nil
}

// HarnessListCLI lists the probes of a runner, newest first, and whether each still stands for the
// binary installed now (acpcode-gateway harness list).
func HarnessListCLI(ctx context.Context, cfg *config.Config, st *store.Store, runner string) (string, error) {
	if runner == "" {
		return "", errors.New("name a runner: harness list <runner>")
	}
	s := New(cfg, audit.New(io.Discard), st)
	recs, err := st.HarnessRecords(ctx, runner)
	if err != nil {
		return "", err
	}
	if len(recs) == 0 {
		return fmt.Sprintf("no probe is recorded for runner %s\n", runner), nil
	}
	var b strings.Builder
	for _, r := range recs {
		var cells map[string]string
		_ = json.Unmarshal([]byte(r.Cells), &cells)
		passed := 0
		for _, c := range harness.Cells {
			if cells[c] == "pass" {
				passed++
			}
		}
		fmt.Fprintf(&b, "probe %d  %s  %s  cells %d/%d passed\n", r.ID, r.Probed, r.Harness, passed, len(harness.Cells))
	}
	newest := recs[0]
	if reason := s.proofReason(ctx, runner); reason == "" {
		fmt.Fprintf(&b, "newest probe %d stands for the installed binary: proved\n", newest.ID)
	} else {
		fmt.Fprintf(&b, "newest probe %d does not stand: %s\n", newest.ID, reason)
	}
	return b.String(), nil
}
