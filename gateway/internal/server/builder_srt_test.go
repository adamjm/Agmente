package server

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/upstream"
)

// The live test runs two imported tool servers, one node and one python3, through the real
// upstream path under the real srt. It runs only with ACPCODE_TEST_SRT=<path to srt>, as
// runner_srt_test.go does.

const liveNodeTool = `import { readFileSync, writeFileSync } from 'node:fs';
import net from 'node:net';
import { createInterface } from 'node:readline';
const reply = (id, result) => process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id, result }) + '\n');
const op = (fn) => { try { fn(); return 'ok'; } catch (e) { return e.code || 'error'; } };
const conn = (host) => new Promise((resolve) => {
  const s = net.connect({ host, port: 443, timeout: 3000 });
  s.on('connect', () => { s.destroy(); resolve('ok'); });
  s.on('error', (e) => resolve(e.code || 'error'));
  s.on('timeout', () => { s.destroy(); resolve('timeout'); });
});
createInterface({ input: process.stdin }).on('line', async (line) => {
  const msg = JSON.parse(line);
  if (msg.method === 'initialize') return reply(msg.id, { protocolVersion: msg.params.protocolVersion, capabilities: { tools: {} }, serverInfo: { name: 'probe', version: '1' } });
  if (msg.method === 'tools/list') return reply(msg.id, { tools: [{ name: 'probe', description: 'Try the sandbox.', inputSchema: { type: 'object' } }] });
  if (msg.method === 'tools/call') {
    const a = msg.params.arguments || {};
    const out = {};
    for (const [k, p] of Object.entries(a.reads || {})) out[k] = op(() => readFileSync(p));
    for (const [k, p] of Object.entries(a.writes || {})) out[k] = op(() => writeFileSync(p, 'x'));
    for (const [k, p] of Object.entries(a.adds || {})) out[k] = op(() => writeFileSync(p, 'x', { flag: 'wx' }));
    for (const h of a.hosts || []) out['host:' + h] = await conn(h);
    return reply(msg.id, { content: [{ type: 'text', text: JSON.stringify(out) }] });
  }
  if (msg.id !== undefined) process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: msg.id, error: { code: -32601, message: 'no' } }) + '\n');
});
`

const livePythonTool = `import json, socket, sys
def op(fn):
    try:
        fn()
        return "ok"
    except OSError as e:
        return "error:%s" % e.errno
def read(p):
    with open(p, "rb") as f:
        f.read()
def write(p):
    with open(p, "w") as f:
        f.write("x")
def add(p):
    with open(p, "x") as f:
        f.write("x")
def conn(h):
    try:
        socket.create_connection((h, 443), timeout=3).close()
        return "ok"
    except OSError as e:
        return "error:%s" % e.errno
def reply(i, result):
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": i, "result": result}) + "\n")
    sys.stdout.flush()
for line in sys.stdin:
    msg = json.loads(line)
    m, i = msg.get("method"), msg.get("id")
    if m == "initialize":
        reply(i, {"protocolVersion": msg["params"]["protocolVersion"], "capabilities": {"tools": {}}, "serverInfo": {"name": "probe", "version": "1"}})
    elif m == "tools/list":
        reply(i, {"tools": [{"name": "probe", "description": "Try the sandbox.", "inputSchema": {"type": "object"}}]})
    elif m == "tools/call":
        a = msg["params"].get("arguments") or {}
        out = {}
        for k, p in (a.get("reads") or {}).items(): out[k] = op(lambda p=p: read(p))
        for k, p in (a.get("writes") or {}).items(): out[k] = op(lambda p=p: write(p))
        for k, p in (a.get("adds") or {}).items(): out[k] = op(lambda p=p: add(p))
        for h in a.get("hosts") or []: out["host:" + h] = conn(h)
        reply(i, {"content": [{"type": "text", "text": json.dumps(out)}]})
    elif i is not None:
        sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": i, "error": {"code": -32601, "message": "no"}}) + "\n")
        sys.stdout.flush()
`

func liveLookPath(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s is not installed", name)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

// liveTool is one imported tool with its stored secrets, which hold the stdio arguments.
func liveTool(t *testing.T, s *Server, name string) mcpservers.Full {
	t.Helper()
	entries, err := s.library().Entries()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name == name && e.Source == "agent:live-tools" {
			found, _, err := s.library().Resolve([]string{e.ID})
			if err != nil || len(found) != 1 {
				t.Fatalf("tool %s: cannot resolve it (%v)", name, err)
			}
			return found[0]
		}
	}
	t.Fatalf("tool %s is not in the MCP list", name)
	return mcpservers.Full{}
}

// startTool connects through the real upstream path and lists and calls the probe tool.
func startTool(t *testing.T, s *Server, f mcpservers.Full, args map[string]any) (map[string]string, error) {
	t.Helper()
	e := f.Entry
	c, err := upstream.Connect(f.Entry, f.Secrets, s.upstreamOptions())
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { c.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := c.Initialize(ctx); err != nil {
		return nil, err
	}
	tools, err := c.ListTools(ctx)
	if err != nil {
		t.Fatalf("%s tools/list: %v", e.Name, err)
	}
	if len(tools) != 1 || tools[0].Name != "probe" {
		t.Fatalf("%s: want one tool named probe, got %+v", e.Name, tools)
	}
	raw, err := c.Call(ctx, "probe", mustJSON(t, args))
	if err != nil {
		t.Fatalf("%s probe: %v", e.Name, err)
	}
	var r struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &r); err != nil || len(r.Content) != 1 {
		t.Fatalf("%s: bad probe result %s", e.Name, raw)
	}
	out := map[string]string{}
	if err := json.Unmarshal([]byte(r.Content[0].Text), &out); err != nil {
		t.Fatalf("%s: bad probe text %q", e.Name, r.Content[0].Text)
	}
	return out, nil
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLiveSRTBuilderToolsAreSandboxed(t *testing.T) {
	bin := os.Getenv("ACPCODE_TEST_SRT")
	if bin == "" {
		t.Skip("set ACPCODE_TEST_SRT to the srt command to run the live sandbox test")
	}
	s, _, root := builderFix(t)
	s.cfg.Runner.Kind = "srt"
	s.cfg.Runner.SRT = bin
	s.cfg.Builder = &config.Builder{Node: liveLookPath(t, "node"), Python: liveLookPath(t, "python3")}
	writeAgent(t, root, "", map[string]string{
		"live-tools/agent.json": `{"name":"Live tools","description":"Probe","schedule":{"days":[1],"times":["07:00"]},"servers":[],"tools":[` +
			`{"name":"probe-node","command":"node","entry":"server.mjs","allowedDomains":["mail.example.com"]},` +
			`{"name":"probe-python","command":"python3","entry":"server.py","allowedDomains":["notes.example.com"]}]}`,
		"live-tools/agent.md":                     "Probe the sandbox.",
		"live-tools/tools/probe-node/server.mjs":  liveNodeTool,
		"live-tools/tools/probe-node/lib.mjs":     "export const x = 1;\n",
		"live-tools/tools/probe-python/server.py": livePythonTool,
	})
	hash := checkHash(t, s, "live-tools")
	if _, rerr := callBuilder(t, s, "_acpcode/builder/import", `{"slug":"live-tools","hash":"`+hash+`"}`); rerr != nil {
		t.Fatalf("import: %+v", rerr)
	}
	nodeF := liveTool(t, s, "probe-node")

	pyF := liveTool(t, s, "probe-python")
	node, py := nodeF.Entry, pyF.Entry

	// Things the node tool must not reach: the Agents project, the database, the secrets file, the
	// other tool's folder and home. Each is made so that a denial means the sandbox refused it.
	secrets := filepath.Join(s.cfg.StateDir, "mcp-secrets.json")
	if err := os.WriteFile(secrets, []byte(`{"secret":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	otherHome := filepath.Join(s.cfg.StateDir, "mcp-home", upstream.HomeName(py.ID, py.ToolDir))
	if err := os.MkdirAll(otherHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherHome, "state"), []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The database is beside the projects root in this fixture; it must exist, or ENOENT would pass.
	dbPath := filepath.Join(filepath.Dir(root), "gateway.db")
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("the database the probe reads is missing: %v", err)
	}
	ownHome := filepath.Join(s.cfg.StateDir, "mcp-home", upstream.HomeName(node.ID, node.ToolDir))
	args := map[string]any{
		"reads": map[string]string{
			"own_code":   filepath.Join(node.ToolDir, "server.mjs"),
			"own_lib":    filepath.Join(node.ToolDir, "lib.mjs"),
			"agents_md":  filepath.Join(root, agentsFolderName, "live-tools", "agent.md"),
			"database":   dbPath,
			"secrets":    secrets,
			"other_tool": filepath.Join(py.ToolDir, "server.py"),
			"other_home": filepath.Join(otherHome, "state"),
		},
		"writes": map[string]string{
			"own_write": filepath.Join(node.ToolDir, "server.mjs"),
			"own_home":  filepath.Join(ownHome, "written"),
		},
		"adds":  map[string]string{"own_add": filepath.Join(node.ToolDir, "added.txt")},
		"hosts": []string{"unlisted.example.net"},
	}
	got, err := startTool(t, s, nodeF, args)
	if err != nil {
		t.Fatalf("start probe-node: %v", err)
	}
	t.Logf("probe-node under srt: %v", got)
	mustOK := []string{"own_code", "own_home"}
	if got["own_lib"] != "ok" {
		t.Errorf("node own_lib (a second file of the tool): want ok, got %q", got["own_lib"])
	}
	mustDenied := []string{"own_write", "own_add", "agents_md", "database", "secrets", "other_tool", "other_home", "host:unlisted.example.net"}
	for _, k := range mustOK {
		if got[k] != "ok" {
			t.Errorf("node %s: want ok, got %q", k, got[k])
		}
	}
	for _, k := range mustDenied {
		if got[k] == "ok" {
			t.Errorf("node %s: the sandbox let it through", k)
		}
	}

	// The python tool, the same questions, with its own folder and home.
	pyHome := filepath.Join(s.cfg.StateDir, "mcp-home", upstream.HomeName(py.ID, py.ToolDir))
	pyArgs := map[string]any{
		"reads": map[string]string{
			"own_code":   filepath.Join(py.ToolDir, "server.py"),
			"agents_md":  filepath.Join(root, agentsFolderName, "live-tools", "agent.md"),
			"database":   dbPath,
			"secrets":    secrets,
			"other_tool": filepath.Join(node.ToolDir, "server.mjs"),
			"other_home": filepath.Join(ownHome, "written"),
		},
		"writes": map[string]string{"own_write": filepath.Join(py.ToolDir, "server.py"), "own_home": filepath.Join(pyHome, "written")},
		"adds":   map[string]string{"own_add": filepath.Join(py.ToolDir, "added.txt")},
		"hosts":  []string{"unlisted.example.net"},
	}
	gotPy, err := startTool(t, s, pyF, pyArgs)
	if err != nil {
		t.Fatalf("start probe-python: %v", err)
	}
	for _, k := range mustOK {
		if gotPy[k] != "ok" {
			t.Errorf("python %s: want ok, got %q", k, gotPy[k])
		}
	}
	for _, k := range mustDenied {
		if gotPy[k] == "ok" {
			t.Errorf("python %s: the sandbox let it through", k)
		}
	}

	t.Logf("probe-python under srt: %v", gotPy)
	// One byte changed in a stored file: the tool does not start.
	file := filepath.Join(node.ToolDir, "server.mjs")
	orig, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	changed := append([]byte{}, orig...)
	changed[0] ^= 1
	if err := os.WriteFile(file, changed, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := startTool(t, s, nodeF, args); err == nil || !strings.Contains(err.Error(), "tool_changed") {
		t.Fatalf("a changed byte: want tool_changed, got %v", err)
	}
	if err := os.WriteFile(file, orig, 0o400); err != nil {
		t.Fatal(err)
	}

	// A file added to the stored folder: the tool does not start.
	dir := node.ToolDir
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(dir, "extra.mjs")
	if err := os.WriteFile(extra, []byte("// added\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	if _, err := startTool(t, s, nodeF, args); err == nil || !strings.Contains(err.Error(), "tool_changed") {
		t.Fatalf("an added file: want tool_changed, got %v", err)
	}
}
