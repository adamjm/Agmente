package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"acpcode/gateway/internal/store"
)

// cacheRepo makes a folder with n untracked files, old enough to be trusted from the cache (the racy
// window of snapshot_cache.go), and returns the server and project.
func cacheRepo(t *testing.T, n int) (*Server, store.Project) {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("the snapshot cache needs the inode and change time of a file")
	}
	s, p := gitTestServer(t)
	mustGit(t, p.Path, "init", "-q")
	for i := 0; i < n; i++ {
		if err := os.WriteFile(filepath.Join(p.Path, fmt.Sprintf("f%03d.txt", i)), []byte(fmt.Sprintf("content %d\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(snapshotRacyWindow + 100*time.Millisecond) // files last changed before the window
	return s, p
}

func coldTree(t *testing.T, s *Server, p store.Project) string {
	t.Helper()
	s.snapHashes.drop(p.ID)
	tree, err := s.takeSnapshot(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// NFR-26: an unchanged project hashes no file the second time.
func TestSnapshotCacheHashesNoFileAgainWhenNothingChanged(t *testing.T) {
	s, p := cacheRepo(t, 60)
	first, hashed1, err := s.takeSnapshotStats(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if hashed1 != 60 {
		t.Fatalf("the first snapshot hashed %d files, want 60", hashed1)
	}
	second, hashed2, err := s.takeSnapshotStats(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if hashed2 != 0 {
		t.Fatalf("the second snapshot hashed %d files, want 0", hashed2)
	}
	if first != second {
		t.Fatalf("the trees differ: %s and %s", first, second)
	}
}

// A changed file whose modification time is restored still changes its change time, so the cache
// misses and the new content is in the tree.
func TestSnapshotCacheSeesAFileChangedWithItsTimeRestored(t *testing.T) {
	s, p := cacheRepo(t, 5)
	ctx := context.Background()
	if _, _, err := s.takeSnapshotStats(ctx, p); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(p.Path, "f002.txt")
	before, err := os.Lstat(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("CONTENT 2\n"), 0o644); err != nil { // same size, new bytes
		t.Fatal(err)
	}
	if err := os.Chtimes(target, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	tree, hashed, err := s.takeSnapshotStats(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if hashed != 1 {
		t.Fatalf("hashed %d files, want only the changed one", hashed)
	}
	if want := coldTree(t, s, p); tree != want {
		t.Fatalf("the snapshot holds stale content: %s, a cold snapshot gives %s", tree, want)
	}
}

// A file changed in the same timestamp tick as it was hashed matches its own old stamp. It is not
// cached, so the next snapshot hashes it again.
func TestSnapshotCacheDoesNotTrustAYoungFile(t *testing.T) {
	s, p := gitTestServer(t)
	mustGit(t, p.Path, "init", "-q")
	target := filepath.Join(p.Path, "young.txt")
	if err := os.WriteFile(target, []byte("aaaa\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, hashed, err := s.takeSnapshotStats(ctx, p); err != nil || hashed != 1 {
		t.Fatalf("first snapshot: hashed %d, %v", hashed, err)
	}
	if err := os.WriteFile(target, []byte("bbbb\n"), 0o644); err != nil { // same size, same tick
		t.Fatal(err)
	}
	tree, hashed, err := s.takeSnapshotStats(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if hashed != 1 {
		t.Fatalf("a file younger than the racy window was served from the cache (hashed %d)", hashed)
	}
	if want := coldTree(t, s, p); tree != want {
		t.Fatalf("stale tree %s, want %s", tree, want)
	}
}

// When the tree cannot be built from the cache (here: a cached hash the object store does not hold),
// the cache is dropped and the full snapshot is taken once.
func TestSnapshotCacheFallsBackToTheFullSnapshot(t *testing.T) {
	s, p := cacheRepo(t, 4)
	ctx := context.Background()
	if _, _, err := s.takeSnapshotStats(ctx, p); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(filepath.Join(p.Path, "f001.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// A hash that names no object: update-index refuses it.
	s.snapHashes.put(p.ID, "f001.txt", stampOf(info), "0123456789012345678901234567890123456789", time.Now())
	tree, hashed, err := s.takeSnapshotStats(ctx, p)
	if err != nil {
		t.Fatalf("the fallback should succeed: %v", err)
	}
	if hashed != 4 {
		t.Fatalf("the full snapshot hashed %d files, want 4", hashed)
	}
	if want := coldTree(t, s, p); tree != want {
		t.Fatalf("fallback tree %s, want %s", tree, want)
	}
}

// Entries are never stored for a young file, and a stamp that differs in change time alone is a miss.
func TestSnapshotCacheStampRules(t *testing.T) {
	var c snapshotCache
	now := time.Now()
	st := fileStamp{size: 3, mtime: now.Add(-time.Hour).UnixNano(), ctime: now.Add(-time.Hour).UnixNano(), ino: 7, ok: true}
	c.put("p", "a", st, "h1", now)
	if h, ok := c.get("p", "a", st); !ok || h != "h1" {
		t.Fatalf("an old file is cached: %q %v", h, ok)
	}
	changedCtime := st
	changedCtime.ctime++
	if _, ok := c.get("p", "a", changedCtime); ok {
		t.Fatal("a changed change time is a miss")
	}
	changedInode := st
	changedInode.ino++
	if _, ok := c.get("p", "a", changedInode); ok {
		t.Fatal("a changed inode is a miss")
	}
	young := st
	young.mtime = now.Add(-time.Second).UnixNano()
	c.put("p", "b", young, "h2", now)
	if _, ok := c.get("p", "b", young); ok {
		t.Fatal("a file changed within the racy window is not stored")
	}
	noStamp := st
	noStamp.ok = false
	c.put("p", "c", noStamp, "h3", now)
	if _, ok := c.get("p", "c", noStamp); ok {
		t.Fatal("a file without a stamp is never cached")
	}
	c.drop("p")
	if n := c.size("p"); n != 0 {
		t.Fatalf("drop left %d entries", n)
	}
}

// The cache of a project holds at most snapshotCacheMax entries.
func TestSnapshotCacheIsBounded(t *testing.T) {
	var c snapshotCache
	old := time.Now().Add(-time.Hour)
	st := fileStamp{size: 1, mtime: old.UnixNano(), ctime: old.UnixNano(), ok: true}
	for i := 0; i <= snapshotCacheMax; i++ {
		c.put("p", fmt.Sprintf("f%d", i), st, "h", old.Add(time.Minute))
	}
	if n := c.size("p"); n > snapshotCacheMax {
		t.Fatalf("the cache holds %d entries, more than %d", n, snapshotCacheMax)
	}
}

// NFR-26 measured: a generated project of 10,000 files in 100 folders. The first snapshot hashes all
// of them, the second hashes none. Skipped unless ACPCODE_TEST_NFR26=1. The folder is in the test's
// temporary directory and is removed when the test ends.
func TestSnapshotCacheTenThousandFilesNFR26(t *testing.T) {
	if os.Getenv("ACPCODE_TEST_NFR26") == "" {
		t.Skip("set ACPCODE_TEST_NFR26=1 to generate 10,000 files and time two snapshots")
	}
	s, p := gitTestServer(t)
	mustGit(t, p.Path, "init", "-q")
	for d := 0; d < 100; d++ {
		dir := filepath.Join(p.Path, fmt.Sprintf("d%03d", d))
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for f := 0; f < 100; f++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%03d.txt", f)), []byte(fmt.Sprintf("%d %d\n", d, f)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	time.Sleep(snapshotRacyWindow + 100*time.Millisecond)
	ctx := context.Background()
	t0 := time.Now()
	tree1, hashed1, err := s.takeSnapshotStats(ctx, p)
	first := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	t0 = time.Now()
	tree2, hashed2, err := s.takeSnapshotStats(ctx, p)
	second := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("NFR-26: 10,000 files: first snapshot %v, hashed %d; second snapshot %v, hashed %d", first.Round(time.Millisecond), hashed1, second.Round(time.Millisecond), hashed2)
	if hashed1 != 10000 {
		t.Fatalf("the first snapshot hashed %d files, want 10,000", hashed1)
	}
	if hashed2 != 0 {
		t.Fatalf("the second snapshot hashed %d files, want 0", hashed2)
	}
	if tree1 != tree2 {
		t.Fatalf("the trees differ: %s and %s", tree1, tree2)
	}
}
