package server

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/store"
)

// browseProjectAt is a project whose folder is dir, with the given deny-list.
func browseProjectAt(t *testing.T, dir string, deny ...string) *store.Project {
	t.Helper()
	real, err := realpath(dir)
	if err != nil {
		t.Fatal(err)
	}
	return &store.Project{ID: "p1", Path: real, DenyPaths: deny}
}

func TestBrowseResolveRefusesGitSecretAndEscapes(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{filepath.Join(root, "src", ".git"), filepath.Join(root, "secrets"), outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	browseWrite(t, filepath.Join(root, "src", "a.txt"), "a")
	browseWrite(t, filepath.Join(root, "src", ".git", "config"), "x")
	browseWrite(t, filepath.Join(root, "secrets", "k.txt"), "k")
	browseWrite(t, filepath.Join(outside, "o.txt"), "o")
	browseWrite(t, filepath.Join(root, "notes.txt"), "n")
	if err := os.Symlink(filepath.Join(outside, "o.txt"), filepath.Join(root, "link-out.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "notes.txt"), filepath.Join(root, "link-ok.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "src", ".git", "config"), filepath.Join(root, "link-git.txt")); err != nil {
		t.Fatal(err)
	}
	p := browseProjectAt(t, root)
	cases := map[string]string{
		"../outside/o.txt": "path",
		"/etc/passwd":      "path",
		"src/../notes.txt": "path",
		"src/.git/config":  "git",
		"SRC/.Git/config":  "git",
		"link-git.txt":     "git",
		"link-out.txt":     "outside_root",
		"secrets/k.txt":    "secret",
		"Secrets/K.txt":    "secret",
		"missing.txt":      "not_found",
		"src/a.txt\x01":    "path",
	}
	for rel, want := range cases {
		_, _, got := browseResolve(p, rel)
		if got != want {
			t.Errorf("browseResolve(%q) = %q, want %q", rel, got, want)
		}
	}
	if _, info, reason := browseResolve(p, "link-ok.txt"); reason != "" || !info.Mode().IsRegular() {
		t.Errorf("a link inside the project = %q, want a regular file", reason)
	}
	if _, _, reason := browseResolve(p, "src"); reason != "" {
		t.Errorf("a folder resolves: %q", reason)
	}
}

func TestBrowseResolveHonoursTheProjectDenyList(t *testing.T) {
	root := t.TempDir()
	browseWrite(t, filepath.Join(root, "vault", "a.txt"), "a")
	browseWrite(t, filepath.Join(root, "other", "b.txt"), "b")
	p := browseProjectAt(t, root, "vault/*")
	if _, _, reason := browseResolve(p, "vault/a.txt"); reason != "secret" {
		t.Errorf("vault/a.txt = %q, want secret", reason)
	}
	if _, _, reason := browseResolve(p, "other/b.txt"); reason != "" {
		t.Errorf("other/b.txt = %q, want allowed", reason)
	}
}

func TestBrowseEtagChangesWhenAFileIsReplacedBySameSize(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")
	browseWrite(t, path, "aaaa")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	tagBefore := browseEtag(before)
	if err := os.Rename(writeTemp(t, dir, "bbbb"), path); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if before.Size() != after.Size() {
		t.Fatalf("test setup: sizes differ")
	}
	if tagBefore == browseEtag(after) {
		t.Fatal("a file replaced by one of the same size kept its etag")
	}
	if tagBefore != browseEtag(before) {
		t.Fatal("the etag is not stable for an unchanged file")
	}
}

func TestBrowseCursorRoundTripAndRefusal(t *testing.T) {
	c := browseCursor{Dir: true, Name: "src"}
	got, ok := decodeBrowseCursor(encodeBrowseCursor(c))
	if !ok || got != c {
		t.Fatalf("round trip = %+v %v", got, ok)
	}
	for _, bad := range []string{"!!!", "e30", encodeBrowseCursor(browseCursor{})} {
		if _, ok := decodeBrowseCursor(bad); ok {
			t.Errorf("cursor %q accepted", bad)
		}
	}
}

func TestBrowseLessPutsFoldersFirstThenNames(t *testing.T) {
	items := []browseItem{
		{entry: browseEntry{Name: "b.txt"}},
		{dir: true, entry: browseEntry{Name: "z"}},
		{entry: browseEntry{Name: "a.txt"}},
		{dir: true, entry: browseEntry{Name: "a"}},
	}
	want := []string{"a", "z", "a.txt", "b.txt"}
	for i := 0; i < len(items); i++ {
		for j := i + 1; j < len(items); j++ {
			if browseLess(items[j], items[i]) < 0 {
				items[i], items[j] = items[j], items[i]
			}
		}
	}
	for i, it := range items {
		if it.entry.Name != want[i] {
			t.Fatalf("order = %v", items)
		}
	}
}

func TestReadNamesIsCappedAtTwentyThousand(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < browseListCap+1; i++ {
		f, err := os.Create(filepath.Join(dir, fmt.Sprintf("f%05d", i)))
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	names, truncated, err := readNames(root)
	if err != nil {
		t.Fatal(err)
	}
	if !truncated || len(names) != browseListCap {
		t.Fatalf("got %d names, truncated=%v; want %d and true", len(names), truncated, browseListCap)
	}
}

func TestReadArgsRefusesLengthAndOffsetOutsideTheRange(t *testing.T) {
	ok := func(raw string) bool {
		v, err := jsonv.Parse([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		_, rerr := readArgs(v)
		return rerr == nil
	}
	cases := map[string]bool{
		`{}`:                true,
		`{"length":1}`:      true,
		`{"length":262144}`: true,
		`{"length":262145}`: false, // 257 KiB
		`{"length":0}`:      false,
		`{"length":1.5}`:    false,
		`{"offset":-1}`:     false,
		`{"offset":"0"}`:    false,
		`{"etag":5}`:        false,
	}
	for raw, want := range cases {
		if got := ok(raw); got != want {
			t.Errorf("readArgs(%s) ok=%v, want %v", raw, got, want)
		}
	}
}

func TestTurnWindowsAndNewestWins(t *testing.T) {
	spans := []store.TurnSpan{
		{Turn: 1, Start: "2026-12-25T10:00:00.000Z", End: "2026-12-25T10:05:00.000Z"},
		{Turn: 2, Start: "2026-12-25T10:04:00.000Z", End: "2026-12-25T10:10:00.000Z"},
		{Turn: 3, Start: "2026-12-25T11:00:00.000Z"}, // never ended: lasts to now
	}
	now := time.Date(2026, 12, 25, 11, 30, 0, 0, time.UTC)
	ws := turnWindows(spans, now)
	if len(ws) != 3 {
		t.Fatalf("windows = %d", len(ws))
	}
	at := func(hh, mm int) time.Time { return time.Date(2026, 12, 25, hh, mm, 0, 0, time.UTC) }
	if got := windowOf(ws, at(10, 1)); got != 1 {
		t.Errorf("10:01 -> turn %d, want 1", got)
	}
	// 10:04:30 lies in turns 1 and 2; the newer turn wins.
	if got := windowOf(ws, at(10, 4)); got != 2 {
		t.Errorf("10:04 -> turn %d, want 2", got)
	}
	// Turn 1 ends at 10:05 plus the 2 s grace; 10:06 is past it.
	if got := windowOf(ws, at(10, 6)); got != 2 {
		t.Errorf("10:06 -> turn %d, want 2", got)
	}
	if got := windowOf(ws, at(10, 30)); got != 0 {
		t.Errorf("10:30 -> turn %d, want 0 (between turns)", got)
	}
	if got := windowOf(ws, at(11, 45)); got != 0 {
		t.Errorf("after now -> turn %d, want 0", got)
	}
	if got := windowOf(ws, at(11, 15)); got != 3 {
		t.Errorf("11:15 -> turn %d, want 3 (open turn)", got)
	}
}

func browseWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeTemp(t *testing.T, dir, body string) string {
	t.Helper()
	f, err := os.CreateTemp(dir, "tmp-*")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(body); err != nil {
		t.Fatal(err)
	}
	return f.Name()
}
