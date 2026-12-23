package store

import (
	"context"
	"path/filepath"
	"testing"
)

// A passed rehearsal marks its version; an older one never moves the mark back, and a version that
// does not exist is refused without a change (D-144).
func TestMarkRehearsed(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const id = "0123456789ab"
	if err := db.PutRoutine(ctx, Routine{ID: id, Name: "r", Schedule: `{}`, Timezone: "UTC", Created: "2026-12-01T00:00:00Z", Updated: "2026-12-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := db.AddRoutineVersion(ctx, id, RoutineVersion{SHA256: testHash, Created: "2026-12-01T00:00:00Z"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.MarkRehearsed(ctx, id, 2, "2026-12-02T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkRehearsed(ctx, id, 1, "2026-12-03T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	r, _ := db.GetRoutine(ctx, id)
	if r.RehearsedVersion != 2 {
		t.Fatalf("rehearsed = %d, want 2", r.RehearsedVersion)
	}
	if err := db.MarkRehearsed(ctx, id, 9, "2026-12-04T00:00:00Z"); err == nil {
		t.Fatal("a missing version was marked")
	}
}

const testHash = "0000000000000000000000000000000000000000000000000000000000000001"
