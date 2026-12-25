package server

// The stored tool folders of imported agents (D-165). A tool is copied once, under its own hash, to
// <stateDir>/agent-tools/<sha256>/: files 0400 and folders 0500, so nothing in it can be changed by a
// process that runs as the gateway user without first changing the mode. Its start check is in the
// upstream package (verifyTool), so a changed tool does not start.

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"acpcode/gateway/internal/agentfiles"
)

// agentProgramDirs are the only folders the gateway looks in for node and python3. Never a project,
// never the PATH of a request.
var agentProgramDirs = []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin"}

// agentProgram returns the absolute program for a tool command: the config's own path when it names
// one, else the first executable file in the fixed folders. It is refused inside a project root.
func (s *Server) agentProgram(cmd string) (string, error) {
	var candidates []string
	if s.cfg.Builder != nil {
		switch {
		case cmd == "node" && s.cfg.Builder.Node != "":
			candidates = []string{s.cfg.Builder.Node}
		case cmd == "python3" && s.cfg.Builder.Python != "":
			candidates = []string{s.cfg.Builder.Python}
		}
	}
	if candidates == nil {
		for _, d := range agentProgramDirs {
			candidates = append(candidates, filepath.Join(d, cmd))
		}
	}
	for _, c := range candidates {
		real, err := realpath(c)
		if err != nil {
			continue
		}
		fi, err := os.Stat(real)
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
			continue
		}
		if isInsideRoots(real, s.roots) {
			continue
		}
		return real, nil
	}
	return "", errors.New("no program")
}

// agentToolsDir is <stateDir>/agent-tools.
func agentToolsDir(stateDir string) string { return filepath.Join(stateDir, "agent-tools") }

// installToolFolder stores the tool's files under <hash>. An existing folder of that name is checked
// and kept. A new one is written to a temporary name, flushed, and renamed, so a crash leaves either
// no folder or a whole one.
func installToolFolder(stateDir, hash string, files []agentfiles.File) (string, error) {
	base := agentToolsDir(stateDir)
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", err
	}
	dest := filepath.Join(base, hash)
	if _, err := os.Lstat(dest); err == nil {
		if err := agentfiles.VerifyTree(dest, hash); err != nil {
			return "", errors.New("a stored tool folder does not match its name")
		}
		return dest, nil
	}
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", err
	}
	tmp := filepath.Join(base, ".tmp-"+hex.EncodeToString(rnd[:]))
	if err := os.Mkdir(tmp, 0o700); err != nil {
		return "", err
	}
	ok := false
	defer func() {
		if !ok {
			removeToolFolder(stateDir, tmp)
		}
	}()
	dirs := map[string]bool{}
	sorted := append([]agentfiles.File{}, files...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	for _, f := range sorted {
		if err := safeWrite(tmp, f.Path, f.Data, dirs); err != nil {
			return "", err
		}
	}
	// Folders last, deepest first, so each becomes read-only after its children are written.
	var list []string
	for d := range dirs {
		list = append(list, d)
	}
	list = append(list, ".")
	sort.Slice(list, func(i, j int) bool { return len(list[i]) > len(list[j]) })
	for _, d := range list {
		if err := os.Chmod(filepath.Join(tmp, d), 0o500); err != nil {
			return "", err
		}
	}
	if err := syncDir(tmp); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dest); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return dest, agentfiles.VerifyTree(dest, hash)
		}
		return "", err
	}
	ok = true
	return dest, syncDir(base)
}

// safeWrite writes one file under root, creating its folders (0700) and recording them. Each name is
// checked to hold no link or leave the folder.
func safeWrite(root, rel string, data []byte, dirs map[string]bool) error {
	if rel == "" || strings.Contains(rel, "..") || filepath.IsAbs(rel) {
		return errors.New("a tool file name is not valid")
	}
	parts := strings.Split(rel, "/")
	cur := ""
	for _, p := range parts[:len(parts)-1] {
		cur = filepath.Join(cur, p)
		if !dirs[cur] {
			if err := os.Mkdir(filepath.Join(root, cur), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
			dirs[cur] = true
		}
	}
	path := filepath.Join(root, rel)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	serr := f.Sync()
	cerr := f.Close()
	if werr != nil || serr != nil || cerr != nil {
		return errors.New("a tool file cannot be written")
	}
	return os.Chmod(path, 0o400)
}

// removeToolFolder removes a stored tool folder. It is refused for any path that is not a direct
// child of <stateDir>/agent-tools, so nothing else can be removed through it.
func removeToolFolder(stateDir, dir string) error {
	if filepath.Dir(dir) != agentToolsDir(stateDir) {
		return errors.New("not a tool folder")
	}
	_ = filepath.Walk(dir, func(p string, _ os.FileInfo, _ error) error { return os.Chmod(p, 0o700) })
	return os.RemoveAll(dir)
}
