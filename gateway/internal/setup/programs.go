package setup

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"acpcode/gateway/internal/config"
)

var versionPattern = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// resolved follows links in the longest existing part of path, so /var and /private/var compare
// equal on a Mac.
func resolved(path string) string {
	path = filepath.Clean(path)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

// executable reports whether path names an executable regular file.
func executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// installHint says how to get each program. Setup prints it when the program is not on PATH.
var installHint = map[string]string{
	"srt":              "install the sandbox with: npm install -g @anthropic-ai/sandbox-runtime",
	"bob":              "install IBM Bob Shell with: npm install -g @ibm/bob@2.0.9",
	"claude-agent-acp": "install the Claude Code adapter with: npm install -g @agentclientprotocol/claude-agent-acp",
	"claude":           "install Claude Code with: npm install -g @anthropic-ai/claude-code",
	"omp":              "install oh-my-pi version 19 with: npm install -g @oh-my-pi/pi-coding-agent@19",
	"podman":           "install Podman, or on a Mac Apple's container tool (github.com/apple/container)",
}

// findProgram returns the full path of the program PATH finds.
func findProgram(env Env, name string) (string, error) {
	found, err := env.LookPath(name)
	if err != nil {
		return "", refuse("cannot find %s on PATH: %s", name, installHint[name])
	}
	abs, err := filepath.Abs(found)
	if err != nil {
		return "", refuse("cannot find %s on PATH", name)
	}
	return abs, nil
}

// folderHolds reports whether path is dir or lies inside it, comparing the files themselves as the
// gateway does (server.folderHolds): a Mac's file system ignores case. A copy, so the setup does not
// depend on the server package.
func folderHolds(dir, path string) bool {
	if config.Within(path, dir) {
		return true
	}
	want, err := os.Stat(dir)
	if err != nil {
		return false
	}
	for {
		if got, err := os.Stat(path); err == nil && os.SameFile(want, got) {
			return true
		}
		up := filepath.Dir(path)
		if up == path {
			return false
		}
		path = up
	}
}

// overlaps reports whether one folder is, or lies inside, the other.
func overlaps(a, b string) bool { return folderHolds(a, b) || folderHolds(b, a) }

// interpreterOf reads the #! line of a script and returns the program it names: `#!/usr/bin/env
// node` names node, which is looked up on PATH. "" when the file is not a script or names nothing.
func interpreterOf(env Env, script string) (string, string) {
	f, err := os.Open(script)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && line == "" {
		return "", ""
	}
	if !strings.HasPrefix(line, "#!") {
		return "", ""
	}
	fields := strings.Fields(strings.TrimPrefix(line, "#!"))
	if len(fields) == 0 {
		return "", ""
	}
	if filepath.Base(fields[0]) == "env" {
		if len(fields) < 2 {
			return "", ""
		}
		name := fields[1]
		if found, err := env.LookPath(name); err == nil {
			if abs, err := filepath.Abs(found); err == nil {
				return abs, name
			}
		}
		return "", name
	}
	if filepath.IsAbs(fields[0]) {
		return fields[0], filepath.Base(fields[0])
	}
	return "", ""
}

// outerNodeModules is the outermost node_modules folder on the real path, or "".
func outerNodeModules(real string) string {
	out := ""
	for d := filepath.Dir(real); ; d = filepath.Dir(d) {
		if filepath.Base(d) == "node_modules" {
			out = d
		}
		if d == filepath.Dir(d) {
			break
		}
	}
	return out
}

// guard holds the places the workspace may never read through allowRead: the home folder and what
// lies above it, the project roots and the state folder (step 5). All are resolved.
type guard struct {
	home  string
	roots []string
	state string
}

// refused returns the reason a folder may not be added to allowRead, or "".
func (g guard) refused(path string) string {
	p := resolved(path)
	switch {
	case folderHolds(p, g.home):
		return "the home folder, or a folder above it"
	}
	if name := g.private(p); name != "" {
		return "your " + name + " folder, or inside or above it"
	}
	for _, root := range g.roots {
		if overlaps(p, root) {
			return "a project root, or a folder that holds one"
		}
	}
	if g.state != "" && overlaps(p, g.state) {
		return "the state folder, or a folder that holds it"
	}
	return ""
}

// private names the personal folder of the home that a path would open, or "". Keys and logins are
// refused with everything in them. The others are refused as a whole: a program's own folder inside one
// is fine.
func (g guard) private(p string) string {
	for _, name := range []string{".ssh", ".gnupg", ".aws", ".kube", ".docker"} {
		if overlaps(p, filepath.Join(g.home, name)) {
			return name
		}
	}
	for _, name := range []string{"Documents", "Desktop", "Downloads", "Library", "Pictures", "Movies", "Music", ".config", ".local", ".local/share"} {
		if folderHolds(p, filepath.Join(g.home, name)) {
			return name
		}
	}
	return ""
}

// personalFiles names something in a folder that is not a program's: a repository or an environment
// file. "" when there is none.
func personalFiles(dir string) string {
	mine := func(n string) bool { return n == ".git" || n == ".env" || strings.HasPrefix(n, ".env.") }
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if mine(e.Name()) {
			return e.Name()
		}
	}
	// One level down too: ~/Developer with a node_modules of its own holds every project beside it.
	for _, e := range entries {
		if !e.IsDir() || e.Name() == "node_modules" {
			continue
		}
		inner, err := os.ReadDir(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		for _, f := range inner {
			if mine(f.Name()) {
				return filepath.Join(e.Name(), f.Name())
			}
		}
	}
	return ""
}

// shimOf says why a program in the home cannot be followed to its real files, or "". A version
// manager's shim, or a shell script that starts something else, runs outside the sandbox, where setup
// checks it, and fails inside it, because the program it leads to lies in a folder nobody named.
func shimOf(env Env, path string, home string) string {
	real := resolved(path)
	if !folderHolds(home, real) {
		return ""
	}
	for _, dir := range strings.Split(filepath.Dir(path), string(filepath.Separator)) {
		if dir == "shims" || dir == ".volta" {
			return "a version manager's shim"
		}
	}
	if _, name := interpreterOf(env, real); slices.Contains([]string{"sh", "bash", "zsh", "dash"}, name) {
		return "a shell script that starts another program"
	}
	return ""
}

// allowReadFor works out the folders the sandbox must be let read for the programs the workspace
// runs (step 5). A program inside the home folder needs its own folder and the folder that holds the
// outermost node_modules of its real path (or the folder of the real file when there is none): bun
// lists that folder to find its modules, and omp does not start without it (RESULTS 2026-12-25). A
// program outside the home needs nothing.
func allowReadFor(programs []string, g guard) ([]string, error) {
	var out []string
	add := func(p string) {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	for _, p := range programs {
		real := resolved(p)
		if !(config.Within(real, g.home) || config.Within(p, g.home)) {
			continue
		}
		add(filepath.Dir(p))
		if nm := outerNodeModules(real); nm != "" {
			add(filepath.Dir(nm))
		} else {
			add(filepath.Dir(real))
		}
	}
	// A folder setup worked out must not hold the person's own files, and must not be one the sandbox
	// may never read. There is no way to accept either: omp goes in a folder of its own.
	name := ""
	if len(programs) > 0 {
		name = filepath.Base(programs[0])
	}
	for _, p := range out {
		if why := g.refused(p); why != "" {
			return nil, refuse("%s needs the sandbox to read all of %s, which is %s. Install %s in a folder of its own, then run setup again", name, p, why, name)
		}
		if n := personalFiles(p); n != "" {
			return nil, refuse("%s needs the sandbox to read all of %s, which holds %s. Install %s in a folder of its own, then run setup again", name, p, n, name)
		}
	}
	slices.Sort(out)
	// A folder inside another one on the list adds nothing.
	return slices.DeleteFunc(slices.Clone(out), func(p string) bool {
		return slices.ContainsFunc(out, func(q string) bool { return q != p && config.Within(p, q) })
	}), nil
}

// programsFor lists the files a program runs from: itself, and the interpreter its #! line names.
func programsFor(env Env, program string) []string {
	if interp, _ := interpreterOf(env, resolved(program)); interp != "" {
		return []string{program, interp}
	}
	return []string{program}
}

// ompVersion asks omp for its version. The gateway starts only omp 19.x (D-146, checkOmpVersion), so
// anything else is refused here, before the config changes.
func ompVersion(env Env, path string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := env.Version(ctx, path)
	if err != nil {
		if interp, name := interpreterOf(env, resolved(path)); interp == "" && name != "" {
			return "", refuse("%s does not run: it needs %s, which is not on PATH. Put %s on PATH and run setup again", path, name, name)
		}
		return "", refuse("%s did not answer --version. Check that it runs, then run setup again", path)
	}
	m := versionPattern.FindStringSubmatch(string(out))
	if m == nil {
		return "", refuse("%s gave no version. Install omp 19, then run setup again", path)
	}
	if m[1] != "19" {
		return "", refuse("omp is version %s, and the workspace runs only version 19. Install @oh-my-pi/pi-coding-agent version 19, then run setup again", m[0])
	}
	return m[0], nil
}
