package prodsetup

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"acpcode/gateway/internal/jsonv"
)

// readConfig follows links to the file the gateway reads and returns its bytes and mode. The file
// written is always this real file, so a link to the config keeps working.
func readConfig(cfgPath string) (target string, data []byte, mode fs.FileMode, err error) {
	target, err = filepath.EvalSymlinks(cfgPath)
	if err != nil {
		return "", nil, 0, refuse("cannot read %s: %s", cfgPath, errnoText(err))
	}
	info, err := os.Stat(target)
	if err != nil {
		return "", nil, 0, refuse("cannot read %s: %s", cfgPath, errnoText(err))
	}
	if !info.Mode().IsRegular() {
		return "", nil, 0, refuse("%s is not a regular file", target)
	}
	data, err = os.ReadFile(target)
	if err != nil {
		return "", nil, 0, refuse("cannot read %s: %s", target, errnoText(err))
	}
	return target, data, info.Mode().Perm(), nil
}

func errnoText(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "no such file"
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	}
	return "cannot be read"
}

// backupPath is where the old config is kept before it is replaced.
func backupPath(target string, now time.Time) string {
	return target + ".backup-" + now.UTC().Format("20060102T150405Z")
}

// writeNew creates a file that must not exist yet, with mode 0600, and syncs it.
func writeNew(path string, data []byte, mode fs.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	return f.Close()
}

// replaceFile writes data over target through a temporary file in the same folder: fsync, mode
// kept, then rename. On any failure the temporary file is removed and target is untouched.
func replaceFile(target string, data []byte, mode fs.FileMode) error {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(target), "."+filepath.Base(target)+".tmp-"+hex.EncodeToString(b[:]))
	if err := writeNew(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// render writes a config value as indented JSON, keeping key order and number text. The compact
// form comes from jsonv, so the indent step only adds white space.
func render(v *jsonv.Value) ([]byte, error) {
	var buf bytes.Buffer
	if err := json.Indent(&buf, v.Marshal(), "", "  "); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}
