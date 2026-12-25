package store

import (
	"context"
	"testing"
)

const actA = "11111111-2222-4333-8444-555555555555"
const actB = "66666666-7777-4888-8999-aaaaaaaaaaaa"

// TestMigrateV16: a schema 15 database opens, gains the act table, and keeps its data.
func TestMigrateV16(t *testing.T) {
	s, path := open(t)
	dropReversible(t, s.db)
	if _, err := s.db.Exec(`DROP TABLE IF EXISTS run_notes`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE act_claims`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE device_key_nonces`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE device_keys`); err != nil {
		t.Fatal(err)
	}
	dropOwnerOff(t, s.db)
	if _, err := s.db.Exec(`PRAGMA user_version = 15`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	again, err := Open(path)
	if err != nil {
		t.Fatalf("a schema 15 database must open: %v", err)
	}
	defer again.Close()
	var version, n int
	if err := again.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 24 {
		t.Fatalf("schema version = %d, %v; want 24", version, err)
	}
	if err := again.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'act_claims'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("act_claims table count = %d, %v", n, err)
	}
	if ok, err := again.ClaimAct(context.Background(), actA, "req", "2026-12-24T09:00:00.000Z"); err != nil || !ok {
		t.Fatalf("the migrated table must accept a claim: %v, %v", ok, err)
	}
}

// TestActClaimLifecycle: a claim is made once, a finished record is read back, an unfinished one is
// reported as claimed, and only finished rows older than the cut-off are pruned.
func TestActClaimLifecycle(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if ok, err := s.ClaimAct(ctx, actA, "req", "2026-12-24T09:00:00.000Z"); err != nil || !ok {
		t.Fatalf("first claim = %v, %v", ok, err)
	}
	if ok, err := s.ClaimAct(ctx, actA, "req", "2026-12-24T09:00:01.000Z"); err != nil || ok {
		t.Fatalf("a second claim of one clientId must be refused: %v, %v", ok, err)
	}
	rec, err := s.ActRecord(ctx, actA)
	if err != nil || rec == nil || rec.Done || rec.Request != "req" {
		t.Fatalf("unfinished record = %+v, %v; want a claimed row", rec, err)
	}
	if err := s.FinishAct(ctx, actA, "2026-12-24T09:00:02.000Z", true, `{"item":{}}`); err != nil {
		t.Fatal(err)
	}
	rec, err = s.ActRecord(ctx, actA)
	if err != nil || rec == nil || !rec.Done || !rec.OK || rec.Result != `{"item":{}}` {
		t.Fatalf("finished record = %+v, %v", rec, err)
	}
	if _, err := s.ClaimAct(ctx, actB, "req", "2026-12-01T09:00:00.000Z"); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishAct(ctx, actB, "2026-12-01T09:00:01.000Z", false, `{"code":-32603}`); err != nil {
		t.Fatal(err)
	}
	// A claim that never finished is kept whatever its age: its call may have been made.
	const stale = "11111111-1111-4111-8111-111111111111"
	if _, err := s.ClaimAct(ctx, stale, "req", "2026-12-01T09:00:00.000Z"); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneActs(ctx, "2026-12-20T00:00:00.000Z"); err != nil {
		t.Fatal(err)
	}
	if rec, _ := s.ActRecord(ctx, actB); rec != nil {
		t.Fatalf("a finished record older than the cut-off must be pruned: %+v", rec)
	}
	if rec, _ := s.ActRecord(ctx, actA); rec == nil {
		t.Fatal("a recent finished record must stay")
	}
	if rec, _ := s.ActRecord(ctx, stale); rec == nil || rec.Done {
		t.Fatalf("an unfinished claim must stay: %+v", rec)
	}
}
