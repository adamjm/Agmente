package config

// programs.json (simplify-build-plan 2.2): the full path of each program the known agents run, and
// what the sandbox must open for it. `setup` finds the programs once and writes this file, so a
// changed PATH cannot pick another program at a later start. The file is read, never searched for.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// ProgramsFile is the name of the programs file in the state folder.
const ProgramsFile = "programs.json"

// programNames are the programs a known agent may use. srt runs the sandbox of every srt agent;
// container or podman runs a container agent, and says which of the two this machine uses.
var programNames = []string{"srt", "bob", "claude-agent-acp", "claude", "omp", "container", "podman"}

// Program is one stored program: its full path, and the paths the sandbox must read for it.
type Program struct {
	Path string   `json:"path"`
	Read []string `json:"read,omitempty"`
}

type programsFile struct {
	Version  int                `json:"version"`
	Programs map[string]Program `json:"programs"`
}

// ReadPrograms reads <stateDir>/programs.json. A missing file is an error that says to run setup:
// no known agent can start without its program. The file must be a plain file owned by this user
// with no group or other access. A stored path inside a project root or the state folder is refused,
// because the agent could then write the program it runs.
func ReadPrograms(stateDir string, roots []string) (map[string]Program, error) {
	path := filepath.Join(stateDir, ProgramsFile)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s is missing: run acpcode-gateway setup first, it finds each program once", path)
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %s", path, errnoName(err))
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a plain file", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s must not be readable or writable by group or others", path)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return nil, fmt.Errorf("%s must belong to the user that runs the gateway", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %s", path, errnoName(err))
	}
	return parsePrograms(data, stateDir, roots)
}

// parsePrograms checks the file's content. Each problem names the program and the field.
func parsePrograms(data []byte, stateDir string, roots []string) (map[string]Program, error) {
	var f programsFile
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("%s is not a programs file: %v", ProgramsFile, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("%s has data after the programs object", ProgramsFile)
	}
	if f.Version != 1 {
		return nil, fmt.Errorf("%s: version must be 1", ProgramsFile)
	}
	var errs []string
	for name, p := range f.Programs {
		if !slices.Contains(programNames, name) {
			errs = append(errs, fmt.Sprintf("%s: programs.%s is not a known program", ProgramsFile, name))
			continue
		}
		if !filepath.IsAbs(p.Path) || filepath.Clean(p.Path) != p.Path {
			errs = append(errs, fmt.Sprintf("%s: programs.%s.path must be a clean absolute path", ProgramsFile, name))
		} else if agentWritable(p.Path, append([]string{stateDir}, roots...)) {
			errs = append(errs, fmt.Sprintf("%s: programs.%s.path must lie outside the project roots and the state folder (the agent could replace it)", ProgramsFile, name))
		}
		for i, r := range p.Read {
			if !filepath.IsAbs(r) || r == "/" || strings.ContainsAny(r, "*?[]") || filepath.Clean(r) != r {
				errs = append(errs, fmt.Sprintf("%s: programs.%s.read[%d] must be a clean absolute path other than \"/\", with no glob characters", ProgramsFile, name, i))
			}
		}
	}
	if len(errs) > 0 {
		return nil, &Error{errs}
	}
	return f.Programs, nil
}
