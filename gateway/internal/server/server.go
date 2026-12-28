// Package server is the HTTP server with admission control before the WebSocket upgrade, and the
// router between authenticated sockets and one agent per project (ARCHITECTURE 2.1 to 2.3, D-025).
package server

import (
	"context"
	"crypto/rand"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/connector"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/store"
)

const killGrace = 2 * time.Second

// Version is the gateway version reported in initialize (D-026).
const Version = "0.3.0-dev"

// extensions lists the _acpcode/* method groups this gateway serves (D-026).
var extensions = []string{"projects", "sessions", "approvals", "git", "push", "files2", "mcpAdmin", "tail"}

//go:embed default-initialize.json
var defaultInitialize []byte // Bob 2.0.9's initialize result (F-11), until an agent has started

// Server is one gateway.
type Server struct {
	proposing  sync.Mutex  // one source proposal at a time (sources.go)
	mappingMu  sync.Mutex  // one change of the source mappings at a time (sources.go)
	uploads    uploadLocks // one upload in flight per project (D-115)
	cfg        *config.Config
	audit      *audit.Logger
	store      *store.Store
	runner     runner            // the default runner (D-125)
	runners    map[string]runner // every other runner, by id (D-167)
	rand       io.Reader
	limiter    *failureLimiter
	roots      []string
	workingDir string // realpath of the default folder (working_dir.go); empty until EnsureWorkingDir
	http       *http.Server
	conns      atomic.Int64
	// connector is the remote connector's listener (D-095). Disabled by default: no listener starts.
	connector *connector.Connector
	// wsMCP is the productivity workspace's MCP proxy (workspace_proxy.go). Nil without the block.
	wsMCP *workspaceMCP
	plans planLimiter // the starts of _acpcode/productivity/plan (plan.go)
	// runs says which proxy keys belong to a routine run (routine_api.go).
	runs runRegistry
	// launches holds the run sessions being started, and sched is the routine scheduler (routine_runs.go,
	// scheduler.go). sched is nil without the productivity block.
	launches runLaunches
	sched    *scheduler

	mu          sync.Mutex
	perIdentity map[string]int64 // open sockets per identity
	clients     map[*client]struct{}
	agents      map[string]*projectAgent // by agent key: the project id for its own runner, id@runner for another (agents.go)
	agentSlots  int64                    // starting, running or stopping agents, across every project and runner

	pstMu   sync.Mutex            // guards pstates
	pstates map[string]*projState // the agent state of each project, aggregated over its agents (projectstate.go)

	permMu  sync.Mutex
	perms   map[string]*permission // gateway permission id -> agent request
	closing map[string]string      // approvals taken but not yet recorded: id -> who closed them
	permSeq int64
	elics   map[string]*elicitation // elicitations relayed to phones (FR-44), by gateway id; guarded by permMu

	capsMu sync.Mutex
	caps   map[string][]byte // the agent's last initialize result, by runner id (guarded by capsMu)

	evMu sync.Mutex                           // held while an event is logged and delivered (subscribe.go)
	subs map[string]map[*client]*subscription // session id -> socket -> subscription

	push       *pushDelivery // APNs delivery; nil when the push block is absent (push_deliver.go)
	pushCtx    context.Context
	pushCancel context.CancelFunc
	syncCtx    context.Context // ends the background catalogue listings at shutdown (D-168)
	syncMu     sync.Mutex      // guards the start of a listing against Shutdown's wait
	syncWG     sync.WaitGroup  // the listings still running
	syncStop   context.CancelFunc

	agenda      *refresher // the productivity cache and act records (agenda_api.go)
	agendaOnce  sync.Once
	health      *healthChecker // the MCP server health checks (source_health.go)
	healthOnce  sync.Once
	chg         *changeNotifier // the productivity changed notice (productivity_changed.go)
	changesOnce sync.Once

	snaps          turnSnapshots // turn snapshots in progress (snapshot.go)
	snapHashes     snapshotCache // file hashes for the start snapshot (snapshot_cache.go)
	lastEventSweep time.Time     // when the event retention sweep last ran (event_retention.go)
	// delMu guards deleting, the sessions being deleted (delete_mark.go). It is a leaf lock: nothing
	// else is taken while it is held.
	delMu    sync.Mutex
	deleting map[string]bool
	gits     gitStates  // the last git/status of each project: the diff allow-list (git.go)
	watches  gitWatches // projects whose git status is being watched (watch.go)

	draft draftMgr // the routine draft in progress and its maps (routine_draft.go)

	// pair is the window a `pair` command opens and the /pair sockets it serves (pair.go, pair_control.go).
	pair pairManager
	// ctlLn is the control socket the `pair` command talks to (control.sock), and ctlStop removes it.
	ctlLn   net.Listener
	ctlStop func()

	revokedMu sync.Mutex      // guards revoked
	tokenMu   sync.RWMutex    // guards tokens
	devicesMu sync.Mutex      // one change to the device list at a time (devices.go)
	tokens    []config.Token  // the phones that may connect (devices.go)
	revoked   map[string]bool // token ids refused at every upgrade and request (token_revoke.go)
}

func New(cfg *config.Config, logger *audit.Logger, db *store.Store) *Server {
	s := &Server{
		cfg:    cfg,
		tokens: cfg.Tokens,
		audit:  logger,
		store:  db,
		rand:   rand.Reader,
		limiter: newFailureLimiter(int(cfg.Limits.AuthFailuresPerWindow),
			time.Duration(cfg.Limits.AuthWindowSeconds)*time.Second,
			time.Duration(cfg.Limits.LockoutSeconds)*time.Second),
		roots:       resolveRoots(cfg.Roots),
		perIdentity: map[string]int64{},
		clients:     map[*client]struct{}{},
		agents:      map[string]*projectAgent{},
		perms:       map[string]*permission{},
		closing:     map[string]string{},
		elics:       map[string]*elicitation{},
		subs:        map[string]map[*client]*subscription{},
		caps:        map[string][]byte{},
	}
	s.runner, s.runners = buildRunners(cfg, rand.Reader) // one implementation per runner id (D-167)
	s.initApprovals()
	s.initDrafts()  // a draft session left by a restart is removed (routine_draft.go)
	s.wireRunners() // the overlay and the omp version check (D-146) for every srt runner
	s.connector = connector.New(connector.Options{
		Config: cfg.Connector, StateDir: cfg.StateDir, Version: Version, Audit: logger,
		Projects: func(ctx context.Context) ([]string, error) {
			ps, err := db.Projects(ctx)
			ids := make([]string, 0, len(ps))
			for _, p := range ps {
				ids = append(ids, p.ID)
			}
			return ids, err
		},
		SessionProject: db.SessionProject,
		Gateway:        &connectorBridge{s: s}, // the connector tools' reads and prompts (D-096)
	})
	s.pushCtx, s.pushCancel = context.WithCancel(context.Background())
	s.syncCtx, s.syncStop = context.WithCancel(context.Background())
	for _, a := range cfg.Runners {
		if data, err := os.ReadFile(s.capsPath(a.ID)); err == nil {
			if v, err := jsonv.Parse(data); err == nil && v.Kind == jsonv.Object {
				s.caps[a.ID] = data
			}
		}
	}
	s.http = &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
		MaxHeaderBytes:    16 * 1024,
	}
	// A secrets-file name that envPassthrough does not list is ignored; say so, by name only (PLAN 4.2).
	for _, name := range cfg.SecretsIgnored {
		s.audit.Log("secret_ignored", audit.Fields{Reason: name})
	}
	return s
}

// Listen binds the configured loopback address.
func (s *Server) Listen() (net.Listener, error) {
	if err := s.ensureWorkspace(context.Background()); err != nil { // the productivity workspace (workspace.go)
		return nil, err
	}
	if err := s.startWorkspaceMCP(); err != nil { // the workspace's MCP proxy, when the block is present (workspace_proxy.go)
		return nil, err
	}
	if s.cfg.Productivity != nil { // the own task list's tools in the catalogue (own_tasks.go, D-180)
		if err := s.ensureOwnTools(context.Background()); err != nil {
			return nil, err
		}
	}
	s.startAgenda()        // the productivity cache refresh timer (agenda_api.go)
	s.startHealth()        // the MCP server health checks (source_health.go)
	s.startProposalSweep() // stored proposals: recovery at start, then expiry (proposals.go, executor.go)
	s.startRetention()     // run sessions and cached items of removed servers (retention.go)
	s.openControl()        // the `pair` command's socket (pair_control.go)
	ln, err := net.Listen("tcp", net.JoinHostPort(s.cfg.ListenHost, strconv.Itoa(s.cfg.ListenPort)))
	if err != nil {
		s.closeControl()
		s.stopHealth()
		s.closeWorkspaceMCP()
		return nil, err
	}
	if err := s.connector.Listen(); err != nil { // the connector listener, when enabled (D-095)
		_ = ln.Close()
		s.closeControl()
		s.stopHealth()
		s.closeWorkspaceMCP()
		return nil, err
	}
	return ln, nil
}

func (s *Server) Serve(ln net.Listener) error {
	s.startScheduler()  // routine runs: recovery, then the 30 s poll (scheduler.go); no-op without the block
	s.connector.Start() // no-op unless the connector is enabled
	if s.ctlLn != nil {
		go s.serveControl(s.ctlLn)
	}
	return s.http.Serve(ln)
}

// Shutdown stops accepting, drops every socket, and stops every agent and waits for it to exit
// (up to the kill grace), so no agent outlives the gateway by more than that.
func (s *Server) Shutdown() {
	s.pushCancel()
	if s.syncStop != nil {
		s.stopCatalogueSync() // background catalogue listings stop with the gateway (D-168)
	}
	s.connector.Close()
	s.endPairing()   // an open pairing window ends with the gateway (pair_control.go)
	s.closeControl() // the socket goes, and the next gateway may make its own
	s.stopHealth()
	s.stopAgenda() // before the upstream clients close
	s.closeWorkspaceMCP()
	_ = s.http.Close()
	s.mu.Lock()
	clients := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	agents := make([]*projectAgent, 0, len(s.agents))
	for _, a := range s.agents {
		agents = append(agents, a)
	}
	s.mu.Unlock()
	for _, c := range clients {
		_ = c.ws.CloseNow()
	}
	var wg sync.WaitGroup
	for _, a := range agents {
		a.mu.Lock()
		proc := a.proc
		a.mu.Unlock()
		if proc == nil {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.stop(proc)
			select {
			case <-proc.exited:
			case <-time.After(killGrace + time.Second):
			}
		}()
	}
	wg.Wait()
}

func (s *Server) takeAgentSlot() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agentSlots >= s.cfg.Limits.MaxAgentsTotal {
		return false
	}
	s.agentSlots++
	return true
}

func (s *Server) releaseAgentSlot() {
	s.mu.Lock()
	s.agentSlots--
	s.mu.Unlock()
}

// capsPath is where a runner's initialize result is kept. The default runner keeps the name it
// had before multi-runner, so an existing cache still loads.
func (s *Server) capsPath(runnerID string) string {
	if runnerID == s.cfg.DefaultRunner {
		return filepath.Join(s.cfg.StateDir, "agent-initialize.json")
	}
	return filepath.Join(s.cfg.StateDir, "agent-initialize-"+runnerID+".json")
}

// captureCapabilities keeps a runner's agent initialize result. The phone's initialize gets the
// default runner's result (initializeResult).
func (s *Server) captureCapabilities(runnerID string, result *jsonv.Value) {
	data := result.Marshal()
	s.capsMu.Lock()
	s.caps[runnerID] = data
	s.capsMu.Unlock()
	path := s.capsPath(runnerID)
	tmp := path + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
}

// nameFallbackAgent renames the built-in initialize result for the default runner, until that runner
// has started once and its own result is cached. The built-in result is Bob's, so without this a
// fresh gateway running another agent would show "Bob" in the app. The runner's configured id and
// name stand in for the agent's name and title; no version is claimed.
func (s *Server) nameFallbackAgent(v *jsonv.Value) {
	info := v.Get("agentInfo")
	if info == nil || info.Kind != jsonv.Object {
		return
	}
	name, title := s.cfg.DefaultRunner, s.cfg.DefaultRunner
	for _, a := range s.cfg.Runners {
		if a.ID == s.cfg.DefaultRunner {
			if a.Name != "" {
				title = a.Name
			}
			break
		}
	}
	info.Set("name", jsonv.Str(name))
	info.Set("title", jsonv.Str(title))
	info.Set("version", jsonv.Str(""))
}

// initializeResult is the gateway's answer to a phone's initialize: the agent's capabilities plus
// _meta["acpcode/gateway"] (D-026). The phone's initialize never reaches an agent.
func (s *Server) initializeResult() *jsonv.Value {
	s.capsMu.Lock()
	data := s.caps[s.cfg.DefaultRunner]
	s.capsMu.Unlock()
	v, err := jsonv.Parse(data)
	if err != nil || v.Kind != jsonv.Object {
		v, _ = jsonv.Parse(defaultInitialize)
		s.nameFallbackAgent(v)
	}
	exts := &jsonv.Value{Kind: jsonv.Array}
	for _, e := range extensions {
		exts.Arr = append(exts.Arr, jsonv.Str(e))
	}
	if s.proxyConfigured() { // D-178: the one-choice tool rules work with or without the productivity block
		exts.Arr = append(exts.Arr, jsonv.Str("toolChoice"))
	}
	if s.cfg.Productivity != nil { // plan 5.2: the productivity methods exist only with the block
		exts.Arr = append(exts.Arr, jsonv.Str("productivity"), jsonv.Str("builder")) // builder: D-165
	}
	gw := jsonv.Obj()
	gw.Set("version", jsonv.Str(Version))
	gw.Set("extensions", exts)
	gw.Set("productivity", jsonv.Str(s.productivityState())) // productivity-setup-plan section 5
	// Multi-runner (D-n): the agents this gateway can run, and the one a project gets by default.
	runners := &jsonv.Value{Kind: jsonv.Array}
	for _, a := range s.cfg.Runners {
		r := jsonv.Obj()
		r.Set("id", jsonv.Str(a.ID))
		r.Set("name", jsonv.Str(a.Name))
		if shell := s.cfg.ShellOf(a.ID); shell != "" {
			r.Set("shellOf", jsonv.Str(shell)) // simplify 5: the shell variant of an agent, never listed as one of its own
		}
		// Isolation and workspace eligibility come from the runner's own block (D-167, FR-102).
		rb := s.cfg.RunnerOf(a.ID)
		r.Set("isolation", jsonv.Str(isolationOf(rb.Kind)))
		// Only a runner that could start in the workspace now (D-164): its harness is proved when it needs a probe.
		r.Set("productivity", &jsonv.Value{Kind: jsonv.Bool, B: s.runnerReadyInWorkspace(a.ID)})
		// mcpProxy: a coding session on this runner gets gateway servers through the proxy (D-168).
		r.Set("mcpProxy", &jsonv.Value{Kind: jsonv.Bool, B: s.wsMCP != nil && s.runnerReachesLoopback(a.ID)})
		runners.Arr = append(runners.Arr, r)
	}
	gw.Set("runners", runners)
	gw.Set("defaultRunner", jsonv.Str(s.cfg.DefaultRunner))
	meta := v.Get("_meta")
	if meta == nil || meta.Kind != jsonv.Object {
		meta = jsonv.Obj()
		v.Set("_meta", meta)
	}
	meta.Set("acpcode/gateway", gw)
	return v
}

// projectForCwd returns the registered project whose path is the cwd or contains it (the deepest
// one), or nil. cwd has passed the guard, so it is absolute and inside a root.
func (s *Server) projectForCwd(ctx context.Context, cwd string) (*store.Project, error) {
	real, err := realpath(cwd)
	if err != nil {
		return nil, nil
	}
	projects, err := s.store.Projects(ctx)
	if err != nil {
		return nil, err
	}
	var best *store.Project
	for i := range projects {
		p := &projects[i]
		if (real == p.Path || strings.HasPrefix(real, p.Path+string(filepath.Separator))) && (best == nil || len(p.Path) > len(best.Path)) {
			best = p
		}
	}
	return best, nil
}

// route picks the project for a phone message: by sessionId when the gateway knows the session,
// else by cwd, else the project this socket used last (D-025). Within the project it picks the agent
// of the request's runner: a session/new names it in _meta["acpcode/runner"], an existing session
// has the one recorded for it, and none means the project's own (agents.go, D-125).
func (s *Server) route(ctx context.Context, c *client, msg *jsonv.Value, method string) (*projectAgent, *rpcError) {
	params := msg.Get("params")
	sid, _ := params.Get("sessionId").StringValue()
	cwd, _ := params.Get("cwd").StringValue()
	internal := &rpcError{Code: rpcInternal, Message: "cannot read projects"}
	var byCwd *store.Project
	if cwd != "" {
		p, err := s.projectForCwd(ctx, cwd)
		if err != nil {
			return nil, internal
		}
		byCwd = p
	}
	if sid != "" {
		pid, err := s.store.SessionProject(ctx, sid)
		if err != nil {
			return nil, internal
		}
		if pid != "" {
			if byCwd != nil && byCwd.ID != pid {
				return nil, invalidParams("the session belongs to another project")
			}
			return s.agentForRequest(ctx, pid, method, params, sid)
		}
	}
	if byCwd != nil {
		return s.agentForRequest(ctx, byCwd.ID, method, params, "")
	}
	switch {
	case cwd != "":
		return nil, invalidParams("cwd is not inside a registered project")
	case method == "session/new":
		return nil, invalidParams("session/new needs a cwd inside a registered project")
	case sid != "":
		return nil, invalidParams("unknown session")
	}
	if a := c.project(); a != nil {
		return a, nil
	}
	return nil, invalidParams("no project: send a cwd inside a registered project or a sessionId")
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if isUpgrade(r) {
		s.handleUpgrade(w, r)
		return
	}
	// Plain HTTP: only a health check. It reveals nothing about the agent.
	if r.Method == http.MethodGet && r.RequestURI == "/healthz" {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

func isUpgrade(r *http.Request) bool {
	if r.Header.Get("Upgrade") == "" {
		return false
	}
	for _, value := range r.Header.Values("Connection") {
		for _, token := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(token), "upgrade") {
				return true
			}
		}
	}
	return false
}

func reject(w http.ResponseWriter, status int, extra map[string]string) {
	h := w.Header()
	h.Set("Connection", "close")
	h.Set("Content-Length", "0")
	for k, v := range extra {
		h.Set(k, v)
	}
	w.WriteHeader(status)
}

func (s *Server) handleUpgrade(w http.ResponseWriter, r *http.Request) {
	client := clientKey(r, s.cfg.TrustProxy)

	// 1. Browsers always send Origin. A native client does not. Reject browsers (FR-3).
	if _, hasOrigin := r.Header["Origin"]; hasOrigin {
		s.audit.Log("reject", audit.Fields{Client: client, Status: 403, Reason: "origin"})
		reject(w, http.StatusForbidden, nil)
		return
	}
	// 2. Locked-out address (FR-8).
	if s.limiter.isLocked(client) {
		s.audit.Log("reject", audit.Fields{Client: client, Status: 429, Reason: "locked_out"})
		reject(w, http.StatusTooManyRequests, map[string]string{"Retry-After": strconv.FormatInt(s.cfg.Limits.LockoutSeconds, 10)})
		return
	}
	// /pair takes only the one-time secret of an open window (pair.go). The device token is never
	// read on that path, and the secret is never read on the normal one.
	if r.URL.Path == pairPath {
		s.handlePairUpgrade(w, r, client)
		return
	}
	// 3. Token (FR-1).
	entry := s.lookupToken(r.Header.Get("Authorization"))
	if entry == nil {
		s.limiter.recordFailure(client)
		s.audit.Log("reject", audit.Fields{Client: client, Status: 401, Reason: "token"})
		reject(w, http.StatusUnauthorized, map[string]string{"WWW-Authenticate": "Bearer"})
		return
	}
	// 3b. A revoked token is refused at every upgrade (token_revoke.go). It is a real token, so no
	// failure is counted against the address.
	if s.isRevoked(entry.ID) {
		s.audit.Log("reject", audit.Fields{Identity: entry.Identity, Device: entry.ID, Client: client, Status: 401, Reason: "token_revoked"})
		reject(w, http.StatusUnauthorized, map[string]string{"WWW-Authenticate": "Bearer"})
		return
	}
	// 4. Connections per identity (FR-5, D-025). Reserve before the upgrade so parallel requests
	// cannot pass the cap. No agent starts here: agents start per project, on a routed request.
	s.mu.Lock()
	if s.perIdentity[entry.Identity] >= s.cfg.Limits.MaxConnectionsPerIdentity {
		s.mu.Unlock()
		s.audit.Log("reject", audit.Fields{Identity: entry.Identity, Device: entry.ID, Client: client, Status: 429, Reason: "capacity"})
		reject(w, http.StatusTooManyRequests, map[string]string{"Retry-After": "30"})
		return
	}
	s.perIdentity[entry.Identity]++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.perIdentity[entry.Identity]--
		s.mu.Unlock()
	}()

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return // Accept has written the error response
	}
	ws.SetReadLimit(s.cfg.Limits.MaxMessageBytes)
	s.handleConnection(ws, entry, client, connectionSecure(r, s.cfg.TrustProxy))
}

// handleConnection serves one admitted socket. secure says whether the connection may carry a git
// credential (D-105); it is checked where the credential is set, not here.
func (s *Server) handleConnection(ws clientConn, entry *config.Token, clientAddr string, secure bool) {
	who := audit.Who{Identity: entry.Identity, Device: entry.ID, Client: clientAddr, Conn: int(s.conns.Add(1)), Scope: entry.Scope, Secure: secure}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := newClient(ctx, ws, who, s.cfg.Limits.MaxMessageBytes, func() { s.audit.Log("client_slow", with(who, audit.Fields{})) })
	c.token = entry
	s.audit.Log("connect", with(who, audit.Fields{}))

	s.mu.Lock()
	s.clients[c] = struct{}{}
	s.mu.Unlock()
	// The list may have changed between the upgrade check and now (devices.go).
	if !s.stillPaired(*entry) {
		c.closeWith(deviceClosedCode, "device removed")
	}
	defer func() {
		close(c.done)
		left := s.unsubscribeAll(c)
		s.mu.Lock()
		delete(s.clients, c)
		agents := make([]*projectAgent, 0, len(s.agents))
		for _, a := range s.agents {
			agents = append(agents, a)
		}
		s.mu.Unlock()
		for _, a := range agents {
			a.detach(c) // the agents keep running (D-025)
			a.touchSessions(left)
		}
	}()

	reply := func(id *jsonv.Value, result any, rerr *rpcError) {
		if id.IsNull() {
			return
		}
		if rerr != nil {
			c.send(rpcErrorResponse(id, rerr))
		} else {
			c.send(rpcResult(id, result))
		}
	}

	// Phone -> gateway, in order: each message is checked and routed before the next is read.
	for {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			code := int(websocket.CloseStatus(err))
			if errors.Is(err, websocket.ErrMessageTooBig) {
				code = closeTooBig
			} else if code == -1 {
				code = 1006
			}
			s.audit.Log("disconnect", with(who, audit.Fields{Code: code}))
			// Finish the close handshake. For a message over the cap the library has already sent
			// 1009; Close then reads (and drops) the rest of the frame and waits for the peer's
			// close, so a TCP reset cannot discard the 1009 frame. The socket owns no agent, so
			// nothing else would close it (D-025).
			if code == closeTooBig {
				_ = ws.Close(closeTooBig, "message too big")
			} else {
				_ = ws.Close(websocket.StatusNormalClosure, "")
			}
			return
		}
		// After a violation the socket is closing: nothing queued behind it may reach an agent.
		if c.closing.Load() {
			continue
		}
		s.guardMessage(c, data, func() { s.handleMessage(ctx, c, typ, data, reply) })

	}
}

// handleMessage checks and routes one phone message.
func (s *Server) handleMessage(ctx context.Context, c *client, typ websocket.MessageType, data []byte, reply func(*jsonv.Value, any, *rpcError)) {
	who := c.who
	maxBytes := s.cfg.Limits.MaxMessageBytes
	msg, bad := parseClientMessage(data, typ == websocket.MessageText, maxBytes)
	if bad != nil {
		s.audit.Log("protocol_violation", with(who, audit.Fields{Code: bad.code, Reason: bad.reason}))
		c.closeWith(bad.code, bad.reason)
		return
	}
	method, hasMethod := msg.Get("method").StringValue()
	id := msg.Get("id")
	if c.token != nil && !s.stillPaired(*c.token) {
		s.audit.Log("device_removed", with(who, audit.Fields{Method: method}))
		c.closeWith(deviceClosedCode, "device removed")
		return
	}
	if s.isRevoked(who.Device) {
		// A token revoked since the socket opened: its next message closes the socket (token_revoke.go).
		s.audit.Log("token_revoked", with(who, audit.Fields{Method: method}))
		c.closeWith(revokedClosedCode, "token revoked")
		return
	}
	if !cwdAllowed(msg, s.allowedCwdRoots()) {
		s.audit.Log("cwd_rejected", with(who, audit.Fields{Method: method}))
		if !id.IsNull() {
			c.send(cwdRejection(id))
		}
		return
	}
	// The token's scope (scope.go). A refused response (a permission answer) is dropped with no reply.
	if rerr := scopeDenial(who.Scope, method, msg.Get("params")); rerr != nil {
		s.audit.Log("scope_denied", with(who, audit.Fields{Method: method, Reason: "not in the token's scope"}))
		if hasMethod && !id.IsNull() {
			reply(id, nil, rerr)
		}
		return
	}
	// A routine draft's session is the gateway's own: to a socket it does not exist, so it cannot be
	// read, prompted, stopped, changed or deleted (routine_draft.go). draftStart refuses it as a source.
	if c.ws != nil && hasMethod && method != "_acpcode/routines/draftStart" {
		if sid, _ := msg.Get("params").Get("sessionId").StringValue(); s.isDraftSession(sid) {
			if !id.IsNull() {
				reply(id, nil, &rpcError{Code: rpcInvalidParams, Message: "unknown session", Data: map[string]string{"reason": "unknown_session"}})
			}
			return
		}
	}
	switch {
	case !hasMethod:
		// A response: the only requests the gateway forwards to phones are permission requests.
		if !id.IsNull() {
			s.answerPermission(c, msg, id)
		}
		return
	case strings.HasPrefix(method, "_acpcode/"):
		// Gateway extension methods are answered here and never reach an agent (D-002, D-024).
		s.audit.Log("rpc", with(who, audit.Fields{Dir: "in", Method: method}))
		if method == "_acpcode/sessions/subscribe" && !id.IsNull() {
			s.subscribe(c, id, msg.Get("params"))
			return
		}
		if (method == "_acpcode/sessions/create" || method == "_acpcode/sessions/prompt") && !id.IsNull() {
			// Each waits for the agent, so it runs in its own goroutine (sessions_create.go).
			if method == "_acpcode/sessions/create" {
				go s.serveCreate(who, id, msg.Get("params"), reply)
			} else {
				go s.servePrompt(who, id, msg.Get("params"), reply)
			}
			return
		}
		if method == "_acpcode/productivity/plan" && !id.IsNull() {
			go s.servePlan(who, id, msg.Get("params"), reply) // waits for the agent (plan.go)
			return
		}
		if method == "_acpcode/projects/createWorktree" && !id.IsNull() {
			// A checkout can take a while: its own goroutine (worktree.go, D-125).
			go s.serveCreateWorktree(who, id, msg.Get("params"), reply)
			return
		}
		if strings.HasPrefix(method, "_acpcode/connector/") { // the phone's pairing and grant methods (C5, D-095)
			if !id.IsNull() {
				result, cerr := s.connector.Phone(ctx, who, method, msg.Get("params"))
				if cerr != nil {
					reply(id, nil, &rpcError{Code: cerr.Code, Message: cerr.Message})
				} else {
					reply(id, result, nil)
				}
			}
			return
		}
		if method == "_acpcode/sessions/delete" && !id.IsNull() {
			// It can wait for the agent (sessions_delete.go): its own goroutine, as a stop is.
			go s.serveDelete(who, id, msg.Get("params"), reply)
			return
		}
		if method == "_acpcode/sessions/stop" && !id.IsNull() {
			// Stopping can wait for the agent (D-106): answer from a goroutine, as git requests do.
			go s.serveStop(ctx, who, id, msg.Get("params"), reply)
			return
		}
		if strings.HasPrefix(method, "_acpcode/git/") {
			// git runs in a container and can take seconds: answer from a goroutine so the socket's
			// other requests are not held up. A panic here is answered like any other (D-033).
			params := msg.Get("params")
			go s.serveGit(ctx, c, who, method, id, params, reply)
			return
		}
		// These may wait for an MCP server, so they do not hold up the socket's other messages.
		if (isAgendaMethod(method) || isSourceMethod(method)) && !id.IsNull() {
			go s.serveSlowExtension(ctx, who, method, id, msg.Get("params"), reply)
			return
		}
		if !id.IsNull() {
			result, rerr := s.handleExtension(ctx, who, method, msg.Get("params"))
			reply(id, result, rerr)
		}
		return
	case method == "initialize":
		s.audit.Log("rpc", with(who, audit.Fields{Dir: "in", Method: method}))
		reply(id, s.initializeResult(), nil)
		return
	case method == "session/list":
		// The ACP session/list is answered from the gateway's own store, so listing sessions never
		// starts an agent and never spends an agent slot (session_list.go).
		s.audit.Log("rpc", with(who, audit.Fields{Dir: "in", Method: method}))
		result, rerr := s.sessionList(ctx, who, msg.Get("params"))
		reply(id, result, rerr)
		return
	}

	// The phone's MCP list and agent options are removed before routing, so no agent sees them (D-178).
	if rerr := s.ignorePhoneMCP(who, method, msg.Get("params")); rerr != nil {
		reply(id, nil, rerr)
		return
	}
	var autoApprove bool // session/new: the session's auto-approve, read before the key is removed
	if method == "session/new" {
		// The auto-approve key is checked before routing, so a bad value starts no agent (D-179).
		v, rerr := requestAutoApprove(msg.Get("params"))
		if rerr != nil {
			reply(id, nil, rerr)
			return
		}
		autoApprove = v
	}
	a, rerr := s.route(ctx, c, msg, method)
	if rerr != nil {
		s.audit.Log("route_refused", with(who, audit.Fields{Method: method, Reason: rerr.Message}))
		reply(id, nil, rerr)
		return
	}
	if rerr := s.workspaceGate(ctx, who, a, method, msg.Get("params")); rerr != nil {
		// The productivity workspace's rules (workspace.go): refused before any agent sees the request.
		reply(id, nil, rerr)
		return
	}
	if id.IsNull() && method != "session/cancel" && s.dropsNotification(ctx, who, a, method) {
		return
	}
	if method == "session/new" {
		dropRunnerKey(msg.Get("params")) // the gateway's own _meta key: the agent never sees it
		dropAutoApproveKey(msg.Get("params"))
	}
	c.setProject(a)
	s.audit.Log("rpc", with(who, audit.Fields{Dir: "in", Method: method, Project: a.id}))
	sid, _ := msg.Get("params").Get("sessionId").StringValue()
	reopen := ""
	if method == "session/load" || method == "session/resume" {
		reopen = sid
	}
	if method == "session/load" || method == "session/resume" || method == "session/new" {
		sid = "" // attached when the agent's response succeeds
	}
	if rerr := a.forward(c, msg, method, !id.IsNull(), sid, reopen, autoApprove); rerr != nil {
		reply(id, nil, rerr)
	}
}

// serveSlowExtension answers one request off the socket's read loop.
func (s *Server) serveSlowExtension(ctx context.Context, who audit.Who, method string, id, params *jsonv.Value,
	reply func(*jsonv.Value, any, *rpcError)) {
	defer func() {
		if r := recover(); r != nil {
			s.audit.Log("panic", with(who, audit.Fields{Method: method, Reason: fmt.Sprintf("%T", r)}))
			reply(id, nil, &rpcError{Code: rpcInternal, Message: "internal error"})
		}
	}()
	result, rerr := s.handleExtension(ctx, who, method, params)
	reply(id, result, rerr)
}

// serveGit answers one _acpcode/git/* request. A successful git/status also adds the socket to the
// project's watchers, so it is told when the status changes (FR-27, D-037).
func (s *Server) serveGit(ctx context.Context, c *client, who audit.Who, method string, id *jsonv.Value, params *jsonv.Value,
	reply func(*jsonv.Value, any, *rpcError)) {
	defer func() {
		if r := recover(); r != nil {
			s.audit.Log("panic", with(who, audit.Fields{Method: method, Reason: fmt.Sprintf("%T", r)}))
			reply(id, nil, &rpcError{Code: rpcInternal, Message: "internal error"})
		}
	}()
	if id.IsNull() {
		return
	}
	var baseline uint64
	if method == "_acpcode/git/status" {
		baseline = s.watchBaseline(ctx, params) // before git runs (D-037, D-065)
	}
	result, rerr := s.handleExtension(ctx, who, method, params)
	if rerr == nil && method == "_acpcode/git/status" {
		if m, ok := result.(map[string]any); ok {
			if hash, ok := m["hash"].(string); ok {
				if pid, ok := params.Get("projectId").StringValue(); ok {
					s.watchGit(c, pid, hash, baseline)
				}
			}
		}
	}
	reply(id, result, rerr)
}
