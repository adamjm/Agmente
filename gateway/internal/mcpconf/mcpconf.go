// Package mcpconf reads and writes a file with an atomic replace and symlink refusal (D-107). It
// runs no program and knows nothing of the gateway's types. The caller checks the path; this
// package refuses a symlink at the final component. The gateway's own MCP server list is kept
// through it (internal/mcpservers). Bob's own mcp.json is not read or written by the gateway.
package mcpconf

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// MaxBytes is the largest config file the gateway reads or writes (SPEC, D-085).
const MaxBytes = 256 * 1024

var (
	ErrTooLarge   = errors.New("file is larger than 256 KiB")
	ErrSymlink    = errors.New("path is a symbolic link")
	ErrNotRegular = errors.New("path is not a regular file")
)

// Read returns the bytes of the file at path. It opens the final component without following a
// link (O_NOFOLLOW), refuses anything that is not a regular file, and reads at most MaxBytes.
// A missing file gives an error that is os.ErrNotExist.
func Read(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) // O_NONBLOCK: a FIFO must not block the open
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, ErrSymlink
		}
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrNotRegular
	}
	if info.Size() > MaxBytes {
		return nil, ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBytes {
		return nil, ErrTooLarge
	}
	return data, nil
}

// Hooks for the write path, replaced by tests to make a step fail.
var (
	rename   = os.Rename
	syncFile = func(f *os.File) error { return f.Sync() }
)

// Write replaces the file at path with data, atomically: it writes a temp file in the same folder
// (created with O_EXCL, mode 0600), fsyncs it, and renames it over the target. Any missing parent
// folder is created with mode 0700. A symlink at path is refused, and nothing is left behind on
// an error.
func Write(path string, data []byte) error {
	if len(data) > MaxBytes {
		return ErrTooLarge
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return ErrSymlink
		}
		if !info.Mode().IsRegular() {
			return ErrNotRegular
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return err
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".%s.%s.tmp", filepath.Base(path), hex.EncodeToString(suffix)))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := syncFile(f); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := rename(tmp, path); err != nil {
		return err
	}
	done = true
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
