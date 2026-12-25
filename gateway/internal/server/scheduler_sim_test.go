package server

// The scheduler under a fake clock (plan 10.16, D-143, T-57, T-59). Two servers, as two gateways
// sharing one database would be, poll every 30 seconds for three hours, then a third starts as after
// a restart. Each scheduler keeps its real begin hook (startRunSlot) and runs go through executeRun.
// Only the agent process is missing: its runner refuses to start, so each run ends failed at once
// (no retry after start).

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/routines"
	"acpcode/gateway/internal/store"
)

type noAgentRunner struct{ runner }

func (noAgentRunner) start(store.Project, string) (*agentProcess, error) {
	return nil, errors.New("no agent in this test")
}

func TestSimScheduler(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		db, err := store.Open(filepath.Join(dir, "gateway.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		ws := filepath.Join(dir, "assistant")
		cfg := &config.Config{
			StateDir: dir, Roots: []string{dir}, DefaultRunner: "assistant",
			Runner:       config.Runner{Kind: "host"},
			Limits:       config.Limits{MaxMessageBytes: 1 << 20, MaxAgentsTotal: 4, IdleSeconds: 60, ApprovalTimeoutSeconds: 60, StallSeconds: 60},
			Runners:      []config.AgentRunner{{ID: "assistant", Command: []string{"/bin/false"}}},
			Productivity: &config.Productivity{Workspace: ws, Runner: "assistant", ShellRunner: "assistant-shell"},
		}
		if err := db.CreateProject(ctx, store.Project{ID: "ws", Name: "Assistant", Path: ws, Runner: "assistant", Kind: store.KindProductivity, Created: "1999-12-01T00:00:00Z"}); err != nil {
			t.Fatal(err)
		}

		// Three daily slots in London (GMT in January). The bubble's clock starts 2000-01-01 00:00 UTC.
		const routine = "0123456789ab"
		created := "1999-12-31T12:00:00Z"
		rs, err := routines.NewStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		digest, err := rs.WriteVersion(routine, 1, []byte("agent"), []byte("skill"))
		_ = rs.Close()
		if err != nil {
			t.Fatal(err)
		}
		if err := db.PutRoutine(ctx, store.Routine{
			ID: routine, Name: "Morning", Enabled: true, Timezone: "Europe/London",
			Schedule: `{"days":[1,2,3,4,5,6,7],"times":["00:30","01:30","02:30"]}`, Created: created, Updated: created,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := db.AddRoutineVersion(ctx, routine, store.RoutineVersion{SHA256: digest, Created: created}); err != nil {
			t.Fatal(err)
		}
		if err := db.MarkRehearsed(ctx, routine, 1, created); err != nil {
			t.Fatal(err)
		}

		log := &syncBuffer{}
		startGateway := func() {
			s := New(cfg, audit.New(log), db)
			s.runner = noAgentRunner{}
			s.wsMCP = &workspaceMCP{s: s} // present, so a run is not refused as "no workspace"
			t.Cleanup(func() {
				s.wsMCP = nil // no proxy behind it for Shutdown to close
				s.Shutdown()
			})
			go newScheduler(s, time.Now).loop(ctx)
		}
		startGateway()
		startGateway()
		time.Sleep(3 * time.Hour)
		synctest.Wait()
		// A restart has no memory of its last check and looks back 12 hours. It must start nothing.
		startGateway()
		time.Sleep(time.Minute)
		synctest.Wait()
		cancel()
		synctest.Wait()

		runs, err := db.RunsByRoutine(context.Background(), routine)
		if err != nil {
			t.Fatal(err)
		}
		var slots []string
		for _, r := range runs {
			slots = append(slots, r.Slot)
			if r.State != store.RunFailed || r.ErrorCode != "session_refused" {
				t.Errorf("run %s = %s/%s, want the started run failed with session_refused", r.Slot, r.State, r.ErrorCode)
			}
		}
		slices.Sort(slots)
		want := []string{"2000-01-01T00:30", "2000-01-01T01:30", "2000-01-01T02:30"}
		if !slices.Equal(slots, want) {
			t.Fatalf("run rows = %v, want one for each of %v", slots, want)
		}
		if n := strings.Count(log.String(), "run_started"); n != len(want) {
			t.Fatalf("runs started %d times, want %d", n, len(want))
		}
	})
}
