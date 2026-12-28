package devices

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const hashA = "1111111111111111111111111111111111111111111111111111111111111111"
const hashB = "2222222222222222222222222222222222222222222222222222222222222222"

func writeFile(t *testing.T, dir, body string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

// K1: a missing file means no devices; anything else that is damaged must stop the reader.
func TestMissingFileIsNoDevices(t *testing.T) {
	devs, err := Read(t.TempDir())
	if err != nil || len(devs) != 0 {
		t.Fatalf("missing file: devs=%v err=%v", devs, err)
	}
}

func TestDamagedFilesAreRefused(t *testing.T) {
	cases := map[string]string{
		"empty":          "",
		"whitespace":     "  \n",
		"not json":       "{",
		"wrong version":  `{"version":2,"devices":[]}`,
		"unknown key":    `{"version":1,"devices":[],"tokens":[]}`,
		"bad hash":       `{"version":1,"devices":[{"id":"a","identity":"owner","sha256":"XYZ"}]}`,
		"bad id":         `{"version":1,"devices":[{"id":"a b","identity":"owner","sha256":"` + hashA + `"}]}`,
		"duplicate id":   `{"version":1,"devices":[{"id":"a","identity":"owner","sha256":"` + hashA + `"},{"id":"a","identity":"owner","sha256":"` + hashB + `"}]}`,
		"duplicate hash": `{"version":1,"devices":[{"id":"a","identity":"owner","sha256":"` + hashA + `"},{"id":"b","identity":"owner","sha256":"` + hashA + `"}]}`,
		"trailing":       `{"version":1,"devices":[]} {}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, body, 0o600)
			devs, err := Read(dir)
			if err == nil {
				t.Fatalf("damaged file read as %v; it must stop the gateway", devs)
			}
			if strings.Contains(err.Error(), hashA) {
				t.Fatalf("error text shows a token hash: %v", err)
			}
		})
	}
}

func TestGroupOrOtherAccessIsRefused(t *testing.T) {
	for _, mode := range []os.FileMode{0o640, 0o604, 0o644} {
		dir := t.TempDir()
		writeFile(t, dir, `{"version":1,"devices":[]}`, mode)
		if _, err := Read(dir); err == nil {
			t.Fatalf("mode %o read; group or other access must be refused", mode)
		}
	}
}

func TestSymlinkIsRefused(t *testing.T) {
	dir := t.TempDir()
	real := writeFile(t, t.TempDir(), `{"version":1,"devices":[]}`, 0o600)
	if err := os.Symlink(real, Path(dir)); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(dir); err == nil {
		t.Fatal("a link to a device list was read")
	}
}

func TestAddRemoveRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if err := Add(dir, Device{ID: "phone-1", Identity: "owner", SHA256: hashA, Scope: "full"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o, want 600", info.Mode().Perm())
	}
	if err := Add(dir, Device{ID: "phone-1", Identity: "owner", SHA256: hashB}); err == nil {
		t.Fatal("a second device with the same id was added")
	}
	if err := Add(dir, Device{ID: "phone-2", Identity: "owner", SHA256: hashA}); err == nil {
		t.Fatal("a second device with the same token hash was added")
	}
	if err := Add(dir, Device{ID: "phone-2", Identity: "owner", SHA256: hashB}); err != nil {
		t.Fatal(err)
	}
	devs, err := Read(dir)
	if err != nil || len(devs) != 2 {
		t.Fatalf("after two adds: %v %v", devs, err)
	}
	removed, err := Remove(dir, "phone-1")
	if err != nil || !removed {
		t.Fatalf("remove: %v %v", removed, err)
	}
	removed, err = Remove(dir, "phone-1")
	if err != nil || removed {
		t.Fatalf("second remove should find nothing: %v %v", removed, err)
	}
	devs, _ = Read(dir)
	if len(devs) != 1 || devs[0].ID != "phone-2" {
		t.Fatalf("after remove: %v", devs)
	}
}

func TestRemoveLastDeviceLeavesValidFile(t *testing.T) {
	dir := t.TempDir()
	if err := Add(dir, Device{ID: "only", Identity: "owner", SHA256: hashA}); err != nil {
		t.Fatal(err)
	}
	if _, err := Remove(dir, "only"); err != nil {
		t.Fatal(err)
	}
	// An empty list is written as an empty array, which reads back as no devices.
	devs, err := Read(dir)
	if err != nil || len(devs) != 0 {
		t.Fatalf("after removing the last device: %v %v", devs, err)
	}
}
