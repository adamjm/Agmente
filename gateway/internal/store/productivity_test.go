package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

// dropV13 takes schema 13 off a database (projects.kind, its index and the five tables), so a test
// can rebuild an older shape. Reopening re-runs every migration above the recorded version, so a
// leftover table or column would make the schema 13 step fail. dropV11Columns calls it.
func dropV13(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, q := range []string{
		`DROP TABLE IF EXISTS run_notes`, `DROP TABLE IF EXISTS act_claims`,
		`DROP INDEX projects_one_workspace`,
		`ALTER TABLE projects DROP COLUMN kind`,
		`DROP TABLE routine_runs`,
		`DROP TABLE routine_versions`,
		`DROP TABLE routines`,
		`DROP TABLE tool_catalog`,
		`DROP TABLE proposals`,
		`DROP TABLE tool_sources`,
		`DROP TABLE item_sources`,
		`DROP TABLE items`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

// An old database (schema 12) opens as schema 13, keeps its projects, and reads them as code.
func TestMigrateV13(t *testing.T) {
	s, path := open(t)
	ctx := context.Background()
	if err := s.CreateProject(ctx, Project{ID: "aaaaaaaaaaaa", Name: "code", Path: "/r/a", Created: now(), Runner: "bob"}); err != nil {
		t.Fatal(err)
	}
	dropV13(t, s.db)
	dropItems(t, s.db)
	if _, err := s.db.Exec(`DROP TABLE device_key_nonces`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE device_keys`); err != nil {
		t.Fatal(err)
	}
	dropOwnerOff(t, s.db)
	if _, err := s.db.Exec(`PRAGMA user_version = 12`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	again, err := Open(path)
	if err != nil {
		t.Fatalf("a schema 12 database must open: %v", err)
	}
	defer again.Close()
	var version int
	if err := again.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 25 {
		t.Fatalf("schema version = %d, %v; want 25", version, err)
	}
	p, err := again.ProjectByID(ctx, "aaaaaaaaaaaa")
	if err != nil || p == nil || p.Kind != "" || p.Runner != "bob" {
		t.Fatalf("old project after migration = %+v, %v", p, err)
	}
	for _, name := range []string{"tool_catalog", "tool_sources", "routines", "routine_versions", "routine_runs", "projects_one_workspace"} {
		var n int
		if err := again.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = ?`, name).Scan(&n); err != nil || n != 1 {
			t.Fatalf("%s after migration: %d, %v", name, n, err)
		}
	}
}

// There is at most one workspace project, enforced by the database (plan 4.2).
func TestWorkspaceCreatedOnce(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if w, err := s.WorkspaceProject(ctx); err != nil || w != nil {
		t.Fatalf("no workspace yet: %+v, %v", w, err)
	}
	if err := s.CreateProject(ctx, Project{ID: "aaaaaaaaaaaa", Name: "ws", Path: "/r/ws", Created: now(), Kind: KindProductivity}); err != nil {
		t.Fatal(err)
	}
	err := s.CreateProject(ctx, Project{ID: "bbbbbbbbbbbb", Name: "ws2", Path: "/r/ws2", Created: now(), Kind: KindProductivity})
	if !errors.Is(err, ErrWorkspaceExists) {
		t.Fatalf("second workspace: %v; want ErrWorkspaceExists", err)
	}
	if err := s.CreateProject(ctx, Project{ID: "cccccccccccc", Name: "code", Path: "/r/code", Created: now()}); err != nil {
		t.Fatal(err)
	}
	w, err := s.WorkspaceProject(ctx)
	if err != nil || w == nil || w.ID != "aaaaaaaaaaaa" || w.Kind != KindProductivity {
		t.Fatalf("workspace = %+v, %v", w, err)
	}
	code, err := s.ProjectByID(ctx, "cccccccccccc")
	if err != nil || code == nil || code.Kind != "" {
		t.Fatalf("code project kind = %+v, %v", code, err)
	}
	if _, err := s.Projects(ctx); err != nil {
		t.Fatal(err)
	}
}

// An unknown kind is refused and nothing is stored.
func TestProjectKindIsCheckedOnCreate(t *testing.T) {
	s, _ := open(t)
	err := s.CreateProject(context.Background(), Project{ID: "aaaaaaaaaaaa", Name: "x", Path: "/r/x", Created: now(), Kind: "shell"})
	if err == nil || !strings.Contains(err.Error(), "kind") {
		t.Fatalf("unknown kind: %v; want a refusal naming kind", err)
	}
	if ps, _ := s.Projects(context.Background()); len(ps) != 0 {
		t.Fatalf("a refused project was stored: %+v", ps)
	}
}

// A new tool is off and class change; a changed schema updates the text and hash and keeps the
// owner's rule, class and reviewed hash.
func TestUpsertToolsNewIsOffAndAChangeKeepsTheRule(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	added, err := s.UpsertTools(ctx, "calendar", []ToolInput{
		{Name: "list_events", Title: "List", Description: "d1", InputSchema: `{"type":"object"}`, SchemaHash: "h1"},
		{Name: "create_event", Title: "Create", Description: "d2", InputSchema: `{}`, SchemaHash: "h2"},
	}, now(), "cli")
	if err != nil || added != 2 {
		t.Fatalf("first upsert added %d, %v; want 2", added, err)
	}
	tools, err := s.ListTools(ctx, "calendar")
	if err != nil || len(tools) != 2 {
		t.Fatalf("list = %+v, %v", tools, err)
	}
	for _, tl := range tools {
		if tl.Rule != RuleAsks || tl.Class != ClassChange || tl.ReviewedHash != "" || tl.OwnerOff {
			t.Fatalf("new tool %s = rule %q class %q reviewed %q; want asks, change, none", tl.Name, tl.Rule, tl.Class, tl.ReviewedHash)
		}
	}

	// The owner sets list_events to asks, reviewing h1.
	rev, err := s.SetToolRules(ctx, "calendar", 0, []RuleChange{{Name: "list_events", Rule: RuleAsks, ReviewedHash: "h1"}}, now(), "cli")
	if err != nil || rev != 1 {
		t.Fatalf("set rule: revision %d, %v", rev, err)
	}
	// The schema changes to h1b and a new tool appears.
	added, err = s.UpsertTools(ctx, "calendar", []ToolInput{
		{Name: "list_events", Title: "List 2", Description: "d1b", InputSchema: `{"type":"object","x":1}`, SchemaHash: "h1b"},
		{Name: "create_event", Title: "Create", Description: "d2", InputSchema: `{}`, SchemaHash: "h2"},
		{Name: "delete_event", Title: "Delete", Description: "d3", InputSchema: `{}`, SchemaHash: "h3"},
	}, now(), "cli")
	if err != nil || added != 1 {
		t.Fatalf("second upsert added %d, %v; want 1", added, err)
	}
	tools, _ = s.ListTools(ctx, "calendar")
	got := map[string]Tool{}
	for _, tl := range tools {
		got[tl.Name] = tl
	}
	le := got["list_events"]
	if le.Rule != RuleAsks || le.Class != ClassChange || le.ReviewedHash != "h1" {
		t.Fatalf("changed tool lost the owner's rule: %+v", le)
	}
	if le.SchemaHash != "h1b" || le.Title != "List 2" || le.InputSchema != `{"type":"object","x":1}` {
		t.Fatalf("changed tool did not take the new schema: %+v", le)
	}
	if got["delete_event"].Rule != RuleAsks || got["delete_event"].OwnerOff {
		t.Fatalf("new tool delete_event = %+v; want asks", got["delete_event"])
	}
	// Tools are per server: the same name on another server is a separate row.
	if _, err := s.UpsertTools(ctx, "mail", []ToolInput{{Name: "list_events", SchemaHash: "x"}}, now(), "cli"); err != nil {
		t.Fatal(err)
	}
	if other, _ := s.ListTools(ctx, "mail"); len(other) != 1 || other[0].Rule != RuleAsks {
		t.Fatalf("other server's tool = %+v", other)
	}
}

// Rule changes are all or nothing, checked against a revision, and never run a send tool.
func TestSetToolRulesRevisionAndAllOrNothing(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if _, err := s.UpsertTools(ctx, "calendar", []ToolInput{
		{Name: "a", SchemaHash: "ha"}, {Name: "b", SchemaHash: "hb"},
	}, now(), "cli"); err != nil {
		t.Fatal(err)
	}
	if r, err := s.SourceRevision(ctx, "calendar"); err != nil || r != 0 {
		t.Fatalf("revision of a new server = %d, %v; want 0", r, err)
	}

	// A stale revision changes nothing.
	if _, err := s.SetToolRules(ctx, "calendar", 7, []RuleChange{{Name: "a", Rule: RuleAsks, ReviewedHash: "ha"}}, now(), "cli"); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("stale revision: %v; want ErrStaleRevision", err)
	}
	// A batch with one unknown tool changes nothing, not even the good entry.
	if _, err := s.SetToolRules(ctx, "calendar", 0, []RuleChange{
		{Name: "a", Rule: RuleAsks, ReviewedHash: "ha"}, {Name: "ghost", Rule: RuleAsks, ReviewedHash: "hg"},
	}, now(), "cli"); !errors.Is(err, ErrUnknownTool) {
		t.Fatalf("unknown tool: %v; want ErrUnknownTool", err)
	}
	if r, _ := s.SourceRevision(ctx, "calendar"); r != 0 {
		t.Fatalf("revision moved on a refused batch: %d", r)
	}
	if tl, _ := s.ListTools(ctx, "calendar"); tl[0].Rule != RuleAsks {
		t.Fatalf("a refused batch changed a rule: %+v", tl[0])
	}

	rev, err := s.SetToolRules(ctx, "calendar", 0, []RuleChange{{Name: "a", Rule: RuleRuns, ReviewedHash: "ha", Reversible: boolPtr(true)}}, now(), "owner")
	if err != nil || rev != 1 {
		t.Fatalf("set: revision %d, %v; want 1", rev, err)
	}
	if _, err := s.SetToolRules(ctx, "calendar", 0, []RuleChange{{Name: "b", Rule: RuleOff}}, now(), "cli"); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("old revision after a change: %v; want ErrStaleRevision", err)
	}
	tl, _ := s.ListTools(ctx, "calendar")
	if tl[0].Rule != RuleRuns || tl[0].UpdatedBy != "owner" || tl[0].ReviewedHash != "ha" {
		t.Fatalf("stored rule = %+v", tl[0])
	}

	// A rule other than off needs the hash the owner reviewed; a wrong one is refused.
	if _, err := s.SetToolRules(ctx, "calendar", 1, []RuleChange{{Name: "b", Rule: RuleAsks, ReviewedHash: "old"}}, now(), "cli"); !errors.Is(err, ErrNotReviewed) {
		t.Fatalf("unreviewed rule: %v; want ErrNotReviewed", err)
	}
	if _, err := s.SetToolRules(ctx, "calendar", 1, []RuleChange{{Name: "b", Rule: "always"}}, now(), "cli"); err == nil {
		t.Fatal("an unknown rule was accepted")
	}
	// Duplicate names in one batch are refused.
	if _, err := s.SetToolRules(ctx, "calendar", 1, []RuleChange{{Name: "b", Rule: RuleOff}, {Name: "b", Rule: RuleOff}}, now(), "cli"); err == nil {
		t.Fatal("a duplicate name was accepted")
	}
	if r, _ := s.SourceRevision(ctx, "calendar"); r != 1 {
		t.Fatalf("revision after refusals = %d; want 1", r)
	}
}

// A send tool can never be set to runs (Q-1: the gateway keeps this as a second control).
func TestSendToolNeverRuns(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if _, err := s.UpsertTools(ctx, "mail", []ToolInput{{Name: "send_mail", SchemaHash: "h"}}, now(), "cli"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE tool_catalog SET class = 'send' WHERE tool_name = 'send_mail'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetToolRules(ctx, "mail", 0, []RuleChange{{Name: "send_mail", Rule: RuleRuns, ReviewedHash: "h"}}, now(), "cli"); !errors.Is(err, ErrRuleRefused) {
		t.Fatalf("send as runs: %v; want ErrRuleRefused", err)
	}
	if _, err := s.SetToolRules(ctx, "mail", 0, []RuleChange{{Name: "send_mail", Rule: RuleAsks, ReviewedHash: "h"}}, now(), "cli"); err != nil {
		t.Fatalf("send as asks: %v", err)
	}
}

func draft(id string) Routine {
	return Routine{
		ID: id, Name: "Morning", Enabled: true, Schedule: `{"days":[1,2,3,4,5],"times":["07:00"]}`,
		Timezone: "Europe/London", Runner: "assistant", ServerIDs: []string{"calendar", "mail"},
		Narrow: map[string]string{"calendar/list_events": RuleAsks}, Limits: `{"maxCalls":20}`,
		Created: now(), Updated: now(),
	}
}

func TestRoutinePutGetListAndVersions(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if err := s.PutRoutine(ctx, draft("aaaaaaaaaaaa")); err != nil {
		t.Fatal(err)
	}
	r, err := s.GetRoutine(ctx, "aaaaaaaaaaaa")
	if err != nil || r == nil || r.Name != "Morning" || !r.Enabled || len(r.ServerIDs) != 2 || r.Narrow["calendar/list_events"] != RuleAsks || r.CurrentVersion != 0 {
		t.Fatalf("get = %+v, %v", r, err)
	}
	if none, err := s.GetRoutine(ctx, "bbbbbbbbbbbb"); err != nil || none != nil {
		t.Fatalf("unknown routine = %+v, %v; want nil", none, err)
	}

	// Put again changes the fields and keeps the version counter.
	v1 := RoutineVersion{SHA256: strings.Repeat("a", 64), Note: "first", Created: now()}
	if n, err := s.AddRoutineVersion(ctx, "aaaaaaaaaaaa", v1); err != nil || n != 1 {
		t.Fatalf("add version: %d, %v; want 1", n, err)
	}
	edited := draft("aaaaaaaaaaaa")
	edited.Name = "Morning 2"
	edited.Enabled = false
	edited.PausedReason = "owner"
	if err := s.PutRoutine(ctx, edited); err != nil {
		t.Fatal(err)
	}
	r, _ = s.GetRoutine(ctx, "aaaaaaaaaaaa")
	if r.Name != "Morning 2" || r.Enabled || r.PausedReason != "owner" || r.CurrentVersion != 1 {
		t.Fatalf("after put = %+v", r)
	}

	if err := s.PutRoutine(ctx, draft("cccccccccccc")); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListRoutines(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}

	// Versions count up from 1 and are listed in order.
	if n, err := s.AddRoutineVersion(ctx, "aaaaaaaaaaaa", RoutineVersion{SHA256: strings.Repeat("b", 64), Created: now()}); err != nil || n != 2 {
		t.Fatalf("second version: %d, %v; want 2", n, err)
	}
	vs, err := s.RoutineVersions(ctx, "aaaaaaaaaaaa")
	if err != nil || len(vs) != 2 || vs[0].Version != 1 || vs[1].Version != 2 || vs[0].Note != "first" {
		t.Fatalf("versions = %+v, %v", vs, err)
	}
}

func TestRoutineRefusals(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	bad := draft("aaaaaaaaaaaa")
	bad.Narrow = map[string]string{"calendar/create_event": RuleRuns} // a routine may only narrow
	if err := s.PutRoutine(ctx, bad); err == nil {
		t.Fatal("a routine that widens a rule was stored")
	}
	bad = draft("aaaaaaaaaaaa")
	bad.Schedule = `{not json`
	if err := s.PutRoutine(ctx, bad); err == nil {
		t.Fatal("invalid schedule JSON was stored")
	}
	if err := s.PutRoutine(ctx, draft("")); err == nil {
		t.Fatal("an empty id was stored")
	}
	if _, err := s.AddRoutineVersion(ctx, "dddddddddddd", RoutineVersion{SHA256: strings.Repeat("c", 64), Created: now()}); err == nil {
		t.Fatal("a version for an unknown routine was stored")
	}
	if err := s.PutRoutine(ctx, draft("aaaaaaaaaaaa")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddRoutineVersion(ctx, "aaaaaaaaaaaa", RoutineVersion{SHA256: "not-a-hash", Created: now()}); err == nil {
		t.Fatal("a bad sha256 was stored")
	}
}

func newRun(id, slot string) Run {
	return Run{ID: id, RoutineID: "aaaaaaaaaaaa", Slot: slot, Trigger: TriggerSchedule, Version: 1, State: RunRunning, Started: now()}
}

func TestRunsSlotIsUniqueAndFinishOnce(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if err := s.PutRoutine(ctx, draft("aaaaaaaaaaaa")); err != nil {
		t.Fatal(err)
	}
	ok, err := s.InsertRun(ctx, newRun("run000000000001", "2026-12-24T07:00"))
	if err != nil || !ok {
		t.Fatalf("first insert = %v, %v; want true", ok, err)
	}
	// The same slot again is not an error: it reports that the run already exists.
	ok, err = s.InsertRun(ctx, newRun("run000000000002", "2026-12-24T07:00"))
	if err != nil || ok {
		t.Fatalf("same slot = %v, %v; want false and no error", ok, err)
	}
	if ok, err := s.InsertRun(ctx, newRun("run000000000003", "2026-12-25T07:00")); err != nil || !ok {
		t.Fatalf("next slot = %v, %v", ok, err)
	}
	if err := s.SetRunSession(ctx, "run000000000001", "sess-1"); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRun(ctx, "run000000000001", RunEnd{State: RunDone, Ended: now(), Counts: `{"reads":3}`}); err != nil {
		t.Fatal(err)
	}
	// A finished run cannot be finished again, and a run cannot be finished into running.
	if err := s.FinishRun(ctx, "run000000000001", RunEnd{State: RunFailed, Ended: now(), ErrorCode: "x"}); err == nil {
		t.Fatal("a finished run was finished again")
	}
	if err := s.FinishRun(ctx, "run000000000003", RunEnd{State: RunRunning, Ended: now()}); err == nil {
		t.Fatal("a run was finished into running")
	}
	if err := s.FinishRun(ctx, "nope", RunEnd{State: RunDone, Ended: now()}); err == nil {
		t.Fatal("an unknown run was finished")
	}
	if err := s.SetRunSession(ctx, "run000000000001", "sess-2"); err == nil {
		t.Fatal("the session of a finished run was changed")
	}

	got, err := s.GetRun(ctx, "run000000000001")
	if err != nil || got == nil || got.State != RunDone || got.SessionID != "sess-1" || got.Counts != `{"reads":3}` {
		t.Fatalf("finished run = %+v, %v", got, err)
	}
	runs, err := s.RunsByRoutine(ctx, "aaaaaaaaaaaa")
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs by routine = %+v, %v; want 2", runs, err)
	}
	left, err := s.RunningRuns(ctx)
	if err != nil || len(left) != 1 || left[0].ID != "run000000000003" {
		t.Fatalf("runs left running = %+v, %v; want only run000000000003", left, err)
	}
}

func TestRunRefusals(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if err := s.PutRoutine(ctx, draft("aaaaaaaaaaaa")); err != nil {
		t.Fatal(err)
	}
	// A run of a routine that does not exist is refused by the foreign key.
	orphan := newRun("run000000000009", "2026-12-24T07:00")
	orphan.RoutineID = "dddddddddddd"
	if _, err := s.InsertRun(ctx, orphan); err == nil {
		t.Fatal("a run of an unknown routine was stored")
	}
	bad := newRun("run000000000010", "2026-12-24T07:00")
	bad.Trigger = "cron"
	if _, err := s.InsertRun(ctx, bad); err == nil {
		t.Fatal("an unknown trigger was stored")
	}
	// missed and skipped are written as final states at once.
	missed := newRun("run000000000011", "2026-12-23T07:00")
	missed.State = RunMissed
	if ok, err := s.InsertRun(ctx, missed); err != nil || !ok {
		t.Fatalf("missed slot = %v, %v", ok, err)
	}
	if left, _ := s.RunningRuns(ctx); len(left) != 0 {
		t.Fatalf("a missed run counts as running: %+v", left)
	}
}

// A rule other than off needs a known class and a non-empty hash, and the owner's class is stored.
func TestToolRulesNeverLooserThanToolrules(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if _, err := s.UpsertTools(ctx, "mail", []ToolInput{{Name: "x"}}, now(), "cli"); err == nil {
		t.Fatal("a tool with no schema hash was stored")
	}
	if _, err := s.UpsertTools(ctx, "mail", []ToolInput{{Name: "x", SchemaHash: "h"}}, now(), "cli"); err != nil {
		t.Fatal(err)
	}
	// Empty hashes on both sides must not count as reviewed.
	if _, err := s.db.Exec(`UPDATE tool_catalog SET schema_hash = ''`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetToolRules(ctx, "mail", 0, []RuleChange{{Name: "x", Rule: RuleRuns, Reversible: boolPtr(true)}}, now(), "cli"); !errors.Is(err, ErrNotReviewed) {
		t.Fatalf("empty hash: %v; want ErrNotReviewed", err)
	}
	if _, err := s.db.Exec(`UPDATE tool_catalog SET schema_hash = 'h', class = 'Send'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetToolRules(ctx, "mail", 0, []RuleChange{{Name: "x", Rule: RuleRuns, ReviewedHash: "h"}}, now(), "cli"); !errors.Is(err, ErrRuleRefused) {
		t.Fatalf("unknown class: %v; want ErrRuleRefused", err)
	}
	for _, c := range []RuleChange{
		{Name: "x", Rule: RuleOff, Class: "SEND"},
		{Name: "x", Rule: RuleRuns, ReviewedHash: "h", Class: ClassSend},
	} {
		if _, err := s.SetToolRules(ctx, "mail", 0, []RuleChange{c}, now(), "cli"); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
	if _, err := s.SetToolRules(ctx, "mail", 0, []RuleChange{{Name: "x", Rule: RuleAsks, ReviewedHash: "h", Class: ClassSend}}, now(), "cli"); err != nil {
		t.Fatal(err)
	}
	if tl, _ := s.ListTools(ctx, "mail"); tl[0].Class != ClassSend || tl[0].Rule != RuleAsks {
		t.Fatalf("stored = %+v", tl[0])
	}
}

// A forgotten server's tools come back new and off, and an old revision stays stale.
func TestForgetServer(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	in := []ToolInput{{Name: "a", SchemaHash: "h"}}
	if _, err := s.UpsertTools(ctx, "mail", in, now(), "cli"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetToolRules(ctx, "mail", 0, []RuleChange{{Name: "a", Rule: RuleRuns, ReviewedHash: "h", Reversible: boolPtr(true)}}, now(), "cli"); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetServer(ctx, "mail"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertTools(ctx, "mail", in, now(), "cli"); err != nil {
		t.Fatal(err)
	}
	if tl, _ := s.ListTools(ctx, "mail"); len(tl) != 1 || tl[0].Rule != RuleAsks || tl[0].ReviewedHash != "" {
		t.Fatalf("re-added server kept its rule: %+v", tl)
	}
	if rev, _ := s.SourceRevision(ctx, "mail"); rev != 2 {
		t.Fatalf("revision = %d; want 2", rev)
	}
}

// An edit of a routine's files disables it until it is turned on again (D-144).
func TestRoutineEditPauses(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if err := s.PutRoutine(ctx, draft("aaaaaaaaaaaa")); err != nil {
		t.Fatal(err)
	}
	v := RoutineVersion{SHA256: strings.Repeat("a", 64), Created: now()}
	for n, enabled := range []bool{true, false} {
		if _, err := s.AddRoutineVersion(ctx, "aaaaaaaaaaaa", v); err != nil {
			t.Fatal(err)
		}
		r, err := s.GetRoutine(ctx, "aaaaaaaaaaaa")
		if err != nil || r.Enabled != enabled || (r.PausedReason == "edited") == enabled {
			t.Fatalf("after version %d: %+v, %v", n+1, r, err)
		}
	}
	bad := draft("aaaaaaaaaaaa")
	bad.PausedReason = "other"
	if err := s.PutRoutine(ctx, bad); err == nil {
		t.Fatal("an unknown paused reason was stored")
	}
}

// A migration that fails at its last step leaves a schema 12 database unchanged.
func TestMigrateV13IsAtomic(t *testing.T) {
	s, path := open(t)
	dropV13(t, s.db)
	dropOwnerOff(t, s.db)
	for _, q := range []string{`DROP TABLE device_key_nonces`, `DROP TABLE device_keys`, `CREATE TABLE routine_runs (x)`, `PRAGMA user_version = 12`} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	if again, err := Open(path); err == nil {
		again.Close()
		t.Fatal("a failing migration opened")
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	var version, n int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 12 {
		t.Fatalf("version = %d, %v; want 12", version, err)
	}
	if err := db.QueryRow(`SELECT (SELECT count(*) FROM sqlite_master WHERE name IN ('tool_catalog', 'routines', 'projects_one_workspace'))
		+ (SELECT count(*) FROM pragma_table_info('projects') WHERE name = 'kind')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("half a migration was left behind: %d, %v", n, err)
	}
	if _, err := db.Exec(`DROP TABLE routine_runs`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
}

// TestReversibleNeedsReviewAndIsClearedByClassChange: the flag is turned on only for the reviewed
// definition, and a class change without it clears it (FR-83).
func TestReversibleNeedsReviewAndIsClearedByClassChange(t *testing.T) {
	s, _ := open(t)
	defer s.Close()
	ctx := context.Background()
	if _, err := s.UpsertTools(ctx, "mail", []ToolInput{{Name: "a", SchemaHash: "h1"}}, now(), "cli"); err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{"", "h0"} {
		_, err := s.SetToolRules(ctx, "mail", 0, []RuleChange{{Name: "a", Rule: RuleOff, ReviewedHash: hash, Reversible: boolPtr(true)}}, now(), "owner")
		if !errors.Is(err, ErrNotReviewed) {
			t.Fatalf("reversible on with hash %q: %v; want ErrNotReviewed", hash, err)
		}
	}
	if _, err := s.SetToolRules(ctx, "mail", 0, []RuleChange{{Name: "a", Rule: RuleRuns, Class: ClassRead, ReviewedHash: "h1", Reversible: boolPtr(true)}}, now(), "owner"); err != nil {
		t.Fatal(err)
	}
	// read to change with no flag: runs is refused, and asks clears the flag.
	_, err := s.SetToolRules(ctx, "mail", 1, []RuleChange{{Name: "a", Rule: RuleRuns, Class: ClassChange, ReviewedHash: "h1"}}, now(), "owner")
	if !errors.Is(err, ErrIrreversible) {
		t.Fatalf("class change with runs: %v; want ErrIrreversible", err)
	}
	if _, err := s.SetToolRules(ctx, "mail", 1, []RuleChange{{Name: "a", Rule: RuleAsks, Class: ClassChange, ReviewedHash: "h1"}}, now(), "owner"); err != nil {
		t.Fatal(err)
	}
	if tl := findStoreTool(t, s, "mail", "a"); tl.Reversible {
		t.Fatalf("after a class change: %+v; want irreversible", tl)
	}
}

// TestIrreversibleNeverRuns: a tool the owner has not marked reversible cannot be saved as runs, a
// schema change makes it irreversible again and turns a stored runs into asks, and the migration
// keeps read tools runs and turns other runs into asks (FR-83, T-109, D-160).
func TestIrreversibleNeverRuns(t *testing.T) {
	s, path := open(t)
	ctx := context.Background()
	if _, err := s.UpsertTools(ctx, "mail", []ToolInput{
		{Name: "read_mail", SchemaHash: "r1"}, {Name: "move_mail", SchemaHash: "m1"},
	}, now(), "cli"); err != nil {
		t.Fatal(err)
	}
	for _, tl := range mustTools(t, s, "mail") {
		if tl.Reversible {
			t.Fatalf("new tool %s is reversible; want irreversible until the owner says so", tl.Name)
		}
	}
	// Runs on an irreversible tool is refused, with nothing written.
	if _, err := s.SetToolRules(ctx, "mail", 0, []RuleChange{{Name: "read_mail", Rule: RuleRuns, ReviewedHash: "r1"}}, now(), "cli"); !errors.Is(err, ErrRuleRefused) {
		t.Fatalf("irreversible runs: %v; want ErrRuleRefused", err)
	}
	// The owner marks it reversible and sets runs in one batch: accepted.
	rev, err := s.SetToolRules(ctx, "mail", 0, []RuleChange{{Name: "read_mail", Rule: RuleRuns, ReviewedHash: "r1", Reversible: boolPtr(true)}}, now(), "owner")
	if err != nil || rev != 1 {
		t.Fatalf("reversible runs: revision %d, %v", rev, err)
	}
	// Turning reversible off while runs is stored is refused; off with asks is accepted.
	if _, err := s.SetToolRules(ctx, "mail", 1, []RuleChange{{Name: "read_mail", Rule: RuleRuns, ReviewedHash: "r1", Reversible: boolPtr(false)}}, now(), "owner"); !errors.Is(err, ErrRuleRefused) {
		t.Fatalf("reversible off with runs: %v; want ErrRuleRefused", err)
	}
	if _, err := s.SetToolRules(ctx, "mail", 1, []RuleChange{{Name: "read_mail", Rule: RuleAsks, ReviewedHash: "r1", Reversible: boolPtr(false)}}, now(), "owner"); err != nil {
		t.Fatalf("irreversible asks: %v", err)
	}
	if tl := findStoreTool(t, s, "mail", "read_mail"); tl.Reversible || tl.Rule != RuleAsks {
		t.Fatalf("read_mail = %+v; want irreversible asks", tl)
	}
	// A schema change makes the tool irreversible again and turns runs into asks.
	if _, err := s.SetToolRules(ctx, "mail", 2, []RuleChange{{Name: "move_mail", Rule: RuleRuns, ReviewedHash: "m1", Reversible: boolPtr(true)}}, now(), "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertTools(ctx, "mail", []ToolInput{{Name: "move_mail", SchemaHash: "m2"}}, now(), "cli"); err != nil {
		t.Fatal(err)
	}
	if tl := findStoreTool(t, s, "mail", "move_mail"); tl.Reversible || tl.Rule != RuleAsks {
		t.Fatalf("changed move_mail = %+v; want irreversible asks", tl)
	}
	s.Close()

	// A schema 17 database: a read tool with runs stays runs, a change tool with runs becomes asks.
	old, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`ALTER TABLE tool_catalog DROP COLUMN reversible`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`UPDATE tool_catalog SET rule = 'runs', class = 'read', reviewed_hash = schema_hash WHERE tool_name = 'read_mail'`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`UPDATE tool_catalog SET rule = 'runs', class = 'change' WHERE tool_name = 'move_mail'`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`DROP TABLE device_key_nonces`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`DROP TABLE gateway_identity`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`DROP TABLE device_keys`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`ALTER TABLE run_notes DROP COLUMN flag`); err != nil {
		t.Fatal(err)
	}
	dropOwnerOff(t, old.db)
	if _, err := old.db.Exec(`PRAGMA user_version = 17`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`INSERT INTO tool_catalog (server_id, tool_name, title, description, input_schema, schema_hash, class, rule, reviewed_hash, first_seen, updated, updated_by)
		VALUES ('mail', 'moved', '', '', '', 'new', 'read', 'runs', 'old', '', '', '')`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	again, err := Open(path)
	if err != nil {
		t.Fatalf("schema 17 must open: %v", err)
	}
	defer again.Close()
	if tl := findStoreTool(t, again, "mail", "read_mail"); !tl.Reversible || tl.Rule != RuleRuns {
		t.Fatalf("migrated read tool = %+v; want reversible runs", tl)
	}
	if tl := findStoreTool(t, again, "mail", "moved"); tl.Reversible || tl.Rule != RuleAsks {
		t.Fatalf("migrated read tool changed since review = %+v; want irreversible asks", tl)
	}
	if tl := findStoreTool(t, again, "mail", "move_mail"); tl.Reversible || tl.Rule != RuleAsks {
		t.Fatalf("migrated change tool with runs = %+v; want irreversible asks", tl)
	}
}

func mustTools(t *testing.T, s *Store, server string) []Tool {
	t.Helper()
	list, err := s.ListTools(context.Background(), server)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func findStoreTool(t *testing.T, s *Store, server, name string) Tool {
	t.Helper()
	for _, tl := range mustTools(t, s, server) {
		if tl.Name == name {
			return tl
		}
	}
	t.Fatalf("no tool %s on %s", name, server)
	return Tool{}
}
