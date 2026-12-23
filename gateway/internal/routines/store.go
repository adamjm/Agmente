package routines

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
)

// Errors returned by the store. They name the condition, never a path or content.
var (
	ErrExists   = errors.New("version already exists")
	ErrNotFound = errors.New("version not found")
	ErrDigest   = errors.New("version digest does not match")
)

var idRE = regexp.MustCompile(`^[0-9a-f]{12}$`)

// ValidID reports whether id is a routine id: 12 lowercase hex digits. Nothing
// else reaches a path, so no id can hold a separator or a dot.
func ValidID(id string) bool { return idRE.MatchString(id) }

// NewID returns a new routine id from crypto/rand.
func NewID() (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("routine id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// Digest is the SHA-256 of a version's two files. Each part is preceded by its
// length, so the split between agent.md and SKILL.md cannot be moved.
func Digest(agent, skill []byte) string {
	h := sha256.New()
	for _, part := range [][]byte{agent, skill} {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(part)))
		h.Write(n[:])
		h.Write(part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Store keeps routine versions under <stateDir>/routines/<id>/v<n>/. Each
// version holds agent.md and SKILL.md. Files are 0600 and folders 0700. A
// version is never overwritten, and no step follows a symbolic link.
type Store struct {
	root *os.Root
	dir  string
}

// NewStore opens (and makes, if needed) the routines folder under stateDir.
// stateDir must be an absolute path.
func NewStore(stateDir string) (*Store, error) {
	if !filepath.IsAbs(stateDir) {
		return nil, errors.New("state folder must be an absolute path")
	}
	dir := filepath.Join(stateDir, "routines")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("routines folder: %w", err)
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("routines folder: %w", err)
	}
	if !fi.IsDir() {
		return nil, errors.New("routines folder is not a folder")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("routines folder: %w", err)
	}
	return &Store{root: root, dir: dir}, nil
}

// Close releases the folder handle.
func (s *Store) Close() error { return s.root.Close() }

// checkDir refuses a name that exists and is not a real folder (a file or a
// symbolic link). A missing name is fine.
func (s *Store) checkDir(name string) (bool, error) {
	fi, err := s.root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
		return false, fmt.Errorf("%s is not a folder", name)
	}
	return true, nil
}

// WriteVersion saves version n of a routine. It makes the routine's folder if
// needed and then the version's folder, which must not exist yet. The two
// files are written to temporary names, flushed, and renamed. If any step
// fails, the new version folder is removed, so a retry can use the same n.
func (s *Store) WriteVersion(id string, version int64, agent, skill []byte) (string, error) {
	if !ValidID(id) {
		return "", errors.New("routine id is not valid")
	}
	if version < 1 {
		return "", errors.New("version must be 1 or more")
	}
	if len(agent) > MaxFileBytes {
		return "", fmt.Errorf("agent.md is over %d bytes", MaxFileBytes)
	}
	if len(skill) > MaxFileBytes {
		return "", fmt.Errorf("SKILL.md is over %d bytes", MaxFileBytes)
	}
	if _, err := s.checkDir(id); err != nil {
		return "", err
	}
	if err := s.root.Mkdir(id, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("routine folder: %w", err)
	}
	if ok, err := s.checkDir(id); err != nil || !ok {
		return "", errors.New("routine folder is not a folder")
	}
	vname := id + "/v" + strconv.FormatInt(version, 10)
	if err := s.root.Mkdir(vname, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return "", ErrExists
		}
		return "", fmt.Errorf("version folder: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			_ = s.root.RemoveAll(vname)
		}
	}()
	if err := s.writeFile(vname+"/agent.md", agent); err != nil {
		return "", err
	}
	if err := s.writeFile(vname+"/SKILL.md", skill); err != nil {
		return "", err
	}
	ok = true
	return Digest(agent, skill), nil
}

// writeFile writes data to a new temporary name in the same folder, flushes
// it, and renames it over the final name, which does not exist yet.
func (s *Store) writeFile(name string, data []byte) error {
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmp := name + ".tmp-" + hex.EncodeToString(rnd[:])
	f, err := s.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(name), err)
	}
	cleanup := func() { _ = s.root.Remove(tmp) }
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		cleanup()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		cleanup()
		return fmt.Errorf("write %s: %w", filepath.Base(name), err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return err
	}
	if err := s.root.Rename(tmp, name); err != nil {
		cleanup()
		return fmt.Errorf("write %s: %w", filepath.Base(name), err)
	}
	return nil
}

// ReadVersion reads version n of a routine and checks that its digest is
// wantDigest (the value stored with the version). A file that is a link, is
// not a regular file, or is over MaxFileBytes is refused.
func (s *Store) ReadVersion(id string, version int64, wantDigest string) (agent, skill []byte, err error) {
	if !ValidID(id) || version < 1 {
		return nil, nil, errors.New("routine id or version is not valid")
	}
	if _, err := s.checkDir(id); err != nil {
		return nil, nil, err
	}
	vname := id + "/v" + strconv.FormatInt(version, 10)
	if ok, err := s.checkDir(vname); err != nil {
		return nil, nil, err
	} else if !ok {
		return nil, nil, ErrNotFound
	}
	if agent, err = s.readFile(vname + "/agent.md"); err != nil {
		return nil, nil, err
	}
	if skill, err = s.readFile(vname + "/SKILL.md"); err != nil {
		return nil, nil, err
	}
	if Digest(agent, skill) != wantDigest {
		return nil, nil, ErrDigest
	}
	return agent, skill, nil
}

func (s *Store) readFile(name string) ([]byte, error) {
	fi, err := s.root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", filepath.Base(name))
	}
	f, err := s.root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, io.LimitReader(f, MaxFileBytes+1)); err != nil {
		return nil, err
	}
	if buf.Len() > MaxFileBytes {
		return nil, fmt.Errorf("%s is over %d bytes", filepath.Base(name), MaxFileBytes)
	}
	return buf.Bytes(), nil
}

// DeleteRoutine removes a routine's folder and every version in it. A missing
// folder is not an error. A link at the routine's name is refused, and nothing
// is followed.
func (s *Store) DeleteRoutine(id string) error {
	if !ValidID(id) {
		return errors.New("routine id is not valid")
	}
	ok, err := s.checkDir(id)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	return s.root.RemoveAll(id)
}
