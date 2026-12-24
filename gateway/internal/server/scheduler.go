package server

// The routine scheduler (D-143, plan 10.16). Every 30 seconds it checks the wall clock against each
// enabled routine's schedule (internal/schedule does the arithmetic). A slot that is due starts a run;
// a slot that was missed is recorded as missed; a slot that cannot run (a run is open, or the version
// is not rehearsed) is recorded as skipped. The row is written before a run starts, under the slot's
// unique key, so a slot never runs twice. A run is never started again while it is open.

import (
	"context"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/push"
	"acpcode/gateway/internal/routines"
	"acpcode/gateway/internal/schedule"
	"acpcode/gateway/internal/store"
)

// catchUpWindow is the longest a missed slot may still run late (D-143: at most one catch-up, 12 h).
const catchUpWindow = 12 * time.Hour

// scheduler is the poll loop. now and begin are injected so tests run without waiting; begin starts
// one slot's run and defaults to startRunSlot.
type scheduler struct {
	s     *Server
	now   func() time.Time
	begin func(ctx context.Context, routineID, trigger, slot string, rehearsal bool) (string, *rpcError)
	// last is the instant each routine was last checked. A routine first seen starts from its last
	// change, or from catchUpWindow ago when that is later, so a new, edited or just enabled routine
	// never runs slots from before the change.
	last map[string]time.Time
}

func newScheduler(s *Server, now func() time.Time) *scheduler {
	sc := &scheduler{s: s, now: now, last: map[string]time.Time{}}
	sc.begin = s.startRunSlot
	return sc
}

// startScheduler runs at Serve (after SetPush, so a recovery push is not lost) when the productivity block is present. It first marks runs that a
// previous process left open as failed, since their sessions are gone, and then starts the poll loop
// until the server shuts down.
func (s *Server) startScheduler() {
	if s.cfg.Productivity == nil {
		return
	}
	sc := newScheduler(s, time.Now)
	s.sched = sc
	sc.recoverOpen(s.pushCtx)
	go sc.loop(s.pushCtx)
}

// recoverOpen ends every run still marked running. Its session did not survive the restart, so it
// is failed with a fixed code and the owner is told the routine did not run.
func (sc *scheduler) recoverOpen(ctx context.Context) {
	open, err := sc.s.store.RunningRuns(ctx)
	if err != nil {
		sc.s.audit.Log("store_error", audit.Fields{Reason: "run_recovery"})
		return
	}
	now := sc.now().UTC().Format(time.RFC3339Nano)
	for _, r := range open {
		err := sc.s.store.FinishRun(ctx, r.ID, store.RunEnd{State: store.RunFailed, Ended: now, ErrorCode: "gateway_restart", Counts: `{"pending":0}`})
		if err != nil {
			continue // already ended by someone else
		}
		sc.s.audit.Log("run_ended", audit.Fields{Reason: store.RunFailed})
		sc.s.noteChanged(changedRoutines)
		sc.s.pushNotifyRun(push.RunFailed, 0)
	}
}

// loop checks the clock at once, then every poll interval, until ctx ends.
func (sc *scheduler) loop(ctx context.Context) {
	sc.tick(ctx)
	t := time.NewTicker(schedule.PollInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sc.tick(ctx)
		}
	}
}

// tick checks every routine once, at the scheduler's current time.
func (sc *scheduler) tick(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	list, err := sc.s.store.ListRoutines(ctx)
	if err != nil {
		sc.s.audit.Log("store_error", audit.Fields{Reason: "routines"})
		return
	}
	now := sc.now()
	for _, r := range list {
		sc.check(ctx, r, now)
	}
}

// check works out the slots of one routine since its last check and acts on them.
func (sc *scheduler) check(ctx context.Context, r store.Routine, now time.Time) {
	last, seen := sc.last[r.ID]
	if !seen {
		last = now.Add(-catchUpWindow)
		for _, at := range []string{r.Created, r.Updated} {
			if t, err := time.Parse(time.RFC3339Nano, at); err == nil && t.After(last) {
				last = t
			}
		}
	}
	sc.last[r.ID] = now
	if !r.Enabled {
		return // a paused routine has no slots: nothing is recorded for it
	}
	sch, ok := sc.schedule(r)
	if !ok {
		sc.s.audit.Log("schedule_invalid", audit.Fields{Reason: "routine"})
		return
	}
	due := sch.Due(last, now, catchUpWindow)
	for _, m := range due.Missed {
		sc.record(ctx, r, store.TriggerSchedule, m, store.RunMissed, "", now)
	}
	if due.Run == nil {
		return
	}
	slot := *due.Run
	trigger := store.TriggerSchedule
	if due.Trigger == schedule.TriggerCatchUp {
		trigger = store.TriggerCatchUp
	}
	if sc.open(ctx, r.ID) {
		sc.record(ctx, r, trigger, slot, store.RunSkipped, "overlap", now)
		return
	}
	if r.CurrentVersion < 1 || r.RehearsedVersion != r.CurrentVersion {
		sc.record(ctx, r, trigger, slot, store.RunSkipped, "not_rehearsed", now)
		return
	}
	if _, rerr := sc.begin(ctx, r.ID, trigger, slot.Slot, false); rerr != nil {
		code := "start_refused"
		if m, ok := rerr.Data.(map[string]string); ok {
			switch m["reason"] {
			case "slot_taken":
				return // another tick already recorded this slot
			case "disabled":
				return // switched off since it was listed: a paused routine records nothing
			case "capacity", "not_rehearsed":
				code = m["reason"]
			}
		}
		sc.record(ctx, r, trigger, slot, store.RunSkipped, code, now)
	}
}

// schedule builds the routine's schedule in its own zone. A stored schedule that no longer parses or
// names an unknown zone gives false: nothing runs for it.
func (sc *scheduler) schedule(r store.Routine) (schedule.Schedule, bool) {
	spec, err := routines.ParseSchedule([]byte(r.Schedule))
	if err != nil {
		return schedule.Schedule{}, false
	}
	loc, err := time.LoadLocation(r.Timezone)
	if err != nil {
		return schedule.Schedule{}, false
	}
	sch, err := schedule.New(spec.Days, spec.Times, loc)
	if err != nil {
		return schedule.Schedule{}, false
	}
	return sch, true
}

// open reports whether the routine has a run still marked running.
func (sc *scheduler) open(ctx context.Context, routineID string) bool {
	list, err := sc.s.store.RunningRuns(ctx)
	if err != nil {
		return true // unknown: do not start a run that might overlap
	}
	for _, r := range list {
		if r.RoutineID == routineID {
			return true
		}
	}
	return false
}

// record writes a slot that did not run as a row in its final state. A slot already recorded is left
// as it is (the insert does nothing), so a repeated check writes nothing new.
func (sc *scheduler) record(ctx context.Context, r store.Routine, trigger string, slot schedule.Occurrence, state, code string, now time.Time) {
	run := store.Run{
		ID: runRandHex(12), RoutineID: r.ID, Slot: slot.Slot, Trigger: trigger, Version: r.CurrentVersion,
		State: state, Started: slot.At.UTC().Format(time.RFC3339Nano), Ended: now.UTC().Format(time.RFC3339Nano),
		ErrorCode: code,
	}
	if _, err := sc.s.store.InsertRun(ctx, run); err != nil {
		sc.s.audit.Log("store_error", audit.Fields{Reason: "run_record"})
	}
	sc.s.noteChanged(changedRoutines)
	if state == store.RunMissed {
		sc.s.audit.Log("run_ended", audit.Fields{Reason: store.RunMissed})
	}
}
