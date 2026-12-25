// Package agentfiles reads an agent folder once, checks it, and hashes it (D-165, FR-98). It is pure
// with respect to the gateway: it reads one folder through os.Root, follows no link, takes regular
// files only, and holds the bytes in memory. Everything the gateway does next (the hash check, the
// validation, the storing) uses those bytes, because the agent can change the folder at any time.
package agentfiles

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

// Limits of one agent folder, checked while it is read.
const (
	MaxFiles      = 200
	MaxTotalBytes = 1 << 20
	MaxFileBytes  = 64 << 10
	MaxNameBytes  = 100
	// MaxEntries bounds the files and folders looked at, so a folder an agent filled cannot hold the
	// gateway in a walk (the file limit alone counts no folders).
	MaxEntries = 1000
)

// Problem is one reason the folder cannot be used. Path is relative to the folder and holds no
// content. Text is a plain sentence for the owner.
type Problem struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	Text   string `json:"text"`
}

// File is one file of the folder, as read.
type File struct {
	Path   string // slash-separated, relative to the folder
	Data   []byte
	Binary bool // not valid UTF-8
}

// Folder is the whole folder as read: every file that passed, the problems found, and the hash of the
// files that passed. Problems may be non-empty while Files holds the rest, so a check can list them all.
type Folder struct {
	Files    []File
	Problems []Problem
	Hash     string
}

var nameRE = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// reserved names that are never read from an agent folder's tree.
var refusedNames = map[string]string{
	".git":         "git",
	"node_modules": "node_modules",
	"__pycache__":  "compiled",
}

// compiledSuffixes are programs a runtime loads in place of the source beside them, so the source
// the owner reads would not be what runs.
var compiledSuffixes = []string{".pyc", ".pyo", ".pyd", ".so", ".dylib", ".node"}

// ReadFolder reads the folder at dir (absolute) once. An error is returned only when the folder itself
// cannot be read; every structural fault is a Problem.
func ReadFolder(dir string) (Folder, error) {
	fi, err := os.Lstat(dir)
	if err != nil {
		return Folder{}, errors.New("the agent folder cannot be read")
	}
	if fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
		return Folder{}, errors.New("the agent folder is not a folder")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Folder{}, errors.New("the agent folder cannot be opened")
	}
	defer root.Close()
	return ReadRoot(root), nil
}

// ReadRoot reads an already opened folder once. A caller that opened it inside another os.Root
// cannot be led outside that root by a folder swapped for a link.
func ReadRoot(root *os.Root) Folder {
	r := &reader{root: root, seen: map[string]string{}}
	r.walk("")
	sort.Slice(r.files, func(i, j int) bool { return r.files[i].Path < r.files[j].Path })
	f := Folder{Files: r.files, Problems: r.problems}
	f.Hash = HashFiles(f.Files)
	return f
}

type reader struct {
	root     *os.Root
	files    []File
	problems []Problem
	seen     map[string]string // lower-cased path to its real spelling
	count    int
	total    int
	entries  int // files and folders looked at
}

func (r *reader) problem(path, reason, text string) {
	r.problems = append(r.problems, Problem{Path: path, Reason: reason, Text: text})
}

// walk reads the folder rel (relative to the root; "" is the root itself). Entries are read in name
// order, so the problems come out in a stable order.
func (r *reader) walk(rel string) {
	dir := r.root
	if rel != "" {
		sub, err := r.root.OpenRoot(rel)
		if err != nil {
			r.problem(rel, "folder", "a folder cannot be read")
			return
		}
		defer sub.Close()
		dir = sub
	}
	d, err := dir.Open(".")
	if err != nil {
		r.problem(rel, "folder", "a folder cannot be read")
		return
	}
	entries, err := d.ReadDir(MaxEntries + 1)
	d.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		r.problem(rel, "folder", "a folder cannot be read")
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		name := e.Name()
		path := name
		if rel != "" {
			path = rel + "/" + name
		}
		r.entries++
		if r.entries > MaxEntries {
			if r.entries == MaxEntries+1 {
				r.problem(path, "too_many_files", fmt.Sprintf("at most %d files and folders are allowed", MaxEntries))
			}
			return
		}
		r.entry(dir, path, name)
	}
}

func (r *reader) entry(dir *os.Root, path, name string) {
	if strings.HasPrefix(name, ".") {
		r.problem(path, "hidden", "a hidden file or folder is not allowed: "+path)
		return
	}
	if what, ok := refusedNames[name]; ok {
		r.problem(path, what, "the folder "+name+" is not allowed")
		return
	}
	if !nameRE.MatchString(name) || len(name) > MaxNameBytes {
		r.problem(path, "name", "a name may hold only letters, digits, dot, hyphen and underscore, at most 100 bytes: "+path)
		return
	}
	lower := strings.ToLower(path)
	for _, suffix := range compiledSuffixes {
		if strings.HasSuffix(strings.ToLower(name), suffix) {
			r.problem(path, "compiled", "a compiled file is not allowed, only source: "+path)
			return
		}
	}
	if other, ok := r.seen[lower]; ok {
		r.problem(path, "duplicate_name", "two names differ only in case: "+other+" and "+path)
		return
	}
	r.seen[lower] = path
	fi, err := dir.Lstat(name)
	if err != nil {
		r.problem(path, "read", "a file cannot be read: "+path)
		return
	}
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		r.problem(path, "link", "a link is not allowed: "+path)
	case fi.IsDir():
		r.walk(path)
	case fi.Mode().IsRegular():
		r.file(dir, path, name, fi.Size())
	default:
		r.problem(path, "not_regular", "only regular files are allowed: "+path)
	}
}

func (r *reader) file(dir *os.Root, path, name string, size int64) {
	r.count++
	if r.count > MaxFiles {
		if r.count == MaxFiles+1 {
			r.problem(path, "too_many_files", fmt.Sprintf("at most %d files are allowed", MaxFiles))
		}
		return
	}
	if size > MaxFileBytes {
		r.problem(path, "too_large", fmt.Sprintf("a file may be at most %d KiB: %s", MaxFileBytes>>10, path))
		return
	}
	// O_NONBLOCK so a named pipe put in place of a file cannot hang the read. The type is checked
	// again after the open, and the size is taken from the open file.
	f, err := dir.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		r.problem(path, "read", "a file cannot be read: "+path)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		r.problem(path, "not_regular", "only regular files are allowed: "+path)
		return
	}
	if st.Size() > MaxFileBytes {
		r.problem(path, "too_large", fmt.Sprintf("a file may be at most %d KiB: %s", MaxFileBytes>>10, path))
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil || len(data) > MaxFileBytes {
		r.problem(path, "too_large", fmt.Sprintf("a file may be at most %d KiB: %s", MaxFileBytes>>10, path))
		return
	}
	r.total += len(data)
	if r.total > MaxTotalBytes {
		r.problem(path, "too_large", "the folder may be at most 1 MiB in all")
		return
	}
	file := File{Path: path, Data: data, Binary: !utf8.Valid(data)}
	if !file.Binary {
		if line, text := hiddenCharacter(data); text != "" {
			r.problem(path, "hidden_character", fmt.Sprintf("%s has a character that can hide text (%s) on line %d", path, text, line))
		}
	}
	r.files = append(r.files, file)
}

// hiddenCharacter finds the first control, bidirectional or zero-width character in text (other than
// a line break or a tab). It returns the line number and a short name for the character.
func hiddenCharacter(data []byte) (int, string) {
	line := 1
	for _, r := range string(data) {
		switch {
		case r == '\n':
			line++
		case r == '\t' || r == '\r':
		case unicode.IsControl(r):
			return line, "control"
		case isBidi(r):
			return line, "bidirectional"
		case isZeroWidth(r):
			return line, "zero-width"
		}
	}
	return 0, ""
}

func isBidi(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x200E || r == 0x200F || r == 0x061C
}

func isZeroWidth(r rune) bool {
	return (r >= 0x200B && r <= 0x200D) || r == 0x2060 || r == 0xFEFF || r == 0x00AD
}

// HashFiles is the SHA-256 of every path and byte, in the order given (ReadFolder sorts them). Each
// part is preceded by its length, so no two folders hash alike by moving a boundary.
func HashFiles(files []File) string {
	h := sha256.New()
	h.Write([]byte("acpcode-agent-folder-v1\n"))
	var n [8]byte
	for _, f := range files {
		binary.BigEndian.PutUint64(n[:], uint64(len(f.Path)))
		h.Write(n[:])
		h.Write([]byte(f.Path))
		binary.BigEndian.PutUint64(n[:], uint64(len(f.Data)))
		h.Write(n[:])
		h.Write(f.Data)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// File returns the file with the given path, if the folder holds it.
func (f Folder) File(path string) (File, bool) {
	for _, x := range f.Files {
		if x.Path == path {
			return x, true
		}
	}
	return File{}, false
}

// ErrMode is returned by VerifyTree when a stored folder is not read-only.
var ErrMode = errors.New("a stored folder is writable or has a link")

// VerifyTree reads a stored tool folder again and checks that it is exactly the content its name holds:
// no link, every folder 0500 and every file 0400 (no write bit), and the hash equal to want. It returns
// a plain error that never holds a path's content.
func VerifyTree(dir, want string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ErrMode
	}
	root.Close()
	if err := checkModes(dir, ""); err != nil {
		return err
	}
	f, err := ReadFolder(dir)
	if err != nil {
		return err
	}
	if len(f.Problems) > 0 {
		return ErrMode
	}
	if f.Hash != want {
		return errors.New("the stored folder changed")
	}
	return nil
}

func checkModes(dir, rel string) error {
	full := dir
	if rel != "" {
		full = dir + string(os.PathSeparator) + rel
	}
	fi, err := os.Lstat(full)
	if err != nil {
		return ErrMode
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		return ErrMode
	}
	if fi.IsDir() {
		if fi.Mode().Perm()&0o222 != 0 {
			return ErrMode
		}
		d, err := os.Open(full)
		if err != nil {
			return ErrMode
		}
		names, err := d.Readdirnames(-1)
		d.Close()
		if err != nil {
			return ErrMode
		}
		for _, n := range names {
			child := n
			if rel != "" {
				child = rel + string(os.PathSeparator) + n
			}
			if err := checkModes(dir, child); err != nil {
				return err
			}
		}
		return nil
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o222 != 0 {
		return ErrMode
	}
	return nil
}
