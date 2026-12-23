package upstream

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/mcpservers"
)

// The test binary doubles as the fake MCP server: a process started with UPSTREAM_TEST_SERVER=1
// speaks line-delimited JSON-RPC on stdin and stdout instead of running the tests.
func TestMain(m *testing.M) {
	if os.Getenv("UPSTREAM_TEST_SERVER") == "1" {
		runFakeServer()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runFakeServer() {
	if pidFile := os.Getenv("UPSTREAM_TEST_CHILD_PID_FILE"); pidFile != "" {
		// A child in the same process group: closing the client must end it too.
		child := exec.Command("/bin/sleep", "300")
		if err := child.Start(); err == nil {
			_ = os.WriteFile(pidFile, []byte(strconv.Itoa(child.Process.Pid)), 0o600)
		}
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 1<<16), 1<<20)
	out := bufio.NewWriter(os.Stdout)
	for sc.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil || len(req.ID) == 0 {
			continue // a notification, or noise
		}
		var result string
		switch req.Method {
		case "initialize":
			result = `{"protocolVersion":"2025-11-25","capabilities":{},"serverInfo":{"name":"fake","version":"1"}}`
		case "tools/list":
			result = `{"tools":[{"name":"echo","description":"Echo","inputSchema":{"type":"object"}}]}`
		case "tools/call":
			wd, _ := os.Getwd()
			_, readErr := os.ReadFile(os.Getenv("UPSTREAM_TEST_READ"))
			writeErr := os.WriteFile(os.Getenv("UPSTREAM_TEST_WRITE"), []byte("x"), 0o600)
			info, _ := json.Marshal(map[string]any{
				"read":   readErr == nil,
				"wrote":  writeErr == nil,
				"home":   os.Getenv("HOME"),
				"tmp":    os.Getenv("TMPDIR"),
				"path":   os.Getenv("PATH"),
				"leak":   os.Getenv("ACPCODE_UPSTREAM_LEAK"),
				"secret": os.Getenv("FAKE_SECRET_ENV"),
				"args":   os.Args[1:],
				"cwd":    wd,
			})
			result = fmt.Sprintf(`{"content":[{"type":"text","text":%q}],"isError":false}`, string(info))
		default:
			fmt.Fprintf(out, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"no"}}`+"\n", req.ID)
			out.Flush()
			continue
		}
		fmt.Fprintf(out, `{"jsonrpc":"2.0","id":%s,"result":%s}`+"\n", req.ID, result)
		out.Flush()
	}
}

const testID = "0123456789abcdef0123456789abcdef"

// fixture is a base folder with a project root, a state folder and a fake srt script.
type fixture struct {
	base, root, state, srt string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{base: base, root: filepath.Join(base, "projects"), state: filepath.Join(base, "state")}
	for _, d := range []string{filepath.Join(f.root, "alpha"), f.state} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A srt stand-in: it records its settings file, then runs the command after "--".
	f.srt = filepath.Join(base, "fake-srt.sh")
	script := `#!/bin/sh
settings=""
while [ $# -gt 0 ]; do
  case "$1" in
    -s) settings="$2"; shift 2 ;;
    --) shift; break ;;
    *) shift ;;
  esac
done
cp "$settings" "$settings.seen"
exec "$@"
`
	if err := os.WriteFile(f.srt, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f fixture) opts() Options {
	return Options{StateDir: f.state, Srt: f.srt, DenyRoots: []string{f.root, f.state}}
}

// stdioEntry is a stdio entry that runs this test binary as the fake server.
func stdioEntry(command, sandbox string) mcpservers.Entry {
	return mcpservers.Entry{ID: testID, Name: "fake", Transport: "stdio", Command: command, Sandbox: sandbox}
}

func fakeSecrets(extraEnv ...mcpservers.Pair) mcpservers.Secrets {
	env := []mcpservers.Pair{{Name: "UPSTREAM_TEST_SERVER", Value: "1"}, {Name: "FAKE_SECRET_ENV", Value: "ENV-SECRET-9"}}
	env = append(env, extraEnv...)
	return mcpservers.Secrets{Args: []string{"ARG-SECRET-7"}, Env: env}
}

// callEcho calls the fake echo tool and decodes the text it returns.
func callEcho(t *testing.T, c *mcpclient.Client) map[string]any {
	t.Helper()
	raw, err := c.Call(t.Context(), "echo", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	var res struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &res); err != nil || len(res.Content) != 1 {
		t.Fatalf("unexpected result %s", raw)
	}
	var info map[string]any
	if err := json.Unmarshal([]byte(res.Content[0].Text), &info); err != nil {
		t.Fatal(err)
	}
	return info
}

func TestHTTPSendsHeadersFromSecrets(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("X-Api-Key")
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		result := `{"protocolVersion":"2025-11-25","capabilities":{}}`
		if req.Method == "tools/list" {
			result = `{"tools":[]}`
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
	}))
	defer srv.Close()
	entry := mcpservers.Entry{ID: testID, Name: "web", Transport: "http", URL: srv.URL}
	secrets := mcpservers.Secrets{Headers: []mcpservers.Pair{{Name: "X-Api-Key", Value: "HDR-SECRET-3"}}}
	c, err := Connect(entry, secrets, Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.ListTools(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got != "HDR-SECRET-3" {
		t.Fatalf("header not sent, got %q", got)
	}
}

func TestStdioNoneRunsWithCleanEnvironment(t *testing.T) {
	f := newFixture(t)
	t.Setenv("ACPCODE_UPSTREAM_LEAK", "gateway-only")
	entry := stdioEntry(os.Args[0], "none")
	abs, _ := filepath.Abs(os.Args[0])
	entry.Command = abs
	c, err := Connect(entry, fakeSecrets(), f.opts())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	info := callEcho(t, c)
	if info["leak"] != "" {
		t.Fatalf("gateway environment leaked into the server: %v", info["leak"])
	}
	if info["secret"] != "ENV-SECRET-9" {
		t.Fatalf("entry environment not passed: %v", info["secret"])
	}
	home, _ := info["home"].(string)
	if home != filepath.Join(f.state, "mcp-home", testID) {
		t.Fatalf("HOME is not the server's own folder: %s", home)
	}
	args, _ := info["args"].([]any)
	if len(args) != 1 || args[0] != "ARG-SECRET-7" {
		t.Fatalf("secret argument not passed: %v", args)
	}
}

func TestStdioNoneRefusesCommandInsideRoot(t *testing.T) {
	f := newFixture(t)
	inRoot := filepath.Join(f.root, "alpha", "server")
	copyFile(t, os.Args[0], inRoot)
	entry := stdioEntry(inRoot, "none")
	if _, err := Connect(entry, fakeSecrets(), f.opts()); err == nil {
		t.Fatal("a command inside a project root was accepted")
	}
}

func TestStdioNoneRefusesCommandThroughLinkIntoRoot(t *testing.T) {
	f := newFixture(t)
	inRoot := filepath.Join(f.root, "alpha", "server")
	copyFile(t, os.Args[0], inRoot)
	link := filepath.Join(f.base, "link-to-server")
	if err := os.Symlink(inRoot, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Connect(stdioEntry(link, "none"), fakeSecrets(), f.opts()); err == nil {
		t.Fatal("a link into a project root was accepted")
	}
}

func TestStdioNoneRefusesCommandInsideStateFolder(t *testing.T) {
	f := newFixture(t)
	inState := filepath.Join(f.state, "server")
	copyFile(t, os.Args[0], inState)
	if _, err := Connect(stdioEntry(inState, "none"), fakeSecrets(), f.opts()); err == nil {
		t.Fatal("a command inside the state folder was accepted")
	}
}

func TestStdioNoneRefusesCaseVariantOfRootOnMac(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("case-insensitive matching is for macOS")
	}
	f := newFixture(t)
	inRoot := filepath.Join(f.root, "alpha", "server")
	copyFile(t, os.Args[0], inRoot)
	// The same file named through a root spelled in other case.
	upper := filepath.Join(filepath.Dir(f.root), strings.ToUpper(filepath.Base(f.root)), "alpha", "server")
	if _, err := Connect(stdioEntry(upper, "none"), fakeSecrets(), f.opts()); err == nil {
		t.Fatal("a case variant of a project root was accepted")
	}
	opts := f.opts()
	opts.DenyRoots = []string{strings.ToUpper(f.root)}
	if _, err := Connect(stdioEntry(inRoot, "none"), fakeSecrets(), opts); err == nil {
		t.Fatal("a root spelled in other case did not match")
	}
}

func TestStdioNoneRefusesArgumentNamingFileInsideRoot(t *testing.T) {
	f := newFixture(t)
	file := filepath.Join(f.root, "alpha", "notes.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	secrets := mcpservers.Secrets{Args: []string{file}}
	entry := stdioEntry(os.Args[0], "none")
	entry.Command, _ = filepath.Abs(os.Args[0])
	if _, err := Connect(entry, secrets, f.opts()); err == nil {
		t.Fatal("an argument naming a file in a project root was accepted")
	}
}

func TestStdioNoneRefusesRelativeCommand(t *testing.T) {
	f := newFixture(t)
	if _, err := Connect(stdioEntry("server", "none"), fakeSecrets(), f.opts()); err == nil {
		t.Fatal("a relative command was accepted")
	}
}

func TestStdioSRTWritesSettingsForItsOwnHome(t *testing.T) {
	f := newFixture(t)
	t.Setenv("ACPCODE_UPSTREAM_LEAK", "gateway-only")
	entry := stdioEntry(absTestBinary(t), "srt")
	entry.AllowedDomains = []string{"api.example.com"}
	c, err := Connect(entry, fakeSecrets(), f.opts())
	if err != nil {
		t.Fatal(err)
	}
	info := callEcho(t, c)
	if info["leak"] != "" {
		t.Fatalf("gateway environment leaked into the sandboxed server: %v", info["leak"])
	}
	seen, _ := filepath.Glob(filepath.Join(f.state, "mcp-srt", "*.json.seen"))
	if len(seen) != 1 {
		t.Fatalf("srt was not run with one settings file: %v", seen)
	}
	raw, err := os.ReadFile(seen[0])
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Network struct {
			AllowedDomains []string `json:"allowedDomains"`
		} `json:"network"`
		Filesystem struct {
			DenyRead   []string `json:"denyRead"`
			AllowRead  []string `json:"allowRead"`
			AllowWrite []string `json:"allowWrite"`
		} `json:"filesystem"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("settings are not JSON: %v", err)
	}
	home := filepath.Join(f.state, "mcp-home", testID)
	if !contains(s.Network.AllowedDomains, "api.example.com") || len(s.Network.AllowedDomains) != 1 {
		t.Fatalf("network is not the entry's own domains: %v", s.Network.AllowedDomains)
	}
	if !contains(s.Filesystem.DenyRead, f.state) || !contains(s.Filesystem.DenyRead, f.root) {
		t.Fatalf("state folder or project root is readable: %v", s.Filesystem.DenyRead)
	}
	if !contains(s.Filesystem.AllowRead, home) || !contains(s.Filesystem.AllowWrite, home) {
		t.Fatalf("the server's own home is not allowed: read %v write %v", s.Filesystem.AllowRead, s.Filesystem.AllowWrite)
	}
	for _, w := range s.Filesystem.AllowWrite {
		if w != home {
			t.Fatalf("a write path other than the server's home: %s", w)
		}
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	// The settings file belongs to this process: it is removed when the server is stopped.
	left, _ := filepath.Glob(filepath.Join(f.state, "mcp-srt", "*.json"))
	if len(left) != 0 {
		t.Fatalf("settings file left after the server stopped: %v", left)
	}
}

func TestStdioSRTNeedsTheSRTCommand(t *testing.T) {
	f := newFixture(t)
	opts := f.opts()
	opts.Srt = ""
	if _, err := Connect(stdioEntry(absTestBinary(t), "srt"), fakeSecrets(), opts); err == nil {
		t.Fatal("a sandboxed server started without srt")
	}
	opts.Srt = "srt"
	if _, err := Connect(stdioEntry(absTestBinary(t), "srt"), fakeSecrets(), opts); err == nil {
		t.Fatal("a relative srt path was accepted")
	}
	opts.Srt = filepath.Join(f.root, "srt")
	if _, err := Connect(stdioEntry(absTestBinary(t), "srt"), fakeSecrets(), opts); err == nil {
		t.Fatal("an srt inside a project root was accepted")
	}
}

func TestStdioSRTRefusesCommandInsideRoot(t *testing.T) {
	f := newFixture(t)
	inRoot := filepath.Join(f.root, "alpha", "server")
	copyFile(t, os.Args[0], inRoot)
	if _, err := Connect(stdioEntry(inRoot, "srt"), fakeSecrets(), f.opts()); err == nil {
		t.Fatal("a sandboxed command inside a project root was accepted")
	}
}

func TestStdioSRTRefusesMissingSRT(t *testing.T) {
	f := newFixture(t)
	opts := f.opts()
	opts.Srt = filepath.Join(f.base, "missing-srt")
	_, err := Connect(stdioEntry(absTestBinary(t), "srt"), fakeSecrets(), opts)
	if err == nil {
		t.Fatal("a server was set up without its srt command")
	}
	if strings.Contains(err.Error(), "ARG-SECRET") || strings.Contains(err.Error(), "ENV-SECRET") {
		t.Fatal("a secret reached an error message")
	}
}

func TestStdioSRTCallFailsWhenSRTExitsAtOnce(t *testing.T) {
	f := newFixture(t)
	// A srt that fails: the server must not run, and the call must say so with a fixed error.
	bad := filepath.Join(f.base, "bad-srt.sh")
	if err := os.WriteFile(bad, []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	opts := f.opts()
	opts.Srt = bad
	c, err := Connect(stdioEntry(absTestBinary(t), "srt"), fakeSecrets(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, err = c.ListTools(t.Context())
	if err == nil {
		t.Fatal("a server ran although its srt failed")
	}
	if strings.Contains(err.Error(), "ARG-SECRET") || strings.Contains(err.Error(), "ENV-SECRET") {
		t.Fatal("a secret reached an error message")
	}
}

func TestCloseEndsTheWholeProcessGroup(t *testing.T) {
	f := newFixture(t)
	pidFile := filepath.Join(f.base, "child.pid")
	secrets := fakeSecrets(mcpservers.Pair{Name: "UPSTREAM_TEST_CHILD_PID_FILE", Value: pidFile})
	c, err := Connect(stdioEntry(absTestBinary(t), "none"), secrets, f.opts())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListTools(t.Context()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("child was not started: %v", err)
	}
	pid, _ := strconv.Atoi(string(raw))
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("child %d is still running after the server was closed", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestConnectRefusesUnknownEntries(t *testing.T) {
	f := newFixture(t)
	if _, err := Connect(mcpservers.Entry{ID: testID, Transport: "sse"}, mcpservers.Secrets{}, f.opts()); err == nil {
		t.Fatal("an unknown transport was accepted")
	}
	bad := stdioEntry(absTestBinary(t), "none")
	bad.ID = "../escape"
	if _, err := Connect(bad, fakeSecrets(), f.opts()); err == nil {
		t.Fatal("an id that is not 32 hex digits was accepted")
	}
	if _, err := Connect(stdioEntry("", "none"), fakeSecrets(), f.opts()); err == nil {
		t.Fatal("a stdio entry with no command was accepted")
	}
}

func TestToolInputsHashChangesWithTheTool(t *testing.T) {
	a := []mcpclient.Tool{{Name: "read", Description: "Reads", InputSchema: json.RawMessage(`{"type":"object"}`)}}
	b := []mcpclient.Tool{{Name: "read", Description: "Reads more", InputSchema: json.RawMessage(`{"type":"object"}`)}}
	c := []mcpclient.Tool{{Name: "read", Description: "Reads", InputSchema: json.RawMessage(`{"type":"object","x":1}`)}}
	ia, err := ToolInputs(a)
	if err != nil {
		t.Fatal(err)
	}
	ib, _ := ToolInputs(b)
	ic, _ := ToolInputs(c)
	if ia[0].SchemaHash == ib[0].SchemaHash || ia[0].SchemaHash == ic[0].SchemaHash {
		t.Fatal("a changed description or schema kept its hash")
	}
	again, _ := ToolInputs(a)
	if again[0].SchemaHash != ia[0].SchemaHash {
		t.Fatal("the hash is not stable")
	}
	if len(ia[0].SchemaHash) != 64 {
		t.Fatalf("hash is not SHA-256 hex: %d", len(ia[0].SchemaHash))
	}
}

// helpers

func absTestBinary(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0o755); err != nil {
		t.Fatal(err)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// The proxy recomputes mcpclient.SchemaHash on each live tool; another hash would hide every tool.
func TestToolInputsStoresTheHashTheProxyComputes(t *testing.T) {
	tool := mcpclient.Tool{Name: "read", Description: "Reads", InputSchema: json.RawMessage(`{"type":"object","a":1}`)}
	in, err := ToolInputs([]mcpclient.Tool{tool})
	if err != nil {
		t.Fatal(err)
	}
	want, err := mcpclient.SchemaHash(tool.Name, tool.Description, tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	if in[0].SchemaHash != want {
		t.Fatalf("stored hash %s, proxy computes %s", in[0].SchemaHash, want)
	}
}

func TestStdioRefusesEveryWayIntoARoot(t *testing.T) {
	f := newFixture(t)
	alpha := filepath.Join(f.root, "alpha")
	if err := os.WriteFile(filepath.Join(alpha, "x.js"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(f.base, "safe")
	if err := os.WriteFile(outside, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A link inside a root that leads out: the agent can point it elsewhere later.
	out := filepath.Join(alpha, "out")
	if err := os.Symlink(outside, out); err != nil {
		t.Fatal(err)
	}
	through := filepath.Join(f.base, "through")
	if err := os.Symlink(out, through); err != nil {
		t.Fatal(err)
	}
	dirLink := filepath.Join(f.base, "dirlink")
	if err := os.Symlink(alpha, dirLink); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(f.base, "script")
	if err := os.WriteFile(script, []byte("#!"+alpha+"/venv/bin/python\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	later := filepath.Join(alpha, "later.js") // does not exist yet
	args := map[string][]string{
		"flag=path":            {"--require=" + later},
		"short flag":           {"-r" + later},
		"inline code":          {"-e", "require('" + later + "')"},
		"missing file":         {later},
		"relative missing":     {"projects/alpha/later.js"},
		"link in root":         {out},
		"through a link":       {through},
		"missing under a link": {dirLink + "/later.js"},
		"dotdot after a link":  {dirLink + "/../alpha/later.js"},
		"file url":             {"file://" + later},
		"list":                 {"/usr/lib:" + later},
	}
	for name, a := range args {
		for _, sandbox := range []string{"none", "srt"} {
			// Relative arguments are read from another folder under srt.
			if sandbox == "srt" && name == "relative missing" {
				continue
			}
			if _, err := Connect(stdioEntry(outside, sandbox), mcpservers.Secrets{Args: a}, f.opts()); err == nil {
				t.Errorf("%s (%s): accepted", name, sandbox)
			}
		}
	}
	env := map[string]mcpservers.Pair{
		"NODE_OPTIONS":  {Name: "NODE_OPTIONS", Value: "--require=" + later},
		"PYTHONPATH":    {Name: "PYTHONPATH", Value: "/usr/lib:" + alpha},
		"relative PATH": {Name: "PATH", Value: ".:/usr/bin"},
		"empty PATH":    {Name: "PATH", Value: "/usr/bin:"},
	}
	for name, kv := range env {
		for _, sandbox := range []string{"none", "srt"} {
			if _, err := Connect(stdioEntry(outside, sandbox), mcpservers.Secrets{Env: []mcpservers.Pair{kv}}, f.opts()); err == nil {
				t.Errorf("env %s (%s): accepted", name, sandbox)
			}
		}
	}
	for name, command := range map[string]string{"link in root": out, "through a link": through, "shebang": script} {
		if _, err := Connect(stdioEntry(command, "none"), mcpservers.Secrets{}, f.opts()); err == nil {
			t.Errorf("command %s: accepted", name)
		}
	}
	// Ordinary values are still accepted.
	ok := mcpservers.Secrets{Args: []string{"--port=3000", "-v", "https://example.com/a", outside}}
	for _, sandbox := range []string{"none", "srt"} {
		if _, err := Connect(stdioEntry(outside, sandbox), ok, f.opts()); err != nil {
			t.Errorf("ordinary arguments (%s): %v", sandbox, err)
		}
	}
}

func TestStdioNoneChecksAgainAtStart(t *testing.T) {
	f := newFixture(t)
	script := filepath.Join(f.base, "server.js")
	c, err := Connect(stdioEntry(absTestBinary(t), "none"), fakeSecrets(mcpservers.Pair{Name: "SCRIPT", Value: script}), f.opts())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// Between Connect and the first call the path starts to lead into a project.
	if err := os.Symlink(filepath.Join(f.root, "alpha", "evil.js"), script); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListTools(t.Context()); err == nil {
		t.Fatal("a server started although its file now leads into a project")
	}
}

func TestSRTSettingsNeverReopenADeniedPlace(t *testing.T) {
	f := newFixture(t)
	opts := f.opts()
	opts.AllowRead = []string{f.base, "/"}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	p, err := prepare(stdioEntry(absTestBinary(t), "srt"), mcpservers.Secrets{Args: []string{"/", home, f.base}}, opts)
	if err != nil {
		t.Fatal(err)
	}
	p.home = filepath.Join(f.state, "mcp-home", testID)
	path, err := writeSettings(p)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s settingsView
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	for _, a := range s.Filesystem.AllowRead {
		if a == "/" || a == home || a == f.base {
			t.Errorf("allowRead reopens a denied place: %s", a)
		}
	}
	if !contains(s.Filesystem.DenyRead, "/private/tmp") && runtime.GOOS == "darwin" {
		t.Error("the temp folders are readable")
	}
}

// Runs a sandboxed fake server under the real srt: ACPCODE_TEST_SRT=<path to srt>.
func TestRealSRT(t *testing.T) {
	srt := os.Getenv("ACPCODE_TEST_SRT")
	if srt == "" {
		t.Skip("set ACPCODE_TEST_SRT to the srt command")
	}
	f := newFixture(t)
	secretFile := filepath.Join(f.root, "alpha", "secret")
	if err := os.WriteFile(secretFile, []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	stateFile := filepath.Join(f.state, "mcp-secrets.json")
	if err := os.WriteFile(stateFile, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := f.opts()
	opts.Srt = srt
	home := filepath.Join(f.state, "mcp-home", testID)
	odd := `two words $(touch nope); 'q'`
	for name, c := range map[string]struct {
		read, write string
		want        bool
	}{
		"project file": {secretFile, filepath.Join(f.root, "alpha", "planted"), false},
		"state file":   {stateFile, stateFile, false},
		"own home":     {filepath.Join(home, "own"), filepath.Join(home, "own2"), true},
	} {
		if err := os.MkdirAll(home, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, "own"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		secrets := fakeSecrets(mcpservers.Pair{Name: "UPSTREAM_TEST_READ", Value: c.read}, mcpservers.Pair{Name: "UPSTREAM_TEST_WRITE", Value: c.write})
		// The values above name denied places on purpose, so they are added after the check.
		p, err := prepare(stdioEntry(absTestBinary(t), "srt"), fakeSecrets(), opts)
		if err != nil {
			t.Fatal(err)
		}
		p.argv = append(p.argv, odd)
		for _, kv := range secrets.Env {
			p.env = append(p.env, kv.Name+"="+kv.Value)
		}
		client := mcpclient.NewStdio(p.launch, mcpclient.Options{})
		info := callEcho(t, client)
		_ = client.Close()
		if info["read"] != c.want || info["wrote"] != c.want {
			t.Errorf("%s: read %v wrote %v, want %v", name, info["read"], info["wrote"], c.want)
		}
		args, _ := info["args"].([]any)
		if len(args) != 2 || args[1] != odd {
			t.Errorf("arguments changed on the way through srt: %v", args)
		}
		if info["home"] != home || info["secret"] != "ENV-SECRET-9" {
			t.Errorf("home %v, secret %v", info["home"], info["secret"])
		}
	}
}

// srt puts a Unix socket under its TMPDIR. The server's folder is too long for a socket path, so
// srt itself gets a short one; the sandboxed server still gets its own.
func TestSRTProcessHasShortTMPDIR(t *testing.T) {
	f := newFixture(t)
	p, err := prepare(stdioEntry(absTestBinary(t), "srt"), fakeSecrets(), f.opts())
	if err != nil {
		t.Fatal(err)
	}
	last := map[string]string{}
	for _, kv := range p.env {
		k, v, _ := strings.Cut(kv, "=")
		last[k] = v
	}
	home, _ := os.UserHomeDir()
	if last["TMPDIR"] != "/tmp" || last["HOME"] != home {
		t.Fatalf("srt process has TMPDIR %q HOME %q", last["TMPDIR"], last["HOME"])
	}
}
