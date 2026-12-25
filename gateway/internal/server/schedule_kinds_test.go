package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"acpcode/gateway/internal/push"
	"acpcode/gateway/internal/store"
)

// Schedule kinds in the scheduler (D-169): a once routine is off after its slot, a missed slot is
// one push, and an interval that was asleep writes a bounded number of rows.

// addKindRoutine stores an enabled, rehearsed routine with the given schedule JSON in London time.
func (f *schedFixture) addKindRoutine(t *testing.T, id, schedule string) {
	t.Helper()
	ctx := context.Background()
	created := "2026-12-01T00:00:00Z"
	err := f.db.PutRoutine(ctx, store.Routine{
		ID: id, Name: "Kind", Enabled: true, Schedule: schedule, Timezone: "Europe/London",
		Created: created, Updated: created,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.AddRoutineVersion(ctx, id, store.RoutineVersion{SHA256: testDigest, Created: created}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.MarkRehearsed(ctx, id, 1, created); err != nil {
		t.Fatal(err)
	}
}

func onceJSON(t *testing.T, date, at string) string {
	t.Helper()
	b, err := json.Marshal(map[string]string{"kind": "once", "date": date, "time": at})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestOnceRoutineIsOffAfterItsSlotRuns(t *testing.T) {
	f := newSchedFixture(t)
	f.addKindRoutine(t, routineA, onceJSON(t, "2026-12-23", "07:00"))
	f.sc.last[routineA] = time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)

	f.sc.tick(context.Background())
	if len(f.calls) != 1 || f.calls[0] != "catch_up 2026-12-23T07:00" {
		t.Fatalf("begin calls = %v, want the one slot", f.calls)
	}
	cur, err := f.db.GetRoutine(context.Background(), routineA)
	if err != nil || cur == nil {
		t.Fatalf("routine: %v", err)
	}
	if cur.Enabled || cur.PausedReason != store.PausedOnceDone {
		t.Fatalf("after the slot the routine is enabled=%v reason=%q, want off with once_done", cur.Enabled, cur.PausedReason)
	}
	f.now = f.now.Add(time.Hour)
	f.sc.tick(context.Background())
	if len(f.calls) != 1 {
		t.Fatalf("begin calls after the routine is off = %v, want none", f.calls)
	}
}

func TestOnceRoutineThatWasMissedIsOffAndRecorded(t *testing.T) {
	f := newSchedFixture(t)
	f.addKindRoutine(t, routineA, onceJSON(t, "2026-12-20", "07:00"))
	f.sc.last[routineA] = time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)

	f.sc.tick(context.Background())
	if len(f.calls) != 0 {
		t.Fatalf("a missed slot must not run: %v", f.calls)
	}
	runs, err := f.db.RunsByRoutine(context.Background(), routineA)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].State != store.RunMissed || runs[0].Slot != "2026-12-20T07:00" {
		t.Fatalf("runs = %+v, want one missed row for the slot", runs)
	}
	cur, _ := f.db.GetRoutine(context.Background(), routineA)
	if cur.Enabled || cur.PausedReason != store.PausedOnceDone {
		t.Fatalf("a missed once routine must be off: enabled=%v reason=%q", cur.Enabled, cur.PausedReason)
	}
}

func TestMissedSlotsAreCappedAndOnePushIsSent(t *testing.T) {
	f := newSchedFixture(t)
	f.s.push = &pushDelivery{queue: make(chan pushJob, 64)}
	// Every 15 minutes, all week, asleep for three days: about 288 slots, of which one is a catch-up.
	f.addKindRoutine(t, routineA, `{"kind":"interval","days":[1,2,3,4,5,6,7],"everyMinutes":15,"from":"00:00","to":"23:45"}`)
	f.sc.last[routineA] = time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)

	f.sc.tick(context.Background())

	runs, err := f.db.RunsByRoutine(context.Background(), routineA)
	if err != nil {
		t.Fatal(err)
	}
	missed := 0
	for _, r := range runs {
		if r.State == store.RunMissed {
			missed++
		}
	}
	if missed != MaxRecordedMissed {
		t.Fatalf("missed rows = %d, want the cap of %d", missed, MaxRecordedMissed)
	}
	if len(f.calls) != 1 {
		t.Fatalf("begin calls = %v, want the one catch-up", f.calls)
	}
	if got := len(f.s.push.queue); got != 1 {
		t.Fatalf("pushes queued = %d, want exactly one for the check", got)
	}
	job := <-f.s.push.queue
	if job.event != push.RunMissed {
		t.Fatalf("push event = %q, want run_missed", job.event)
	}
	if !strings.Contains(f.buf.String(), "run_missed_capped") {
		t.Fatal("the rows not written are not counted in the audit log")
	}
}

// A fresh scheduler looks back 12 hours. Slots there that already have a row were not missed now.
func TestARestartDoesNotReportRunSlotsAsMissed(t *testing.T) {
	f := newSchedFixture(t)
	f.s.push = &pushDelivery{queue: make(chan pushJob, 8)}
	f.addRoutine(t, routineA, true, true, []string{"05:00", "07:00"}, "2026-12-01T00:00:00Z")
	for i, slot := range []string{"2026-12-23T05:00", "2026-12-23T07:00"} {
		if ok, err := f.db.InsertRun(context.Background(), store.Run{ID: []string{"a", "b"}[i], RoutineID: routineA, Slot: slot, Trigger: store.TriggerSchedule, State: store.RunDone, Started: "2026-12-23T05:00:00Z"}); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	f.sc.tick(context.Background())
	if got := len(f.s.push.queue); got != 0 {
		t.Fatalf("pushes queued = %d, want none", got)
	}
}
