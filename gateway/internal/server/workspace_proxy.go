package server

// The productivity workspace's MCP proxy and its agent files (D-139, D-146, FR-53, FR-54, FR-55).
// The workspace agent gets one MCP server: the gateway's proxy, on loopback, with a per-session
// token. The proxy holds the upstream servers from the gateway's own list, with their secrets; the
// agent never sees a URL, a command or a secret. The overlay that the agent reads is written here at
// start, outside every path the sandbox may write, and omp is refused unless it is 19.x.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/harness"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/overlay"
	"acpcode/gateway/internal/proxy"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/toolrules"
	"acpcode/gateway/internal/upstream"
)

// proxyServerName is the name the agent sees the proxy under. omp names its tools mcp__gw_<tool>.
const proxyServerName = "gw"

// sessionMode is the proxy mode of an ordinary coding session (proxy.MintMode).
const sessionMode = toolrules.ModeSession

var (
	errWorkspaceProxy = errors.New("the productivity proxy is not running")
	// ompVersion accepts the 19.x line only (D-146). The overlay is not safe on 18.
	// omp 19.8.11 prints "omp/19.8.11".
	ompVersion = regexp.MustCompile(`^(?:omp[/ ])?v?19\.\d+\.\d+$`)
)

// workspaceMCP is the proxy and the state around it: the session keys, and one upstream slot per
// gateway server. Its lock never nests inside a projectAgent lock's callee that takes a.mu.
type workspaceMCP struct {
	s     *Server
	proxy *proxy.Proxy
	url   string

	mu     sync.Mutex
	keys   map[string]string        // session id -> the proxy's key for the session
	owners map[string]*projectAgent // every key that has a token -> the agent process that holds it
	slots  map[string]*upstreamSlot // gateway server id -> its client
	// heldSession is the session and project of each key that has held a call, for the result hook
	// (proxy_hold.go). It is forgotten with the key.
	heldSession map[string]heldRef
}

// startWorkspaceMCP listens on the configured loopback port. It runs only when the productivity block
// is present, so without the block no port opens (D-138). A port that cannot be taken is audited and
// leaves the proxy off, so the workspace agent does not start; the gateway still starts.
func (s *Server) startWorkspaceMCP() error {
	// The productivity block always configures the proxy (its port may be 0, an ephemeral one in tests).
	port := s.proxyPort()
	if s.cfg.Productivity == nil && port == 0 {
		return nil
	}
	w := &workspaceMCP{s: s, keys: map[string]string{}, owners: map[string]*projectAgent{}, slots: map[string]*upstreamSlot{}, heldSession: map[string]heldRef{}}
	w.proxy = proxy.New(storeCatalogue{st: s.store}, proxy.Options{Audit: w.audit, Gate: heldGate{w: w}, Queue: runQueue{s: s}, Result: w.heldResult})
	url, err := w.proxy.Start(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		// The gateway keeps serving its other projects. Without the proxy no workspace agent starts
		// (workspaceAgentFiles refuses), and no session gets an MCP server.
		s.audit.Log("workspace_proxy_failed", audit.Fields{Reason: "listen"})
		return nil
	}
	// The proxy listens on 127.0.0.1, but the agent is given the name: an srt MCP URL must say
	// localhost (D-122), and loopbackHost accepts it as the Host header.
	w.url = strings.Replace(url, "http://127.0.0.1:", "http://localhost:", 1)
	s.wsMCP = w
	return nil
}

// closeWorkspaceMCP stops the proxy and every upstream client.
func (s *Server) closeWorkspaceMCP() {
	w := s.wsMCP
	if w == nil {
		return
	}
	_ = w.proxy.Close()
	w.mu.Lock()
	slots := w.slots
	w.slots = map[string]*upstreamSlot{}
	w.keys = map[string]string{}
	w.owners = map[string]*projectAgent{}
	w.mu.Unlock()
	for _, sl := range slots {
		sl.mu.Lock()
		sl.fp = "" // a call still in flight must not connect again
		sl.drop()
		sl.mu.Unlock()
	}
}

// audit writes a proxy event with the server and tool names only (never arguments or results).
func (w *workspaceMCP) audit(event, serverName, toolName string) {
	reason := serverName
	if toolName != "" {
		reason += "/" + toolName
	}
	w.s.audit.Log(event, audit.Fields{Reason: reason})
}

// storeCatalogue gives the proxy the owner's reviewed rules for one server's tools.
type storeCatalogue struct{ st *store.Store }

func (c storeCatalogue) Rules(ctx context.Context, serverID string) (map[string]toolrules.Tool, error) {
	list, err := c.st.ListTools(ctx, serverID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]toolrules.Tool, len(list))
	for _, t := range list {
		out[t.Name] = toolrules.Tool{
			ServerID: serverID, Name: t.Name, Class: toolrules.Class(t.Class), Rule: toolrules.Rule(t.Rule),
			Reversible: t.Reversible, SchemaHash: t.SchemaHash, ReviewedHash: t.ReviewedHash, OwnerOff: t.OwnerOff,
		}
	}
	return out, nil
}

// upstreamSlot is one gateway server's client. It is made on first use and dropped after an error,
// so the next call makes a new one (a timed-out or dead server is recreated). Its entry and secrets
// come from the gateway's list only; fp tells when the list changed under it.
type upstreamSlot struct {
	w       *workspaceMCP
	entry   mcpservers.Entry
	secrets mcpservers.Secrets
	fp      string

	mu     sync.Mutex // serialises use of client
	client *mcpclient.Client
}

// conn returns the initialised client, making it if needed. It must be called with sl.mu held.
func (sl *upstreamSlot) conn(ctx context.Context) (*mcpclient.Client, error) {
	// A session minted earlier still holds this slot. If the entry or its secrets were changed or
	// removed since, it must not be reached with the old ones: fail closed until the next mint.
	found, _, err := sl.w.s.library().Resolve([]string{sl.entry.ID})
	if err != nil || len(found) != 1 || proxyFingerprint(found[0]) != sl.fp {
		sl.drop()
		return nil, errors.New("the server is no longer configured as it was")
	}
	if sl.client != nil {
		return sl.client, nil
	}
	if sl.entry.Transport == "stdio" {
		srtLaunchGate() // srt starts are spaced, as the agents' are (runner_srt.go)
	}
	c, err := upstream.Connect(sl.entry, sl.secrets, sl.w.upstreamOptions())
	if err != nil {
		return nil, err
	}
	if err := c.Initialize(ctx); err != nil {
		_ = c.Close()
		return nil, err
	}
	sl.client = c
	return c, nil
}

// drop closes the client, if any. It must be called with sl.mu held.
func (sl *upstreamSlot) drop() {
	if sl.client != nil {
		_ = sl.client.Close()
		sl.client = nil
	}
}

func (sl *upstreamSlot) Tools(ctx context.Context) ([]mcpclient.Tool, error) {
	sl.mu.Lock()
	defer sl.mu.Unlock()
	c, err := sl.conn(ctx)
	if err != nil {
		return nil, err
	}
	tools, err := c.ListTools(ctx)
	if err != nil {
		sl.drop()
		return nil, err
	}
	return tools, nil
}

func (sl *upstreamSlot) Call(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	sl.mu.Lock()
	defer sl.mu.Unlock()
	c, err := sl.conn(ctx)
	if err != nil {
		return nil, err
	}
	res, err := c.Call(ctx, name, args)
	if err != nil {
		sl.drop()
		return nil, err
	}
	return res, nil
}

// upstreamOptions are the sandbox settings for a stdio server (the same as the MCP admin command).
func (w *workspaceMCP) upstreamOptions() upstream.Options { return w.s.upstreamOptions() }

// upstreamOptions is the same sandbox for any stdio server of the gateway's list (the workspace proxy
// and the health checks).
func (s *Server) upstreamOptions() upstream.Options {
	cfg := s.cfg
	deny := append([]string{}, cfg.Roots...)
	if cfg.Productivity != nil {
		deny = append(deny, cfg.Productivity.Workspace)
	}
	sb := cfg.SandboxRunner()
	return upstream.Options{StateDir: cfg.StateDir, Srt: sb.SRT, AllowRead: sb.AllowRead, DenyRoots: deny}
}

// proxyFingerprint covers an entry and its secrets, so a change to either makes a new client.
func proxyFingerprint(f mcpservers.Full) string {
	data, _ := json.Marshal(struct {
		E mcpservers.Entry
		S mcpservers.Secrets
	}{f.Entry, f.Secrets})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// servers resolves a session's gateway server ids against the list and returns the servers and the
// ids that were found. A missing id is audited by id and never fails the session (D-107). Clients of
// entries that changed or left the list are closed.
func (w *workspaceMCP) servers(ids []string) ([]proxy.Server, []string) {
	found, missing, err := w.s.library().Resolve(ids)
	if err != nil {
		w.s.audit.Log("store_error", audit.Fields{Reason: "mcp_list"})
		return nil, nil
	}
	for _, id := range missing {
		w.s.audit.Log("mcp_missing", audit.Fields{Reason: "id=" + id})
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]proxy.Server, 0, len(found))
	kept := make([]string, 0, len(found))
	for _, f := range found {
		fp := proxyFingerprint(f)
		sl := w.slots[f.Entry.ID]
		if sl == nil || sl.fp != fp {
			if sl != nil {
				go sl.closeWhenIdle()
			}
			sl = &upstreamSlot{w: w, entry: f.Entry, secrets: f.Secrets, fp: fp}
			w.slots[f.Entry.ID] = sl
		}
		out = append(out, proxy.Server{ID: f.Entry.ID, Name: f.Entry.Name, Upstream: sl})
		kept = append(kept, f.Entry.ID)
	}
	return out, kept
}

// closeWhenIdle drops a slot's client once no call holds it.
func (sl *upstreamSlot) closeWhenIdle() {
	sl.mu.Lock()
	sl.drop()
	sl.mu.Unlock()
}

// workspaceServers is servers with the own list in front, for a workspace session or run. The own
// list is not a library entry, so it is never looked up, and it is not kept with the session: a load
// adds it again (D-180). Coding sessions never get it.
func (w *workspaceMCP) workspaceServers(ids []string) ([]proxy.Server, []string) {
	servers, kept := w.servers(ids)
	for i := range servers {
		servers[i].Name = workspaceName(servers[i].Name)
	}
	own := proxy.Server{ID: ownServerID, Name: ownServerID, Upstream: ownUpstream{s: w.s}}
	return append([]proxy.Server{own}, servers...), kept
}

// workspaceName is the name a library server goes by next to the own list. A server added before
// "gateway" was reserved would share its tool names, and the proxy then lists nothing at all. The
// name given here starts with a space, which no library server's name can (D-180).
func workspaceName(name string) string {
	if name == ownServerID {
		return " " + ownServerID + " (yours)"
	}
	return name
}

// newKey is a random proxy key for a session that has no id yet.
func (w *workspaceMCP) newKey() string {
	raw := make([]byte, 16)
	if _, err := io.ReadFull(w.s.rand, raw); err != nil {
		panic("workspace proxy: no randomness") // no key can be made without it
	}
	return hex.EncodeToString(raw)
}

// mint gives the key a token for the servers its ids name, and returns the token and the ids that
// were found. A key that already had a token loses it (proxy.Mint). a is the agent that will hold it.
func (w *workspaceMCP) mint(a *projectAgent, key string, ids []string) (string, []string) {
	servers, kept := w.workspaceServers(ids)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.owners[key] = a
	return w.proxy.Mint(key, servers), kept
}

// mintAskWrites is mint for a session whose writes are held (proxy.MintAskWrites).
func (w *workspaceMCP) mintAskWrites(a *projectAgent, key string, ids []string) (string, []string) {
	servers, kept := w.workspaceServers(ids)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.owners[key] = a
	return w.proxy.MintAskWrites(key, servers), kept
}

// askWritesMetaKey in a session/new's _meta asks for a session whose writes are held. Anyone may set
// it, since it only tightens. It never reaches the agent.
const askWritesMetaKey = "acpcode/askWrites"

// takeAskWrites removes the key from _meta and reports whether it was true.
func takeAskWrites(params *jsonv.Value) bool {
	meta := params.Get("_meta")
	if meta == nil || meta.Kind != jsonv.Object {
		return false
	}
	v, ok := meta.Obj[askWritesMetaKey]
	if !ok {
		return false
	}
	delete(meta.Obj, askWritesMetaKey)
	keys := meta.Keys[:0]
	for _, k := range meta.Keys {
		if k != askWritesMetaKey {
			keys = append(keys, k)
		}
	}
	meta.Keys = keys
	return v.Kind == jsonv.Bool && v.B
}

// bindSession binds an accepted session/new's key, and stores the held-writes mark. A mark that
// cannot be stored ends the session's token: a later load could not tell it must hold.
func (s *Server) bindSession(sid, key string) {
	s.wsMCP.bind(sid, key)
	if !s.wsMCP.proxy.AsksWrites(key) {
		return
	}
	if err := s.store.MarkAskSession(context.Background(), sid); err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "ask_session"})
		s.wsMCP.revoke(sid)
	}
}

// keyFor is the proxy key of a session, made and kept on first use.
func (w *workspaceMCP) keyFor(sid string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if k := w.keys[sid]; k != "" {
		return k
	}
	k := w.newKey()
	w.keys[sid] = k
	return k
}

// bind records that a session's key is the one the agent accepted for it. A key the session had
// before ends, so no token is left that nothing can revoke.
func (w *workspaceMCP) bind(sid, key string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if old := w.keys[sid]; old != "" && old != key {
		w.endLocked(old)
	}
	w.keys[sid] = key
}

// revoke ends a session's access: its token is refused from now on (FR-54).
func (w *workspaceMCP) revoke(sid string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if key := w.keys[sid]; key != "" {
		w.endLocked(key)
	}
}

// revokeKey ends a key that no session took, for example after the agent refused session/new.
func (w *workspaceMCP) revokeKey(key string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.endLocked(key)
}

// revokeAgent ends every token an agent process holds: its live sessions, and also a session/new or
// a load that was still waiting, or a load it refused.
func (w *workspaceMCP) revokeAgent(a *projectAgent) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for key, owner := range w.owners {
		if owner == a {
			w.endLocked(key)
		}
	}
}

// endLocked revokes a key and forgets it. It must be called with w.mu held.
func (w *workspaceMCP) endLocked(key string) {
	w.proxy.Revoke(key)
	delete(w.owners, key)
	delete(w.heldSession, key)
	for sid, k := range w.keys {
		if k == key {
			delete(w.keys, sid)
		}
	}
}

// gatewayEntry is the one mcpServers entry a workspace session receives (FR-53): the proxy, with
// its token in the Authorization header.
func gatewayEntry(url, token string) *jsonv.Value {
	o := jsonv.Obj()
	o.Set("name", jsonv.Str(proxyServerName))
	o.Set("type", jsonv.Str("http"))
	o.Set("url", jsonv.Str(url))
	o.Set("headers", pairsJSON([]mcpservers.Pair{{Name: "Authorization", Value: "Bearer " + token}}))
	return &jsonv.Value{Kind: jsonv.Array, Arr: []*jsonv.Value{o}}
}

// emptyList is an mcpServers value with no entries.
func emptyList() *jsonv.Value { return &jsonv.Value{Kind: jsonv.Array, Arr: []*jsonv.Value{}} }

// workspaceMCPForRequest sets the mcpServers of a workspace request (FR-53, D-139). A session/new
// takes its ids from _meta or the defaults and gets a new token; the key is handed to the caller
// (a.wsKey) and bound to the session once the agent accepts it. Any other request takes the set the
// session stored. With no proxy there is no MCP server at all, and the agent does not start (the
// start checks the proxy, workspaceAgentFiles).
func (s *Server) workspaceMCPForRequest(a *projectAgent, method, sid string, params *jsonv.Value) ([]string, bool) {
	var run *runLaunch
	var draft *draftState
	if method == "session/new" {
		run = s.takeRunMarker(params)     // a routine run's session/new (routine_runs.go); the marker never reaches the agent
		draft = s.takeDraftMarker(params) // a routine draft's session/new (routine_draft.go)
	}
	if draft != nil && s.wsMCP != nil {
		return s.draftSessionMCP(a, draft, params)
	}
	if s.wsMCP == nil {
		if method == "session/new" {
			dropEnabledIDs(params)
		}
		params.Set("mcpServers", emptyList())
		return nil, false
	}
	if method != "session/new" {
		params.Set("mcpServers", s.workspaceLoadList(a, sid))
		return nil, false
	}
	if run != nil {
		return s.runSessionMCP(a, run, params)
	}
	given, ok := enabledIDsValue(params)
	var want []string
	if ok {
		want, _ = mcpIDsValue(given)
	} else {
		want = s.defaultMCPIDs(a)
	}
	dropEnabledIDs(params)
	key := s.wsMCP.newKey()
	var token string
	var kept []string
	if takeAskWrites(params) {
		token, kept = s.wsMCP.mintAskWrites(a, key, want)
	} else {
		token, kept = s.wsMCP.mint(a, key, want)
	}
	a.wsKey = key
	params.Set("mcpServers", gatewayEntry(s.wsMCP.url, token))
	return kept, true
}

// workspaceLoadList is the mcpServers a workspace session's load carries: a new token for the
// session's stored set. It is also the gateway's own load after an idle stop or a restart.
func (s *Server) workspaceLoadList(a *projectAgent, sid string) *jsonv.Value {
	if s.wsMCP == nil {
		return emptyList()
	}
	// A draft's session gets no tools when it is loaded again: its one tool was for its own draft.
	if s.isDraftSession(sid) {
		s.wsMCP.revoke(sid)
		return emptyList()
	}
	// A routine run's session is never loaded with tools: a load would otherwise give it a session
	// token, which holds calls for the owner and runs them (a rehearsal would then write). The token
	// it had is ended too. Unknown means no tools.
	if run, err := s.store.IsRunSession(context.Background(), sid); err != nil || run {
		if err != nil {
			s.audit.Log("store_error", audit.Fields{Reason: "run_session"})
		}
		s.wsMCP.revoke(sid)
		return emptyList()
	}
	ids, err := s.store.SessionMCP(context.Background(), sid)
	if err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "session_mcp"})
		ids = nil
	}
	ask, err := s.store.IsAskSession(context.Background(), sid)
	if err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "ask_session"})
		s.wsMCP.revoke(sid)
		return emptyList()
	}
	var token string
	if ask {
		token, _ = s.wsMCP.mintAskWrites(a, s.wsMCP.keyFor(sid), ids)
	} else {
		token, _ = s.wsMCP.mint(a, s.wsMCP.keyFor(sid), ids)
	}
	return gatewayEntry(s.wsMCP.url, token)
}

// workspaceAgentFiles runs before a workspace agent starts (srtRunner.start). It refuses any omp that
// is not 19.x, writes the overlay for the runner and returns the agent's whole command and the one
// file the sandbox may read. The command names omp by the absolute path whose version was checked, so
// the PATH inside the sandbox cannot pick another one. Any failure stops the start (D-146).
func (s *Server) workspaceAgentFiles(p store.Project) ([]string, []string, error) {
	pc := s.cfg.Productivity
	if pc == nil || s.wsMCP == nil {
		return nil, nil, errWorkspaceProxy
	}
	a, err := agentFor(s.cfg, p)
	if err != nil {
		return nil, nil, err
	}
	if s.harnessOfRunner(p.Runner) == harness.Claude {
		// Claude Code takes no overlay and no omp version: its options come with each session request
		// (FR-103), and a start is allowed only with a proved probe (workspaceStartRefusal).
		return a.Command, nil, nil
	}
	omp, err := s.resolveOmp(a.Command[0])
	if err != nil {
		return nil, nil, err
	}
	if err := checkOmpVersion(omp); err != nil {
		return nil, nil, err
	}
	shell := p.Runner == pc.ShellRunner
	names, err := s.workspaceProxyNames()
	if err != nil {
		return nil, nil, errors.New("the tool rules cannot be read")
	}
	// A routine run's note tool, for both runners: without it omp would ask before every note.
	names = noteOverlayNames(names)
	if !shell {
		names = draftOverlayNames(names) // the routine draft's tool, for the runner without shell (routine_draft.go)
	}
	content, err := overlay.Content(shell, names)
	if err != nil {
		return nil, nil, err
	}
	dir := filepath.Join(s.cfg.StateDir, "overlays", p.Runner)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, errors.New("the overlay folder cannot be made")
	}
	path, err := overlay.Write(dir, content)
	if err != nil {
		return nil, nil, errors.New("the overlay cannot be written")
	}
	argv := append([]string{omp}, a.Command[1:]...)
	return append(argv, overlay.Args(shell, path)...), []string{path}, nil
}

// workspaceProxyNames are the names the overlay allows: each tool of every gateway server that is
// not off, reviewed or not, so omp never asks on its own about a tool the proxy lists. The proxy
// decides on every call whether it runs, is held for the owner or is queued (D-141, D-178).
func (s *Server) workspaceProxyNames() ([]string, error) {
	ctx := context.Background()
	entries, err := s.library().Entries()
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		tools, err := s.store.ListTools(ctx, e.ID)
		if err != nil {
			return nil, err
		}
		for _, t := range tools {
			if toolrules.Effective(toRulesTool(t), "") != toolrules.RuleOff {
				names = append(names, toolrules.ProxyName(workspaceName(e.Name), t.Name))
			}
		}
	}
	// The own list's tools are named the same way, so the overlay allows them like any gateway tool (D-180).
	own, err := s.store.ListTools(ctx, ownServerID)
	if err != nil {
		return nil, err
	}
	for _, t := range own {
		if toolrules.Effective(toRulesTool(t), "") != toolrules.RuleOff {
			names = append(names, toolrules.ProxyName(ownServerID, t.Name))
		}
	}
	return names, nil
}

// resolveOmp turns the runner's command into an absolute path, on the gateway's PATH, and refuses one
// that an agent could replace (in a project root or the state folder).
func (s *Server) resolveOmp(command string) (string, error) {
	refused := errors.New("the omp runner must be installed outside the project roots and the state folder")
	path, err := exec.LookPath(command)
	if err != nil || !filepath.IsAbs(path) {
		return "", errors.New("the omp runner was not found")
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", errors.New("the omp runner was not found")
	}
	for _, dir := range append([]string{s.cfg.StateDir}, s.cfg.Roots...) {
		if dir != "" && (folderHolds(dir, path) || folderHolds(dir, real)) {
			return "", refused
		}
	}
	return path, nil
}

// checkOmpVersion runs the command with --version and accepts only 19.x. Its output is never
// printed: a wrong or odd answer is refused with a fixed text.
func checkOmpVersion(command string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, command, "--version")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	cmd.Dir = "/" // bun reads a bunfig.toml from its working directory
	cmd.WaitDelay = time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return errors.New("the omp runner did not answer --version")
	}
	if !ompVersion.Match(bytes.TrimSpace(out.Bytes())) {
		return errors.New("the omp runner must be version 19.x (the overlay is not safe on another version)")
	}
	return nil
}
