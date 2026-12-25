package server

// An interval routine across a missed period (D-143, D-169). The scheduler is checked at 00:00 and
// then not for five hours on a fake clock, as a Mac asleep would. The run that is still on time is
// the 05:00 slot; the four slots before it are missed rows. Nothing else runs, and a check at once
// after a restart starts nothing.

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/routines"
	"acpcode/gateway/internal/store"
)

func TestSimIntervalAcrossAMissedPeriod(t *testing.T) {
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

		const routine = "0123456789cd"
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
		// Every hour from 00:00 to 23:00 London time (GMT in January).
		if err := db.PutRoutine(ctx, store.Routine{
			ID: routine, Name: "Hourly", Enabled: true, Timezone: "Europe/London",
			Schedule: `{"kind":"interval","days":[1,2,3,4,5,6,7],"everyMinutes":60,"from":"00:00","to":"23:00"}`,
			Created:  created, Updated: created,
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
		s := New(cfg, audit.New(log), db)
		s.runner = noAgentRunner{}
		s.wsMCP = &workspaceMCP{s: s}
		t.Cleanup(func() {
			s.wsMCP = nil
			s.Shutdown()
		})
		sc := newScheduler(s, time.Now)
		// The last check was at 00:00 UTC, and the Mac then slept until 05:00.
		sc.last[routine] = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
		time.Sleep(5 * time.Hour)
		synctest.Wait()
		sc.tick(ctx)
		synctest.Wait()
		// An immediate second check, after the restart's look-back, must start nothing.
		sc.tick(ctx)
		synctest.Wait()

		runs, err := db.RunsByRoutine(ctx, routine)
		if err != nil {
			t.Fatal(err)
		}
		var missed, ran []string
		for _, r := range runs {
			switch r.State {
			case store.RunMissed:
				missed = append(missed, r.Slot)
			default:
				ran = append(ran, r.Slot)
			}
		}
		slices.Sort(missed)
		wantMissed := []string{"2000-01-01T01:00", "2000-01-01T02:00", "2000-01-01T03:00", "2000-01-01T04:00"}
		if !slices.Equal(missed, wantMissed) {
			t.Fatalf("missed rows = %v, want %v", missed, wantMissed)
		}
		if !slices.Equal(ran, []string{"2000-01-01T05:00"}) {
			t.Fatalf("runs = %v, want only the 05:00 slot", ran)
		}
	})
}
