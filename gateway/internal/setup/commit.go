package setup

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"acpcode/gateway/internal/ompmodel"
)

// The steps of a write, in the order they happen. The config is last, so until its rename the old
// file is the one the gateway reads. Every step before it can be undone (simplify-build-plan 2.4).
const (
	stepBackup    = "backup"
	stepDevices   = "devices"
	stepPrograms  = "programs"
	stepModel     = "model"
	stepLogin     = "login"
	stepWorkspace = "workspace"
	stepConfig    = "config"
)

// plan is one change to write. Nil bytes mean "do not touch that file".
type plan struct {
	target    string      // the real path of the config file
	oldBytes  []byte      // the config as it was read; nil when there was no file
	mode      fs.FileMode // the mode the config keeps
	newConfig []byte      // the new config text
	stateDir  string      // the state folder the devices and programs files live in
	devices   []byte      // devices.json, or nil
	programs  []byte      // programs.json, or nil
	settings  *ompmodel.Settings
	loginPath string // the LaunchAgent file, or "" when none is written
	loginText []byte
	loginOld  []byte // a login item setup did not write, kept as a copy; nil when there is none
	logDir    string // the folder the LaunchAgent writes its logs to, made when a login item is set
	workspace string // the productivity folder to make, "" when there is none
	// seen is each file the plan was made from, as it was read; nil when it was not there.
	seen map[string][]byte
}

// see remembers what a file holds now.
func (p *plan) see(path string) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return refuse("cannot read %s: %s", path, errnoText(err))
	}
	if err == nil && data == nil {
		data = []byte{}
	}
	p.seen[path] = data
	return nil
}

// undoEntry is what a write changed: the file, what it held before, and whether it held anything.
type undoEntry struct {
	path    string
	prior   []byte
	existed bool
	mode    fs.FileMode
	dir     bool // a folder this run made
}

// undoLog is the record of one run. Undo puts every file back and removes what the run made.
type undoLog struct {
	entries []undoEntry
}

// makeDir creates a folder that may be missing, with any missing folder above it. Each folder this
// run made is recorded, so undo removes them all, deepest first.
func (u *undoLog) makeDir(path string, mode fs.FileMode) error {
	var missing []string
	for dir := filepath.Clean(path); ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(dir); err == nil {
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		missing = append(missing, dir)
		if filepath.Dir(dir) == dir {
			break
		}
	}
	for i := len(missing) - 1; i >= 0; i-- {
		if err := os.Mkdir(missing[i], mode); err != nil {
			return err
		}
		u.entries = append(u.entries, undoEntry{path: missing[i], dir: true})
	}
	return nil
}

// write replaces a file (or creates it) and records what it held.
func (u *undoLog) write(path string, data []byte, mode fs.FileMode) error {
	e := undoEntry{path: path}
	prior, err := os.ReadFile(path)
	switch {
	case err == nil:
		e.existed = true
		e.prior = prior
		if info, serr := os.Stat(path); serr == nil {
			e.mode = info.Mode().Perm()
		}
	case errors.Is(err, fs.ErrNotExist):
	default:
		return err
	}
	u.entries = append(u.entries, e)
	return replaceFile(path, data, mode)
}

// undo puts back what the run changed, newest first. It never stops early: each entry is tried.
func (u *undoLog) undo() {
	for i := len(u.entries) - 1; i >= 0; i-- {
		e := u.entries[i]
		switch {
		case e.dir:
			_ = os.Remove(e.path) // only an empty folder goes
		case e.existed:
			_ = replaceFile(e.path, e.prior, e.mode)
		default:
			_ = os.Remove(e.path)
		}
	}
}

// writeBackupFile keeps the old config as <file>.backup-<UTC>, with a number after the name when two
// runs share a second. A name that exists is never written over.
func writeBackupFile(target string, now time.Time, data []byte) (string, error) {
	base := backupPath(target, now)
	for i := 1; i <= 100; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		err := writeNew(name, data, 0o600)
		if err == nil {
			return name, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("no free backup name next to %s", target)
}

// commit writes the plan. fault, when set, is called before each step and may fail it: tests use
// it to stop a run at any write. Every failure undoes what the run did, and the error says which step.
func commit(p plan, now time.Time, fault func(step string) error) (backup string, err error) {
	u := &undoLog{}
	step := func(name string) error {
		if fault != nil {
			if ferr := fault(name); ferr != nil {
				return fmt.Errorf("%s: %w", name, ferr)
			}
		}
		return nil
	}
	fail := func(name string, err error) (string, error) {
		u.undo()
		return "", refuse("could not write (%s): %v. Nothing was changed; the old config is as it was", name, err)
	}
	// One writer at a time: the config's folder is locked from the last check to the last write, so
	// two setups cannot both write what they read before the other did.
	dir := filepath.Dir(p.target)
	if err := u.makeDir(dir, 0o700); err != nil {
		return fail(stepConfig, err)
	}
	lock, err := os.Open(dir)
	if err != nil {
		return fail(stepConfig, err)
	}
	defer lock.Close() // closing releases the lock
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return fail(stepConfig, err)
	}
	if err := unchanged(p.seen); err != nil {
		u.undo()
		return "", err
	}
	// A file that does not change needs no copy of itself.
	if p.oldBytes != nil && !bytes.Equal(p.oldBytes, p.newConfig) {
		if err := step(stepBackup); err != nil {
			return fail(stepBackup, err)
		}
		name, err := writeBackupFile(p.target, now, p.oldBytes)
		if err != nil {
			return fail(stepBackup, err)
		}
		backup = name
		u.entries = append(u.entries, undoEntry{path: backup})
	}
	if p.devices != nil {
		if err := step(stepDevices); err != nil {
			return fail(stepDevices, err)
		}
		if err := u.makeDir(p.stateDir, 0o700); err != nil {
			return fail(stepDevices, err)
		}
		if err := u.write(filepath.Join(p.stateDir, "devices.json"), p.devices, 0o600); err != nil {
			return fail(stepDevices, err)
		}
	}
	if p.programs != nil {
		if err := step(stepPrograms); err != nil {
			return fail(stepPrograms, err)
		}
		if err := u.makeDir(p.stateDir, 0o700); err != nil {
			return fail(stepPrograms, err)
		}
		if err := u.write(filepath.Join(p.stateDir, "programs.json"), p.programs, 0o600); err != nil {
			return fail(stepPrograms, err)
		}
	}
	if p.settings != nil {
		if err := step(stepModel); err != nil {
			return fail(stepModel, err)
		}
		if err := writeModel(u, p.stateDir, *p.settings); err != nil {
			return fail(stepModel, err)
		}
	}
	if p.workspace != "" {
		if err := step(stepWorkspace); err != nil {
			return fail(stepWorkspace, err)
		}
		if err := u.makeDir(p.workspace, 0o755); err != nil {
			return fail(stepWorkspace, err)
		}
	}
	if p.loginPath != "" {
		if err := step(stepLogin); err != nil {
			return fail(stepLogin, err)
		}
		if err := u.makeDir(p.logDir, 0o700); err != nil {
			return fail(stepLogin, err)
		}
		if err := u.makeDir(filepath.Dir(p.loginPath), 0o755); err != nil {
			return fail(stepLogin, err)
		}
		if p.loginOld != nil {
			copyName, err := writeBackupFile(p.loginPath, now, p.loginOld)
			if err != nil {
				return fail(stepLogin, err)
			}
			u.entries = append(u.entries, undoEntry{path: copyName})
		}
		if err := u.write(p.loginPath, p.loginText, 0o644); err != nil {
			return fail(stepLogin, err)
		}
	}
	if err := step(stepConfig); err != nil {
		return fail(stepConfig, err)
	}
	mode := p.mode
	if mode == 0 {
		mode = 0o600
	}
	if err := u.write(p.target, p.newConfig, mode); err != nil {
		return fail(stepConfig, err)
	}
	return backup, nil
}

// writeModel saves the assistant's model settings the way ompmodel does, through the undo log, so a
// failure later in the run puts the old settings back.
func writeModel(u *undoLog, stateDir string, s ompmodel.Settings) error {
	models, config, err := ompmodel.Render(s)
	if err != nil {
		return err
	}
	dir := ompmodel.Dir(stateDir)
	if err := u.makeDir(stateDir, 0o700); err != nil {
		return err
	}
	if err := u.makeDir(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	if err := u.makeDir(dir, 0o700); err != nil {
		return err
	}
	if err := u.write(filepath.Join(dir, ompmodel.ModelsFile), models, 0o600); err != nil {
		return err
	}
	return u.write(filepath.Join(dir, ompmodel.ConfigFile), config, 0o600)
}

// unchanged reports whether every file the plan was made from still holds what was read. A file
// that changed in between is not written over: the person runs setup again on the new one.
func unchanged(seen map[string][]byte) error {
	for path, read := range seen {
		now, err := os.ReadFile(path)
		if read == nil && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || read == nil || !bytes.Equal(now, read) {
			return refuse("%s changed while setup was running. Nothing was written; run setup again", path)
		}
	}
	return nil
}
