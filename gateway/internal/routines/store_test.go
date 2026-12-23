package routines

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const goodID = "0123456789ab"

func newTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

func TestValidID(t *testing.T) {
	for _, id := range []string{goodID, "ffffffffffff"} {
		if !ValidID(id) {
			t.Errorf("valid id refused: %s", id)
		}
	}
	for _, id := range []string{"", "0123456789AB", "0123456789a", "0123456789abc", "../../etc/pa", "0123456789a/", "0123456789ag"} {
		if ValidID(id) {
			t.Errorf("bad id accepted: %q", id)
		}
	}
}

func TestNewIDIsValidAndDistinct(t *testing.T) {
	a, err := NewID()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewID()
	if !ValidID(a) || a == b {
		t.Fatalf("NewID bad: %q %q", a, b)
	}
}

func TestWriteReadVersionRoundTrip(t *testing.T) {
	s, dir := newTestStore(t)
	agent := []byte("agent text")
	skill := []byte("skill text")
	sum, err := s.WriteVersion(goodID, 1, agent, skill)
	if err != nil {
		t.Fatalf("WriteVersion: %v", err)
	}
	if sum != Digest(agent, skill) {
		t.Fatal("returned digest differs from Digest")
	}
	vdir := filepath.Join(dir, "routines", goodID, "v1")
	for name, mode := range map[string]os.FileMode{"agent.md": 0o600, "SKILL.md": 0o600} {
		fi, err := os.Stat(filepath.Join(vdir, name))
		if err != nil {
			t.Fatalf("%s missing: %v", name, err)
		}
		if fi.Mode().Perm() != mode {
			t.Errorf("%s mode %v, want %v", name, fi.Mode().Perm(), mode)
		}
	}
	for _, d := range []string{filepath.Join(dir, "routines", goodID), vdir} {
		fi, err := os.Stat(d)
		if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
			t.Errorf("folder %s not 0700: %v", d, err)
		}
	}
	// no temporary files left behind
	entries, _ := os.ReadDir(vdir)
	if len(entries) != 2 {
		t.Errorf("unexpected files in version folder: %d", len(entries))
	}
	gotA, gotS, err := s.ReadVersion(goodID, 1, sum)
	if err != nil {
		t.Fatalf("ReadVersion: %v", err)
	}
	if !bytes.Equal(gotA, agent) || !bytes.Equal(gotS, skill) {
		t.Fatal("read back different bytes")
	}
}

func TestWriteVersionNeverOverwrites(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.WriteVersion(goodID, 1, []byte("a"), []byte("s")); err != nil {
		t.Fatal(err)
	}
	_, err := s.WriteVersion(goodID, 1, []byte("changed"), []byte("changed"))
	if !errors.Is(err, ErrExists) {
		t.Fatalf("overwrite not refused: %v", err)
	}
	a, _, err := s.ReadVersion(goodID, 1, Digest([]byte("a"), []byte("s")))
	if err != nil || string(a) != "a" {
		t.Fatalf("original changed: %q %v", a, err)
	}
	if _, err := s.WriteVersion(goodID, 2, []byte("a2"), []byte("s2")); err != nil {
		t.Fatalf("next version refused: %v", err)
	}
}

func TestWriteVersionRefusals(t *testing.T) {
	s, _ := newTestStore(t)
	big := bytes.Repeat([]byte("x"), MaxFileBytes+1)
	cases := []struct {
		name string
		id   string
		v    int64
		a, k []byte
	}{
		{"bad id", "../../x", 1, []byte("a"), []byte("s")},
		{"upper id", "0123456789AB", 1, []byte("a"), []byte("s")},
		{"version zero", goodID, 0, []byte("a"), []byte("s")},
		{"agent too large", goodID, 1, big, []byte("s")},
		{"skill too large", goodID, 1, []byte("a"), big},
	}
	for _, c := range cases {
		if _, err := s.WriteVersion(c.id, c.v, c.a, c.k); err == nil {
			t.Errorf("%s: accepted", c.name)
		}
	}
	// the cap is inclusive
	ok := bytes.Repeat([]byte("x"), MaxFileBytes)
	if _, err := s.WriteVersion(goodID, 1, ok, ok); err != nil {
		t.Fatalf("64 KiB refused: %v", err)
	}
}

func TestWriteVersionRefusesSymlinkedRoutineFolder(t *testing.T) {
	s, dir := newTestStore(t)
	outside := t.TempDir()
	link := filepath.Join(dir, "routines", goodID)
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteVersion(goodID, 1, []byte("a"), []byte("s")); err == nil {
		t.Fatal("wrote through a symbolic link")
	}
	entries, _ := os.ReadDir(outside)
	if len(entries) != 0 {
		t.Fatalf("file written outside the store: %d", len(entries))
	}
}

func TestWriteVersionRefusesSymlinkedVersionFolder(t *testing.T) {
	s, dir := newTestStore(t)
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "routines", goodID), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "routines", goodID, "v1")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteVersion(goodID, 1, []byte("a"), []byte("s")); err == nil {
		t.Fatal("wrote into a linked version folder")
	}
	entries, _ := os.ReadDir(outside)
	if len(entries) != 0 {
		t.Fatalf("file written outside the store: %d", len(entries))
	}
}

func TestReadVersionVerifiesDigest(t *testing.T) {
	s, dir := newTestStore(t)
	sum, err := s.WriteVersion(goodID, 1, []byte("a"), []byte("s"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReadVersion(goodID, 1, strings.Repeat("0", 64)); !errors.Is(err, ErrDigest) {
		t.Fatalf("wrong digest accepted: %v", err)
	}
	// a file changed on disk no longer matches
	if err := os.WriteFile(filepath.Join(dir, "routines", goodID, "v1", "agent.md"), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReadVersion(goodID, 1, sum); !errors.Is(err, ErrDigest) {
		t.Fatalf("tampered file accepted: %v", err)
	}
	if _, _, err := s.ReadVersion(goodID, 9, sum); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing version: %v", err)
	}
	if _, _, err := s.ReadVersion("../x", 1, sum); err == nil {
		t.Fatal("bad id read")
	}
}

func TestReadVersionRefusesSymlinkedFile(t *testing.T) {
	s, dir := newTestStore(t)
	sum, _ := s.WriteVersion(goodID, 1, []byte("a"), []byte("s"))
	vdir := filepath.Join(dir, "routines", goodID, "v1")
	secret := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(secret, []byte("a"), 0o600)
	os.Remove(filepath.Join(vdir, "agent.md"))
	if err := os.Symlink(secret, filepath.Join(vdir, "agent.md")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReadVersion(goodID, 1, sum); err == nil {
		t.Fatal("followed a symbolic link")
	}
}

func TestDeleteRoutine(t *testing.T) {
	s, dir := newTestStore(t)
	s.WriteVersion(goodID, 1, []byte("a"), []byte("s"))
	s.WriteVersion(goodID, 2, []byte("a"), []byte("s"))
	if err := s.DeleteRoutine(goodID); err != nil {
		t.Fatalf("DeleteRoutine: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "routines", goodID)); !os.IsNotExist(err) {
		t.Fatalf("folder still there: %v", err)
	}
	if err := s.DeleteRoutine(goodID); err != nil {
		t.Fatalf("second delete should be a no-op: %v", err)
	}
	if err := s.DeleteRoutine("../.."); err == nil {
		t.Fatal("bad id deleted")
	}
}

func TestDeleteRoutineRefusesSymlink(t *testing.T) {
	s, dir := newTestStore(t)
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep")
	os.WriteFile(keep, []byte("x"), 0o600)
	os.Symlink(outside, filepath.Join(dir, "routines", goodID))
	if err := s.DeleteRoutine(goodID); err == nil {
		t.Fatal("deleted through a link")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("file outside was removed: %v", err)
	}
}

func TestNewStoreRefusesRelativeStateDir(t *testing.T) {
	if _, err := NewStore("relative/dir"); err == nil {
		t.Fatal("relative state dir accepted")
	}
}
