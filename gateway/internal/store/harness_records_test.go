package store

import (
	"context"
	"path/filepath"
	"testing"
)

// The newest probe of a runner is the one read (D-164). Another runner's records do not count.
func TestHarnessRecordsNewestWins(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if got, err := s.LatestHarnessRecord(ctx, "box"); err != nil || got != nil {
		t.Fatalf("no record: %+v, %v", got, err)
	}
	old, err := s.PutHarnessRecord(ctx, HarnessRecord{Runner: "box", Harness: "claude", CommandHash: "a", BinaryPath: "/x", AdapterVersion: "1", Cells: `{"bash":"fail"}`})
	if err != nil {
		t.Fatal(err)
	}
	newer, err := s.PutHarnessRecord(ctx, HarnessRecord{Runner: "box", Harness: "claude", CommandHash: "b", BinaryPath: "/x", AdapterVersion: "1", Cells: `{"bash":"pass"}`})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutHarnessRecord(ctx, HarnessRecord{Runner: "other", Harness: "omp", Cells: `{}`}); err != nil {
		t.Fatal(err)
	}
	got, err := s.LatestHarnessRecord(ctx, "box")
	if err != nil || got == nil || got.ID != newer || got.CommandHash != "b" {
		t.Fatalf("latest = %+v, %v; want record %d", got, err, newer)
	}
	all, err := s.HarnessRecords(ctx, "box")
	if err != nil || len(all) != 2 || all[1].ID != old {
		t.Fatalf("list = %+v, %v", all, err)
	}
	if _, err := s.PutHarnessRecord(ctx, HarnessRecord{Runner: "box"}); err == nil {
		t.Fatal("a record with no harness and no cells was stored")
	}
}
