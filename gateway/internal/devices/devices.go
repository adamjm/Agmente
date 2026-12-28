// Package devices keeps the paired phones (version 2 config, simplify-build-plan 2.2). Each device
// is one token: the file holds only its SHA-256 hash, never the token itself (NFR-14).
//
// The file is <stateDir>/devices.json. A missing file means no devices, so nobody can connect
// until a phone is paired. A file that exists must be a plain file, owned by the gateway's user,
// with no group or other access, and must parse. Anything else is an error, and the gateway stops
// at start (K1): an empty, damaged or badly owned file must never let anyone in.
package devices

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

// FileName is the device list in the state folder.
const FileName = "devices.json"

// lockName serializes writers. Readers do not take it: writes replace the file by rename.
const lockName = "devices.lock"

// Version is the only file version this build reads and writes.
const Version = 1

// Device is one paired phone. SHA256 is the hash of its token, lowercase hex.
type Device struct {
	ID       string `json:"id"`
	Identity string `json:"identity"`
	SHA256   string `json:"sha256"`
	Scope    string `json:"scope,omitempty"`
	Name     string `json:"name,omitempty"`
	Created  string `json:"created,omitempty"`
}

type file struct {
	Version int      `json:"version"`
	Devices []Device `json:"devices"`
}

var (
	idPattern   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Path is the device list's path under a state folder.
func Path(stateDir string) string { return filepath.Join(stateDir, FileName) }

// Read returns the devices in the state folder. A missing file is an empty list. A file that is
// not a plain file, has group or other access, is not owned by this user, is empty, or does not
// parse, is an error: the caller must stop rather than guess.
func Read(stateDir string) ([]Device, error) {
	path := Path(stateDir)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", FileName, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a plain file, not a link or a folder", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s must not be readable or writable by group or others (chmod 600)", path)
	}
	if owner, ok := ownerUID(info); ok && owner != os.Geteuid() {
		return nil, fmt.Errorf("%s must belong to the user that runs the gateway", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", path, err)
	}
	devs, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return devs, nil
}

// ownerUID is the owning user of a file, when the platform reports one.
func ownerUID(info fs.FileInfo) (int, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}

// Parse reads a device list. Unknown keys, a wrong version, a bad id, identity or hash, and a
// duplicate id or hash are all errors. An empty file is an error too.
func Parse(data []byte) ([]Device, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("the file is empty; a damaged device list stops the gateway")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f file
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("not a device list: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("trailing data after the device list")
	}
	if f.Version != Version {
		return nil, fmt.Errorf("version must be %d", Version)
	}
	seenID := map[string]bool{}
	seenHash := map[string]bool{}
	for i, d := range f.Devices {
		if !idPattern.MatchString(d.ID) {
			return nil, fmt.Errorf("devices[%d].id must match %s", i, idPattern.String())
		}
		if !idPattern.MatchString(d.Identity) {
			return nil, fmt.Errorf("devices[%d].identity must match %s", i, idPattern.String())
		}
		if !hashPattern.MatchString(d.SHA256) {
			return nil, fmt.Errorf("devices[%d].sha256 must be 64 lowercase hex characters", i)
		}
		if seenID[d.ID] {
			return nil, fmt.Errorf("devices[%d].id \"%s\" is a duplicate", i, d.ID)
		}
		if seenHash[d.SHA256] {
			return nil, fmt.Errorf("devices[%d] has the same token hash as an earlier device", i)
		}
		seenID[d.ID] = true
		seenHash[d.SHA256] = true
	}
	return f.Devices, nil
}

// Encode is the file text for a device list.
func Encode(devs []Device) ([]byte, error) {
	if devs == nil {
		devs = []Device{}
	}
	data, err := json.MarshalIndent(file{Version: Version, Devices: devs}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// Write replaces the device list atomically, owner-only. The folder must exist.
func Write(stateDir string, devs []Device) error {
	data, err := Encode(devs)
	if err != nil {
		return err
	}
	path := Path(stateDir)
	suffix, err := randomSuffix()
	if err != nil {
		return err
	}
	tmp := path + "." + suffix + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Add stores a new device. It refuses an id or a token hash that is already there.
func Add(stateDir string, d Device) error {
	return withLock(stateDir, func() error {
		devs, err := Read(stateDir)
		if err != nil {
			return err
		}
		for _, have := range devs {
			if have.ID == d.ID {
				return fmt.Errorf("a device with id %q is already paired", d.ID)
			}
			if have.SHA256 == d.SHA256 {
				return errors.New("this token is already in use by another device")
			}
		}
		next := append(devs, d)
		data, err := Encode(next)
		if err != nil {
			return err
		}
		if _, err := Parse(data); err != nil {
			return err // a bad entry would stop the next start
		}
		return Write(stateDir, next)
	})
}

// Remove deletes the device with this id. It reports whether one was removed.
func Remove(stateDir, id string) (bool, error) {
	removed := false
	err := withLock(stateDir, func() error {
		devs, err := Read(stateDir)
		if err != nil {
			return err
		}
		kept := slices.DeleteFunc(slices.Clone(devs), func(d Device) bool { return d.ID == id })
		if len(kept) == len(devs) {
			return nil
		}
		removed = true
		return Write(stateDir, kept)
	})
	return removed, err
}

// withLock runs fn while holding an exclusive lock on the folder's lock file.
func withLock(stateDir string, fn func() error) error {
	lock, err := os.OpenFile(filepath.Join(stateDir, lockName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	return fn()
}

func randomSuffix() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return strings.ToLower(hex.EncodeToString(b)), nil
}
