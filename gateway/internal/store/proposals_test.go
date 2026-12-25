package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"acpcode/gateway/internal/proposals"
)

var propBase = time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)

// newStored builds a pending proposal through the pure package, so the hash is the real one.
func newStored(t *testing.T, id string, args string, rehearsal bool) StoredProposal {
	t.Helper()
	p, err := proposals.NewProposal(proposals.NewInput{
		ID: id, GroupID: "0123456789abcdef", RunID: "run1", RoutineID: "routine1",
		SessionID: "sess1", ServerID: "mail", Tool: "send_reply",
		Args: json.RawMessage(args), Rehearsal: rehearsal,
		Created: propBase, Expires: propBase.Add(12 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	return StoredProposal{Proposal: p, Summary: "Reply to Pat", SourceRef: `{"serverId":"mail"}`}
}

func insert(t *testing.T, s *Store, p StoredProposal) {
	t.Helper()
	if err := s.InsertProposal(context.Background(), p); err != nil {
		t.Fatal(err)
	}
}

func getP(t *testing.T, s *Store, id string) StoredProposal {
	t.Helper()
	p, err := s.GetProposal(context.Background(), id)
	if err != nil || p == nil {
		t.Fatalf("get %s: %v, %v", id, p, err)
	}
	return *p
}

func TestMigrateV14(t *testing.T) {
	s, path := open(t)
	dropReversible(t, s.db)
	ctx := context.Background()
	if err := s.CreateProject(ctx, Project{ID: "aaaaaaaaaaaa", Name: "code", Path: "/r/a", Created: now(), Runner: "bob"}); err != nil {
		t.Fatal(err)
	}
	insert(t, s, newStored(t, "p0000000000000000000000000000001", `{"a":1}`, false))
	if _, err := s.db.Exec(`DROP TABLE proposals`); err != nil {
		t.Fatal(err)
	}
	dropItems(t, s.db)
	if _, err := s.db.Exec(`DROP TABLE device_key_nonces`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE device_keys`); err != nil {
		t.Fatal(err)
	}
	dropOwnerOff(t, s.db)
	if _, err := s.db.Exec(`PRAGMA user_version = 13`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	again, err := Open(path)
	if err != nil {
		t.Fatalf("a schema 13 database must open: %v", err)
	}
	defer again.Close()
	var version, n int
	if err := again.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 24 {
		t.Fatalf("schema version = %d, %v; want 24", version, err)
	}
	if err := again.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'proposals'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("proposals table count = %d, %v", n, err)
	}
	p, err := again.ProjectByID(ctx, "aaaaaaaaaaaa")
	if err != nil || p == nil || p.Runner != "bob" {
		t.Fatalf("old project after migration = %+v, %v", p, err)
	}
}

func TestInsertRoundTrip(t *testing.T) {
	s, _ := open(t)
	in := newStored(t, "p0000000000000000000000000000001", `{"to":"pat@example.com","n":1}`, false)
	insert(t, s, in)
	got := getP(t, s, in.ID)
	if got.ID != in.ID || got.GroupID != in.GroupID || got.RunID != in.RunID || got.RoutineID != in.RoutineID ||
		got.SessionID != in.SessionID || got.ServerID != in.ServerID || got.Tool != in.Tool {
		t.Fatalf("identity columns changed: %+v", got)
	}
	if got.ArgsHash != in.ArgsHash || got.Revision != 1 || got.State != proposals.Pending || got.Rehearsal {
		t.Fatalf("hash, revision, state or rehearsal: %+v", got)
	}
	if string(got.Args) != string(in.Args) || string(got.OriginalArgs) != string(in.OriginalArgs) {
		t.Fatalf("arguments changed: %s / %s", got.Args, got.OriginalArgs)
	}
	if got.Summary != "Reply to Pat" || got.SourceRef != `{"serverId":"mail"}` {
		t.Fatalf("summary or source ref: %+v", got)
	}
	if !got.Created.Equal(propBase) || !got.Expires.Equal(propBase.Add(12*time.Hour)) {
		t.Fatalf("times: %v, %v", got.Created, got.Expires)
	}
	if none, err := s.GetProposal(context.Background(), "missing"); err != nil || none != nil {
		t.Fatalf("unknown id = %v, %v; want nil", none, err)
	}
}

func TestInsertRefusesBadRows(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	good := newStored(t, "p0000000000000000000000000000001", `{"a":1}`, false)

	notPending := good
	notPending.State = proposals.Executing
	badHash := good
	badHash.ArgsHash = "00"
	noID := good
	noID.ID = ""
	noExpiry := good
	noExpiry.Expires = time.Time{}
	badRev := good
	badRev.Revision = 0

	for name, p := range map[string]StoredProposal{"not pending": notPending, "bad hash": badHash, "no id": noID, "no expiry": noExpiry, "no revision": badRev} {
		if err := s.InsertProposal(ctx, p); err == nil {
			t.Errorf("%s: insert accepted", name)
		}
	}
	insert(t, s, good)
	if err := s.InsertProposal(ctx, good); err == nil {
		t.Fatal("a duplicate id was accepted")
	}
}

func TestClaimOnce(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	p := newStored(t, "p0000000000000000000000000000001", `{"a":1}`, false)
	insert(t, s, p)

	ok, err := s.ClaimProposal(ctx, p.ID, 1, p.ArgsHash, "phone/d1", propBase)
	if err != nil || !ok {
		t.Fatalf("first claim = %v, %v; want true", ok, err)
	}
	again, err := s.ClaimProposal(ctx, p.ID, 1, p.ArgsHash, "phone/d2", propBase)
	if err != nil || again {
		t.Fatalf("second claim = %v, %v; want false", again, err)
	}
	if got := getP(t, s, p.ID); got.State != proposals.Executing || got.DecidedBy != "phone/d1" {
		t.Fatalf("after claim: state %q by %q", got.State, got.DecidedBy)
	}
}

// Each condition of the claim is checked in SQL. A claim that fails any of them changes nothing.
func TestClaimRefusesWhenAnyConditionFails(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	p := newStored(t, "p0000000000000000000000000000001", `{"a":1}`, false)
	insert(t, s, p)
	rehearsal := newStored(t, "p0000000000000000000000000000002", `{"a":1}`, true)
	insert(t, s, rehearsal)

	cases := []struct {
		name     string
		id       string
		revision int
		hash     string
	}{
		{"wrong hash", p.ID, 1, "ff"},
		{"empty hash", p.ID, 1, ""},
		{"wrong revision", p.ID, 2, p.ArgsHash},
		{"rehearsal row", rehearsal.ID, 1, rehearsal.ArgsHash},
		{"unknown id", "missing", 1, p.ArgsHash},
	}
	for _, c := range cases {
		ok, err := s.ClaimProposal(ctx, c.id, c.revision, c.hash, "phone", propBase)
		if err != nil || ok {
			t.Errorf("%s: claim = %v, %v; want false, nil", c.name, ok, err)
		}
	}
	if got := getP(t, s, p.ID); got.State != proposals.Pending || got.DecidedBy != "" {
		t.Fatalf("a refused claim changed the row: %+v", got)
	}
	if got := getP(t, s, rehearsal.ID); got.State != proposals.Pending {
		t.Fatalf("a rehearsal row was claimed: %s", got.State)
	}
}

// Sixteen goroutines race for one approved proposal. Exactly one claim wins.
func TestClaimConcurrentExactlyOneWinner(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	p := newStored(t, "p0000000000000000000000000000001", `{"a":1}`, false)
	insert(t, s, p)

	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := s.ClaimProposal(ctx, p.ID, 1, p.ArgsHash, "phone", propBase)
			if err != nil {
				t.Error(err)
				return
			}
			if ok {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if n := wins.Load(); n != 1 {
		t.Fatalf("winners = %d; want exactly 1", n)
	}
}

func TestEditKeepsOriginalArguments(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	p := newStored(t, "p0000000000000000000000000000001", `{"body":"hi"}`, false)
	insert(t, s, p)

	edited, err := s.EditProposal(ctx, p.ID, p.ArgsHash, json.RawMessage(`{"body":"hello"}`), propBase)
	if err != nil {
		t.Fatal(err)
	}
	if edited.Revision != 2 || edited.ArgsHash == p.ArgsHash || string(edited.Args) != `{"body":"hello"}` {
		t.Fatalf("edit result: %+v", edited)
	}
	got := getP(t, s, p.ID)
	if got.Revision != 2 || got.ArgsHash != edited.ArgsHash || string(got.Args) != `{"body":"hello"}` {
		t.Fatalf("stored after edit: %+v", got)
	}
	if string(got.OriginalArgs) != `{"body":"hi"}` {
		t.Fatalf("original arguments changed: %s", got.OriginalArgs)
	}
	// The old revision can no longer claim.
	if ok, err := s.ClaimProposal(ctx, p.ID, 1, p.ArgsHash, "phone", propBase); err != nil || ok {
		t.Fatalf("claim at the old revision = %v, %v", ok, err)
	}
}

func TestEditRefusals(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	p := newStored(t, "p0000000000000000000000000000001", `{"body":"hi"}`, false)
	insert(t, s, p)

	var ref *proposals.RefusalError
	if _, err := s.EditProposal(ctx, p.ID, "ff", json.RawMessage(`{"body":"x"}`), propBase); !errors.As(err, &ref) || ref.Reason != proposals.ReasonChanged {
		t.Fatalf("wrong hash: %v", err)
	}
	if _, err := s.EditProposal(ctx, p.ID, p.ArgsHash, json.RawMessage(`[1]`), propBase); !errors.As(err, &ref) || ref.Reason != proposals.ReasonInvalidArgs {
		t.Fatalf("array arguments: %v", err)
	}
	if got := getP(t, s, p.ID); got.Revision != 1 || string(got.Args) != `{"body":"hi"}` {
		t.Fatalf("a refused edit changed the row: %+v", got)
	}
	if _, err := s.ClaimProposal(ctx, p.ID, 1, p.ArgsHash, "phone", propBase); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EditProposal(ctx, p.ID, p.ArgsHash, json.RawMessage(`{"body":"x"}`), propBase); !errors.As(err, &ref) || ref.Reason != proposals.ReasonAlreadyDecided {
		t.Fatalf("edit of an executing proposal: %v", err)
	}
	if _, err := s.EditProposal(ctx, "missing", p.ArgsHash, json.RawMessage(`{}`), propBase); !errors.Is(err, ErrNoProposal) {
		t.Fatalf("unknown id: %v", err)
	}
}

func TestDiscard(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	p := newStored(t, "p0000000000000000000000000000001", `{"a":1}`, false)
	insert(t, s, p)
	if err := s.DiscardProposal(ctx, p.ID, "phone", propBase); err != nil {
		t.Fatal(err)
	}
	if got := getP(t, s, p.ID); got.State != proposals.Discarded || got.DecidedBy != "phone" {
		t.Fatalf("after discard: %+v", got)
	}
	if err := s.DiscardProposal(ctx, p.ID, "phone", propBase); !errors.Is(err, proposals.ErrIllegalTransition) {
		t.Fatalf("second discard: %v", err)
	}

	q := newStored(t, "p0000000000000000000000000000002", `{"a":1}`, false)
	insert(t, s, q)
	if _, err := s.ClaimProposal(ctx, q.ID, 1, q.ArgsHash, "phone", propBase); err != nil {
		t.Fatal(err)
	}
	if err := s.DiscardProposal(ctx, q.ID, "phone", propBase); !errors.Is(err, proposals.ErrIllegalTransition) {
		t.Fatalf("discard of an executing proposal: %v", err)
	}
	if err := s.DiscardProposal(ctx, "missing", "phone", propBase); !errors.Is(err, ErrNoProposal) {
		t.Fatalf("unknown id: %v", err)
	}
}

func TestFinish(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	p := newStored(t, "p0000000000000000000000000000001", `{"a":1}`, false)
	insert(t, s, p)

	// Finishing a proposal that was never claimed is refused.
	if err := s.FinishProposal(ctx, p.ID, proposals.Executed, "ok", propBase); !errors.Is(err, proposals.ErrIllegalTransition) {
		t.Fatalf("finish from pending: %v", err)
	}
	if _, err := s.ClaimProposal(ctx, p.ID, 1, p.ArgsHash, "phone", propBase); err != nil {
		t.Fatal(err)
	}
	// Pending is never a finish target, and nothing leaves executing for pending or discarded.
	for _, to := range []proposals.State{proposals.Pending, proposals.Discarded, proposals.Expired, proposals.Executing} {
		if err := s.FinishProposal(ctx, p.ID, to, "x", propBase); !errors.Is(err, proposals.ErrIllegalTransition) {
			t.Fatalf("finish to %s: %v", to, err)
		}
	}
	if err := s.FinishProposal(ctx, p.ID, proposals.Failed, "upstream_error", propBase.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	got := getP(t, s, p.ID)
	if got.State != proposals.Failed || got.ResultCode != "upstream_error" || got.ExecutedAt.IsZero() {
		t.Fatalf("after finish: %+v", got)
	}
	if err := s.FinishProposal(ctx, p.ID, proposals.Executed, "ok", propBase); !errors.Is(err, proposals.ErrIllegalTransition) {
		t.Fatalf("second finish: %v", err)
	}
	if err := s.FinishProposal(ctx, "missing", proposals.Executed, "ok", propBase); !errors.Is(err, ErrNoProposal) {
		t.Fatalf("unknown id: %v", err)
	}
}

func TestRecoverMarksExecutingUnknown(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	running := newStored(t, "p0000000000000000000000000000001", `{"a":1}`, false)
	waiting := newStored(t, "p0000000000000000000000000000002", `{"a":2}`, false)
	insert(t, s, running)
	insert(t, s, waiting)
	if _, err := s.ClaimProposal(ctx, running.ID, 1, running.ArgsHash, "phone", propBase); err != nil {
		t.Fatal(err)
	}
	n, err := s.RecoverProposals(ctx, propBase.Add(time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("recover = %d, %v; want 1", n, err)
	}
	if got := getP(t, s, running.ID); got.State != proposals.Unknown || got.ResultCode != "gateway_restart" {
		t.Fatalf("recovered proposal: %+v", got)
	}
	if got := getP(t, s, waiting.ID); got.State != proposals.Pending {
		t.Fatalf("a pending proposal changed on recover: %s", got.State)
	}
	// An unknown proposal is never claimed again.
	if ok, err := s.ClaimProposal(ctx, running.ID, 1, running.ArgsHash, "phone", propBase); err != nil || ok {
		t.Fatalf("claim of an unknown proposal = %v, %v", ok, err)
	}
}

func TestExpireSweep(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	old := newStored(t, "p0000000000000000000000000000001", `{"a":1}`, false)
	fresh := newStored(t, "p0000000000000000000000000000002", `{"a":2}`, false)
	fresh.Expires = propBase.Add(48 * time.Hour)
	insert(t, s, old)
	insert(t, s, fresh)
	n, err := s.ExpireProposals(ctx, propBase.Add(13*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("expire = %d, %v; want 1", n, err)
	}
	if got := getP(t, s, old.ID); got.State != proposals.Expired {
		t.Fatalf("old proposal: %s", got.State)
	}
	if got := getP(t, s, fresh.ID); got.State != proposals.Pending {
		t.Fatalf("fresh proposal: %s", got.State)
	}
	// An executing proposal is never expired, even past its deadline.
	running := newStored(t, "p0000000000000000000000000000003", `{"a":3}`, false)
	insert(t, s, running)
	if _, err := s.ClaimProposal(ctx, running.ID, 1, running.ArgsHash, "phone", propBase); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExpireProposals(ctx, propBase.Add(100*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := getP(t, s, running.ID); got.State != proposals.Executing {
		t.Fatalf("an executing proposal expired: %s", got.State)
	}
}

func TestDeleteArgumentsOfOldClosedProposals(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	oldDone := newStored(t, "p0000000000000000000000000000001", `{"a":1}`, false)
	recentDone := newStored(t, "p0000000000000000000000000000002", `{"a":2}`, false)
	open1 := newStored(t, "p0000000000000000000000000000003", `{"a":3}`, false)
	for _, p := range []StoredProposal{oldDone, recentDone, open1} {
		insert(t, s, p)
	}
	if err := s.DiscardProposal(ctx, oldDone.ID, "phone", propBase); err != nil {
		t.Fatal(err)
	}
	if err := s.DiscardProposal(ctx, recentDone.ID, "phone", propBase.Add(9*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	cutoff := propBase.Add(8 * 24 * time.Hour) // seven days after the first close, not the second
	n, err := s.DeleteProposalArguments(ctx, cutoff)
	if err != nil || n != 1 {
		t.Fatalf("delete = %d, %v; want 1", n, err)
	}
	if got := getP(t, s, oldDone.ID); len(got.Args) != 0 || len(got.OriginalArgs) != 0 || got.ArgsHash == "" || got.State != proposals.Discarded {
		t.Fatalf("closed old proposal: %+v", got)
	}
	if got := getP(t, s, recentDone.ID); len(got.Args) == 0 {
		t.Fatal("a recently closed proposal lost its arguments")
	}
	if got := getP(t, s, open1.ID); len(got.Args) == 0 {
		t.Fatal("an open proposal lost its arguments")
	}
}

func TestListByStateAndRun(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	a := newStored(t, "p0000000000000000000000000000001", `{"a":1}`, false)
	b := newStored(t, "p0000000000000000000000000000002", `{"a":2}`, false)
	b.RunID = "run2"
	insert(t, s, a)
	insert(t, s, b)
	if err := s.DiscardProposal(ctx, b.ID, "phone", propBase); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListProposals(ctx, "", "")
	if err != nil || len(all) != 2 {
		t.Fatalf("all = %d, %v", len(all), err)
	}
	pending, err := s.ListProposals(ctx, "pending", "")
	if err != nil || len(pending) != 1 || pending[0].ID != a.ID {
		t.Fatalf("pending = %+v, %v", pending, err)
	}
	run2, err := s.ListProposals(ctx, "", "run2")
	if err != nil || len(run2) != 1 || run2[0].ID != b.ID {
		t.Fatalf("run2 = %+v, %v", run2, err)
	}
	if _, err := s.ListProposals(ctx, "bogus", ""); err == nil {
		t.Fatal("an unknown state filter was accepted")
	}
}

func refuseClaim(t *testing.T, s *Store, name, id string, rev int, hash string, at time.Time) {
	t.Helper()
	ok, err := s.ClaimProposal(context.Background(), id, rev, hash, "phone", at)
	if err != nil || ok {
		t.Errorf("%s: claim = %v, %v; want false, nil", name, ok, err)
	}
}

// The claim itself refuses a row past its deadline, so a late sweep or a slow executor cannot run it.
func TestClaimRefusesExpiredAndZeroTime(t *testing.T) {
	s, _ := open(t)
	p := newStored(t, "p0000000000000000000000000000001", `{"a":1}`, false)
	insert(t, s, p)
	refuseClaim(t, s, "at the deadline", p.ID, 1, p.ArgsHash, p.Expires)
	refuseClaim(t, s, "after the deadline", p.ID, 1, p.ArgsHash, p.Expires.Add(time.Hour))
	refuseClaim(t, s, "zero time", p.ID, 1, p.ArgsHash, time.Time{})
	if got := getP(t, s, p.ID); got.State != proposals.Pending {
		t.Fatalf("state = %s", got.State)
	}
	if ok, err := s.ClaimProposal(context.Background(), p.ID, 1, p.ArgsHash, "phone", p.Expires.Add(-time.Nanosecond)); err != nil || !ok {
		t.Fatalf("claim just before the deadline = %v, %v", ok, err)
	}
}

func TestClaimRefusesClosedEditedAndAlteredRows(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	ids := []string{"p1", "p2", "p3", "p4", "p5"}
	var ps []StoredProposal
	for _, id := range ids {
		p := newStored(t, id, `{"a":1}`, false)
		insert(t, s, p)
		ps = append(ps, p)
	}
	if err := s.DiscardProposal(ctx, "p1", "phone", propBase); err != nil {
		t.Fatal(err)
	}
	refuseClaim(t, s, "discarded", "p1", 1, ps[0].ArgsHash, propBase)
	if _, err := s.EditProposal(ctx, "p2", ps[1].ArgsHash, json.RawMessage(`{"a":2}`), propBase); err != nil {
		t.Fatal(err)
	}
	refuseClaim(t, s, "edited, old hash", "p2", 2, ps[1].ArgsHash, propBase)
	for _, q := range []string{
		`UPDATE proposals SET args_json = '{"a":9}' WHERE id = 'p3'`,
		`UPDATE proposals SET rehearsal = 2 WHERE id = 'p4'`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	refuseClaim(t, s, "arguments altered under the hash", "p3", 1, ps[2].ArgsHash, propBase)
	refuseClaim(t, s, "odd rehearsal value", "p4", 1, ps[3].ArgsHash, propBase)
	if !getP(t, s, "p4").Rehearsal {
		t.Error("a non-zero rehearsal value must read as a rehearsal")
	}
	if _, err := s.ExpireProposals(ctx, ps[4].Expires); err != nil {
		t.Fatal(err)
	}
	refuseClaim(t, s, "expired state, earlier clock", "p5", 1, ps[4].ArgsHash, propBase)
}

// The claim raises synchronous for its own commit and puts it back.
func TestClaimRestoresSyncSettings(t *testing.T) {
	s, _ := open(t)
	p := newStored(t, "p1", `{"a":1}`, false)
	insert(t, s, p)
	if ok, err := s.ClaimProposal(context.Background(), p.ID, 1, p.ArgsHash, "phone", propBase); err != nil || !ok {
		t.Fatal(ok, err)
	}
	var sync, full int
	if err := s.db.QueryRow(`PRAGMA synchronous`).Scan(&sync); err != nil || sync != 1 {
		t.Fatalf("synchronous = %d, %v; want 1 (NORMAL)", sync, err)
	}
	if err := s.db.QueryRow(`PRAGMA fullfsync`).Scan(&full); err != nil || full != 0 {
		t.Fatalf("fullfsync = %d, %v; want 0", full, err)
	}
}

// D-148: arguments and quoted text go; the row stays, encodes as JSON and cannot run.
func TestDeletedArgumentsLeaveAnInertRow(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	p := newStored(t, "p1", `{"a":1}`, false)
	p.Tentative = `{"title":"Call Pat"}`
	insert(t, s, p)
	if err := s.DiscardProposal(ctx, p.ID, "phone", propBase); err != nil {
		t.Fatal(err)
	}
	if n, err := s.DeleteProposalArguments(ctx, propBase.Add(time.Hour)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	got := getP(t, s, p.ID)
	if got.Summary != "" || got.Tentative != "" {
		t.Errorf("quoted text kept: %q %q", got.Summary, got.Tentative)
	}
	if _, err := json.Marshal(got.Proposal); err != nil {
		t.Errorf("a cleared row does not encode: %v", err)
	}
	refuseClaim(t, s, "cleared", p.ID, 1, p.ArgsHash, propBase)
}

func TestInsertRefusesLongSummary(t *testing.T) {
	s, _ := open(t)
	p := newStored(t, "p1", `{"a":1}`, false)
	p.Summary = strings.Repeat("x", proposals.MaxSummaryChars+1)
	if err := s.InsertProposal(context.Background(), p); err == nil {
		t.Fatal("a summary over the limit was stored")
	}
}

// Four processes race for one proposal in one database file. Exactly one claim wins.
func TestClaimAcrossProcesses(t *testing.T) {
	if path := os.Getenv("PROP_CHILD_DB"); path != "" {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		for {
			if _, err := os.Stat(path + ".go"); err == nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
		ok, err := s.ClaimProposal(context.Background(), "p1", 1, os.Getenv("PROP_CHILD_HASH"), "child", propBase)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			os.Stdout.WriteString("CLAIM-WON\n")
		}
		return
	}
	path := filepath.Join(t.TempDir(), "gateway.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := newStored(t, "p1", `{"a":1}`, false)
	insert(t, s, p)
	var cmds []*exec.Cmd
	var outs []*strings.Builder
	for i := 0; i < 4; i++ {
		c := exec.Command(os.Args[0], "-test.run=^TestClaimAcrossProcesses$", "-test.v")
		c.Env = append(os.Environ(), "PROP_CHILD_DB="+path, "PROP_CHILD_HASH="+p.ArgsHash)
		out := &strings.Builder{}
		c.Stdout, c.Stderr = out, out
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		cmds, outs = append(cmds, c), append(outs, out)
	}
	time.Sleep(300 * time.Millisecond)
	if err := os.WriteFile(path+".go", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	wins := 0
	for i, c := range cmds {
		if err := c.Wait(); err != nil {
			t.Errorf("child: %v\n%s", err, outs[i])
		}
		wins += strings.Count(outs[i].String(), "CLAIM-WON")
	}
	if wins != 1 {
		t.Fatalf("winners = %d; want exactly 1", wins)
	}
}

// A run's note describes the arguments the run sent: an owner's edit drops it, and the run cannot
// describe the edited arguments.
func TestEditDropsTheNoteAndRefusesANewOne(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	p := newStored(t, "e1", `{"body":"hi"}`, false)
	p.Summary, p.Tentative = "", ""
	insert(t, s, p)
	if err := s.AnnotateProposal(ctx, p.RunID, p.ID, "says hi", "", `{"itemId":"t"}`, 5); err != nil {
		t.Fatal(err)
	}
	noted := getP(t, s, p.ID)
	if noted.ArgsHash != p.ArgsHash || noted.Revision != p.Revision {
		t.Fatal("a note must not change what the owner approves")
	}
	edited, err := s.EditProposal(ctx, p.ID, p.ArgsHash, json.RawMessage(`{"body":"bye"}`), propBase)
	if err != nil {
		t.Fatal(err)
	}
	stored := getP(t, s, p.ID)
	if edited.Summary != "" || stored.Summary != "" || stored.Tentative != "" {
		t.Fatalf("the note outlived the edit: %q %q", stored.Summary, stored.Tentative)
	}
	if err := s.AnnotateProposal(ctx, p.RunID, p.ID, "says hi", "", "", 5); !errors.Is(err, ErrNoteClosed) {
		t.Fatalf("err = %v", err)
	}
}

func TestAskSessionGoesWithTheSession(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	for range 2 {
		if err := s.MarkAskSession(ctx, "s1"); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := s.IsAskSession(ctx, "s1"); err != nil || !ok {
		t.Fatalf("mark = %v %v", ok, err)
	}
	if err := s.DeleteSession(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.IsAskSession(ctx, "s1"); err != nil || ok {
		t.Fatalf("mark after delete = %v %v", ok, err)
	}
}
