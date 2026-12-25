// Package upstream connects the gateway to its own MCP servers (D-139, D-147). It builds a client
// for one entry of the gateway's list (internal/mcpservers) and decides how a stdio server runs.
//
// Two ways for a stdio server, chosen by the entry's sandbox setting:
//   - "srt" (the default): the server runs under Anthropic sandbox-runtime. Its own home folder is
//     the only place it may write. It may read the system, and nothing of the project roots, the
//     state folder, the temp areas or the gateway user's home (except its own folder, its command,
//     the files its arguments name and the listed read paths). Its network is the entry's
//     allowedDomains only.
//   - "none" (owner's exception, D-147): no sandbox.
//
// In both, the gateway refuses to start a server whose command, "#!" line, arguments or environment
// values lead into a place an agent can write (a project root, the workspace, the state folder,
// srt's shared temp folders). Every symbolic link on the way counts, not only where it ends, and a
// file that does not exist yet counts too. The check runs again just before the start. It cannot
// see a path that inline code builds at run time.
//
// In both, the environment is built from nothing: a minimal set, the server's own home and the
// entry's environment values. The gateway's environment never reaches a server. Secret values go
// in the environment or in the argument list (which the entry stores as a secret), never in a
// settings file or a log. A stopped server takes its whole process group with it.
//
// Nothing here logs or returns a secret. Errors name a field or a reason, never a value.
package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"

	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/store"
)

// Options say where a stdio server may live and what the sandbox may read. The caller takes them
// from the gateway config; the package reads nothing itself.
type Options struct {
	// StateDir holds each server's home (mcp-home/<id>) and the settings files (mcp-srt). Denied to
	// every server.
	StateDir string
	// Srt is the absolute path of the srt command. Required for an entry with sandbox "srt".
	Srt string
	// AllowRead are extra absolute paths a sandboxed server may read (for example a toolchain).
	AllowRead []string
	// DenyRoots are the places a server must never run from or read: the project roots, the state
	// folder and the productivity workspace.
	DenyRoots []string
}

// Connect returns a client for the entry. It refuses at once what it can judge without starting
// anything: a bad id, a bad transport, a command outside the rules, or an srt path that is wrong.
// The client is not initialised; the first call starts the server.
func Connect(entry mcpservers.Entry, secrets mcpservers.Secrets, opts Options) (*mcpclient.Client, error) {
	switch entry.Transport {
	case "http":
		headers := make([]mcpclient.Header, 0, len(secrets.Headers))
		for _, h := range secrets.Headers {
			headers = append(headers, mcpclient.Header{Name: h.Name, Value: h.Value})
		}
		return mcpclient.NewHTTP(entry.URL, headers, mcpclient.Options{}), nil
	case "stdio":
		p, err := prepare(entry, secrets, opts)
		if err != nil {
			return nil, err
		}
		return mcpclient.NewStdio(p.launch, mcpclient.Options{}), nil
	}
	return nil, errors.New("the MCP server has an unknown transport")
}

// plan is a checked stdio server, ready to start.
type plan struct {
	entry   mcpservers.Entry
	state   string   // the state folder, where the settings files go
	argv    []string // command and its arguments
	env     []string // the whole environment of the process (no gateway variables)
	home    string   // the server's own HOME and working folder for a sandboxed server
	dir     string   // working directory
	toolDir string   // an agent tool folder (D-165), "" for any other server
	srt     string   // srt command, for "srt" only

	cmdPath   string   // the command with its links followed
	envValues []string // the entry's environment values, to check
	extraRead []string // configured read paths, for "srt" only
	denied    []string // the roots and the state folder
	writable  []string // denied, and the other places an agent can write
}

// prepare checks a stdio entry and builds its plan. It starts nothing.
func prepare(entry mcpservers.Entry, secrets mcpservers.Secrets, opts Options) (*plan, error) {
	if !mcpservers.ValidID(entry.ID) {
		return nil, errors.New("the MCP server id is not valid")
	}
	if opts.StateDir == "" || !filepath.IsAbs(opts.StateDir) {
		return nil, errors.New("the state folder must be an absolute path")
	}
	if entry.Command == "" || !filepath.IsAbs(entry.Command) {
		return nil, errors.New("the MCP server command must be an absolute path")
	}
	// /usr/bin/env reads "a=b" as a variable, not as the command.
	if strings.Contains(entry.Command, "=") {
		return nil, errors.New("the MCP server command must not contain \"=\"")
	}
	denied, err := deniedRoots(entry, opts)
	if err != nil {
		return nil, err
	}
	p := &plan{
		toolDir: entry.ToolDir,
		entry:   entry,
		state:   opts.StateDir,
		argv:    append([]string{entry.Command}, secrets.Args...),
		home:    filepath.Join(opts.StateDir, "mcp-home", HomeName(entry.ID, entry.ToolDir)),
		denied:  denied,
		// srt's own write paths are shared by every sandbox, the agent's included.
		writable: append(append([]string{}, denied...), "/tmp/claude", "/private/tmp/claude"),
	}
	// Our HOME and TMPDIR come last, so an entry cannot replace them (the last value wins).
	env := []string{"PATH=" + safePath(os.Getenv("PATH"), p.writable)}
	for _, kv := range secrets.Env {
		if kv.Name == "" || strings.ContainsAny(kv.Name, "=\x00") {
			return nil, errors.New("an environment name of the MCP server is not valid")
		}
		// A relative PATH entry is read from the working folder, which the server can write.
		if kv.Name == "PATH" && safePath(kv.Value, p.writable) != kv.Value {
			return nil, errors.New("PATH of the MCP server may hold only absolute folders outside the projects")
		}
		p.envValues = append(p.envValues, kv.Value)
		env = append(env, kv.Name+"="+kv.Value)
	}
	p.env = append(env, "HOME="+p.home, "TMPDIR="+filepath.Join(p.home, "tmp"), "NODE_USE_ENV_PROXY=1")

	switch entry.SandboxMode() {
	case "none":
	case "srt":
		if opts.Srt == "" || !filepath.IsAbs(opts.Srt) {
			return nil, errors.New("sandboxed MCP servers need the absolute path of srt")
		}
		if _, err := filepath.EvalSymlinks(opts.Srt); err != nil {
			return nil, errors.New("the srt command does not exist")
		}
		p.srt = opts.Srt
		p.extraRead = opts.AllowRead
		// srt itself is not sandboxed. It gets the gateway user's HOME, not the server's: node
		// loads modules from $HOME, and the server can write its own. The wrapper sets HOME inside.
		// Its TMPDIR must be short too: srt puts a Unix socket there, and the server's folder is
		// past the length a socket path may have. The wrapper sets the server's TMPDIR inside.
		p.env = append(p.env, "HOME="+homeDir(), "TMPDIR=/tmp")
	default:
		return nil, errors.New("the MCP server sandbox setting is not known")
	}
	if err := p.check(); err != nil {
		return nil, err
	}
	return p, nil
}

// check refuses a server that would run or read something an agent can write. It also sets the
// working folder, which depends on where the command's links lead now.
func (p *plan) check() error {
	cmdPath, err := filepath.EvalSymlinks(p.argv[0])
	if err != nil {
		return errors.New("the MCP server command does not exist")
	}
	p.cmdPath = filepath.Clean(cmdPath)
	// A relative argument is read from the server's working folder: the command's folder with no
	// sandbox, the server's own home under srt.
	p.dir = filepath.Dir(p.cmdPath)
	own := ""
	if p.srt != "" {
		p.dir, own = p.home, p.home
		if reaches(p.srt, p.writable, "") {
			return errors.New("the srt command lies inside a project, the workspace or the state folder")
		}
	}
	if reaches(p.argv[0], p.writable, "") {
		return errors.New("the MCP server command lies inside a project, the workspace or the state folder")
	}
	if p.srt == "" && reaches(p.dir, p.writable, "") {
		return errors.New("the MCP server working directory is inside a project or the state folder")
	}
	if mentions(shebang(p.cmdPath), p.dir, p.writable, own) {
		return errors.New("the MCP server command's interpreter is inside a project or the state folder")
	}
	for i, a := range p.argv[1:] {
		if mentions(a, p.dir, p.writable, own) {
			return fmt.Errorf("argument %d names a file inside a project, the workspace or the state folder", i+1)
		}
	}
	for i, v := range p.envValues {
		if mentions(v, p.dir, p.writable, own) {
			return fmt.Errorf("environment value %d names a file inside a project, the workspace or the state folder", i+1)
		}
	}
	return nil
}

// shebang is the "#!" line of a script, or "".
func shebang(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, 512)
	n, _ := io.ReadFull(f, buf)
	line, ok := strings.CutPrefix(string(buf[:n]), "#!")
	if !ok {
		return ""
	}
	line, _, _ = strings.Cut(line, "\n")
	return strings.TrimSpace(line)
}

// mentions is true when a value (an argument, an environment value) leads into one of roots: as a
// path, as "--flag=path" or "-Xpath", as part of a list, or inside inline code. Paths under own are
// allowed.
func mentions(value, dir string, roots []string, own string) bool {
	if value == "" {
		return false
	}
	// A root anywhere in the text, so a root with a space in its name is found too.
	text := fold(value)
	for _, r := range roots {
		root := fold(r)
		for rest := text; ; {
			i := strings.Index(rest, root)
			if i < 0 {
				break
			}
			rest = rest[i+len(root):]
			if (rest == "" || strings.ContainsRune("/\\ \t\n'\":;,)]}", rune(rest[0]))) && (own == "" || !strings.Contains(text, fold(own))) {
				return true
			}
		}
	}
	candidates := []string{value}
	if _, after, ok := strings.Cut(value, "="); ok {
		candidates = append(candidates, after)
	}
	if len(value) > 2 && value[0] == '-' && value[1] != '-' {
		candidates = append(candidates, value[2:])
	}
	candidates = append(candidates, strings.FieldsFunc(value, func(r rune) bool {
		return strings.ContainsRune(" \t\n'\"`=:;,()[]{}@<>|&", r)
	})...)
	for _, c := range candidates {
		if c == "" || len(c) > 4096 {
			continue
		}
		if rest, ok := strings.CutPrefix(c, "~/"); ok {
			c = filepath.Join(homeDir(), rest)
		}
		if !filepath.IsAbs(c) {
			c = dir + string(filepath.Separator) + c // not Join: ".." must follow the links
		}
		if reaches(c, roots, own) {
			return true
		}
	}
	return false
}

// reaches is true when opening the absolute path goes through one of roots: the path itself, any
// link on the way, or where it ends. The part that does not exist yet is judged by name. It is read
// both as the kernel reads it and with ".." removed first (as some runtimes do).
func reaches(path string, roots []string, own string) bool {
	return walk(path, roots, own) || walk(filepath.Clean(path), roots, own)
}

func walk(path string, roots []string, own string) bool {
	sep := string(filepath.Separator)
	rest := strings.Split(path, sep)
	cur := sep
	for links := 0; len(rest) > 0; {
		c := rest[0]
		rest = rest[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, c)
		if inside(next, roots) && (own == "" || !inside(next, []string{own})) {
			// The state folder holds the server's own home: go on towards it.
			if own == "" || !inside(own, []string{next}) {
				return true
			}
		}
		info, err := os.Lstat(next)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			cur = next
			continue
		}
		target, err := os.Readlink(next)
		if links++; err != nil || links > 40 {
			return true // cannot tell where it leads
		}
		if filepath.IsAbs(target) {
			cur = sep
		}
		rest = append(strings.Split(target, sep), rest...)
	}
	return false
}

// safePath keeps the absolute folders of a PATH that no agent can write.
func safePath(path string, roots []string) string {
	var keep []string
	for _, d := range filepath.SplitList(path) {
		if filepath.IsAbs(d) && !reaches(d, roots, "") {
			keep = append(keep, d)
		}
	}
	return strings.Join(keep, string(filepath.ListSeparator))
}

// launch starts the server. The process is not bound to ctx: the call may end while the server
// should go on, and only Kill ends it.
func (p *plan) launch(_ context.Context) (mcpclient.Stdio, error) {
	if err := os.MkdirAll(filepath.Join(p.home, "tmp"), 0o700); err != nil {
		return mcpclient.Stdio{}, errors.New("cannot make the MCP server's folder")
	}
	// Again: a link or a file may have changed since Connect.
	if err := p.check(); err != nil {
		return mcpclient.Stdio{}, err
	}
	if err := p.verifyTool(); err != nil {
		return mcpclient.Stdio{}, err
	}
	var cmd *exec.Cmd
	var settings string
	if p.srt != "" {
		path, err := writeSettings(p)
		if err != nil {
			return mcpclient.Stdio{}, errors.New("cannot write the sandbox settings")
		}
		settings = path
		wrapper := []string{"/usr/bin/env", "TMPDIR=" + filepath.Join(p.home, "tmp"), "HOME=" + p.home, "NODE_USE_ENV_PROXY=1"}
		cmd = exec.Command(p.srt, append([]string{"-s", path, "--"}, append(wrapper, p.argv...)...)...)
	} else {
		cmd = exec.Command(p.argv[0], p.argv[1:]...)
	}
	cmd.Dir = p.dir
	cmd.Env = p.env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stderr = nil // the server's error output may hold a secret; it is dropped
	in, err := cmd.StdinPipe()
	if err != nil {
		removeFile(settings)
		return mcpclient.Stdio{}, errors.New("cannot start the MCP server")
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		removeFile(settings)
		return mcpclient.Stdio{}, errors.New("cannot start the MCP server")
	}
	if err := cmd.Start(); err != nil {
		removeFile(settings)
		return mcpclient.Stdio{}, errors.New("cannot start the MCP server")
	}
	pid := cmd.Process.Pid
	var once sync.Once
	kill := func() {
		once.Do(func() {
			// The group, not the process: srt starts the server as its own child, and the server may
			// start more. Closing the pipes ends any read that is waiting.
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			_ = out.Close()
			_ = in.Close()
			go func() { _ = cmd.Wait() }()
			removeFile(settings)
		})
	}
	return mcpclient.Stdio{In: in, Out: io.Reader(out), Kill: kill}, nil
}

// settingsView is srt's settings file. Every key srt reads is present (srt refuses a missing key).
type settingsView struct {
	Network struct {
		AllowedDomains []string `json:"allowedDomains"`
		DeniedDomains  []string `json:"deniedDomains"`
	} `json:"network"`
	Filesystem struct {
		DenyRead   []string `json:"denyRead"`
		AllowRead  []string `json:"allowRead"`
		AllowWrite []string `json:"allowWrite"`
		DenyWrite  []string `json:"denyWrite"`
	} `json:"filesystem"`
}

// writeSettings writes the sandbox settings of one server to <state>/mcp-srt/<id>-<random>.json
// (0600). The gateway removes the file when the server stops.
func writeSettings(p *plan) (string, error) {
	var s settingsView
	s.Network.AllowedDomains = uniq(p.entry.AllowedDomains)
	s.Network.DeniedDomains = []string{}
	home := pathForms(p.home)
	denied := p.denied
	if p.toolDir != "" {
		// p.denied lists the state folder's children for an agent tool. The sandbox denies the whole
		// folder, so that a file made later (a temporary copy of the secrets, a new database file) is
		// denied too. The tool's own folder and home are allowed again below.
		denied = append(append([]string{}, p.denied...), pathForms(p.state)...)
	}
	s.Filesystem.DenyRead = uniq(existing(append(append([]string{}, denied...),
		homeDir(), "/tmp", "/private/tmp", "/var/folders", "/private/var/folders")))
	// An allowed read wins over a denied one, so a path that holds a root or the user's home would
	// open it again: such a path is left out.
	protected := append(append([]string{}, denied...), pathForms(homeDir())...)
	allow := append(append(append([]string{}, home...), pathForms(p.argv[0])...), p.cmdPath)
	if p.toolDir != "" {
		allow = append(allow, pathForms(p.toolDir)...) // every file of the tool, not only its entry
	}
	for _, path := range p.argvPaths() {
		if !overlaps(path, protected, denied) {
			allow = append(allow, path)
		}
	}
	for _, path := range p.extraRead {
		for _, f := range pathForms(path) {
			if !overlaps(f, protected, denied) {
				allow = append(allow, f)
			}
		}
	}
	s.Filesystem.AllowRead = uniq(allow)
	s.Filesystem.AllowWrite = uniq(home)
	// srt lets every sandbox write these, so one could leave a file for another.
	s.Filesystem.DenyWrite = []string{"/tmp/claude", "/private/tmp/claude"}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return "", err
	}
	dir := filepath.Join(p.state, "mcp-srt")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, p.entry.ID+"-*.json")
	if err != nil {
		return "", err
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// overlaps is true when path holds one of protected, or lies inside one of roots.
func overlaps(path string, protected, roots []string) bool {
	for _, r := range protected {
		if inside(r, []string{path}) {
			return true
		}
	}
	return inside(path, roots)
}

// argvPaths are the arguments that name existing files, so srt can read them inside a denied root.
func (p *plan) argvPaths() []string {
	var out []string
	for _, a := range p.argv[1:] {
		candidate := a
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(p.dir, a)
		}
		if real, err := filepath.EvalSymlinks(candidate); err == nil {
			out = append(out, filepath.Clean(real))
		}
	}
	return out
}

// ToolInputs turns a server's tool list into catalogue rows. The schema hash is
// mcpclient.SchemaHash, which the proxy computes again on each live tool: a changed tool gets a new
// hash and stays off until it is reviewed (FR-55).
func ToolInputs(tools []mcpclient.Tool) ([]store.ToolInput, error) {
	out := make([]store.ToolInput, 0, len(tools))
	for _, t := range tools {
		if t.Name == "" {
			return nil, errors.New("a tool has no name")
		}
		hash, err := mcpclient.SchemaHash(t.Name, t.Description, t.InputSchema)
		if err != nil {
			return nil, errors.New("a tool definition cannot be read without doubt")
		}
		out = append(out, store.ToolInput{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: string(t.InputSchema),
			SchemaHash:  hash,
		})
	}
	return out, nil
}

// homeDir is the gateway user's home, denied to every sandboxed server ("" when unknown).
func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return h
}

// resolvedRoots returns each root as it is and with its links followed, plus the state folder.
// A root that does not exist keeps its cleaned form: nothing can lie under it yet.
func resolvedRoots(roots []string, stateDir string) []string {
	var out []string
	for _, r := range append(append([]string{}, roots...), stateDir) {
		if r == "" {
			continue
		}
		out = append(out, pathForms(r)...)
	}
	return uniq(out)
}

// pathForms is p with its links followed when it exists, and p cleaned.
func pathForms(p string) []string {
	clean := filepath.Clean(p)
	out := []string{clean}
	if real, err := filepath.EvalSymlinks(clean); err == nil && filepath.Clean(real) != clean {
		out = append(out, filepath.Clean(real))
	}
	return out
}

// existing keeps the paths that exist. srt needs an absolute path for each entry it denies.
func existing(paths []string) []string {
	var out []string
	for _, p := range paths {
		if p == "" {
			continue
		}
		for _, f := range pathForms(p) {
			if _, err := os.Stat(f); err == nil {
				out = append(out, f)
			}
		}
	}
	return out
}

// fold is s as the file system compares it: macOS ignores case.
func fold(s string) string {
	if runtime.GOOS == "darwin" {
		return strings.ToLower(s)
	}
	return s
}

// inside is true when path is one of roots or lies under one. It compares the text (without case on
// macOS) and the files themselves, so another spelling of a root (Unicode form, a macOS firmlink)
// is found too.
func inside(path string, roots []string) bool {
	p := fold(path)
	var files []os.FileInfo
	for _, r := range roots {
		clean := filepath.Clean(r)
		root := fold(clean)
		if p == root || strings.HasPrefix(p, strings.TrimSuffix(root, string(filepath.Separator))+string(filepath.Separator)) {
			return true
		}
		if info, err := os.Stat(clean); err == nil {
			files = append(files, info)
		}
	}
	for q := path; ; q = filepath.Dir(q) {
		if info, err := os.Stat(q); err == nil {
			for _, f := range files {
				if os.SameFile(info, f) {
					return true
				}
			}
		}
		if filepath.Dir(q) == q {
			return false
		}
	}
}

func uniq(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func removeFile(path string) {
	if path != "" {
		_ = os.Remove(path)
	}
}
