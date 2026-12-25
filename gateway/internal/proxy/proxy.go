// Package proxy is the gateway's MCP server for the productivity workspace (FR-53 to FR-55,
// D-139, D-140). The workspace agent gets one MCP server, this proxy, and nothing else. The
// proxy lists only the tools the owner has reviewed as read tools with the rule Runs, and it
// runs a call only when the same check passes at the moment of the call.
//
// The proxy holds the upstream servers and their secrets; the agent never sees a URL, a command
// or a secret. It listens on loopback only, and each session has its own bearer token, kept in
// memory as a hash and never written to disk.
//
// The proxy never approves a call that the rules do not already allow. An Asks call runs only
// after Gate returns true and the rules, the definition, the session and the agent's request are
// all still good. A run or rehearsal hands such a call to Queue and runs nothing.
package proxy

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/proposals"
	"acpcode/gateway/internal/toolrules"
)

const (
	listenPath     = "/mcp"
	defaultCallCap = 200     // NFR-19: tool calls per session
	maxBodyBytes   = 1 << 20 // one request, as a JSON-RPC message
	maxResultBytes = 1 << 20 // NFR-19: a tool result over 1 MiB is not returned
	maxDepth       = 64      // nesting of one request or result
	writeTimeout   = 30 * time.Second
	// maxHoldsPerSession caps the calls one session may have waiting for the owner at once.
	maxHoldsPerSession = 4
)

// Fixed texts. Upstream text, arguments and secrets never reach the agent through an error.
const (
	msgNotAllowed     = "This tool is not available."
	msgCapReached     = "The call limit for this session is reached."
	msgResultTooLarge = "The tool ran, but its result is over the size limit and was not returned. Do not repeat the call."
	msgToolFailed     = "The tool could not be run."
	msgNotApproved    = "The owner did not approve this call. It has not run."
	msgHoldsFull      = "Too many calls are waiting for the owner. Wait for an answer, then try again."
	msgQueued         = "This call is queued for the owner's approval. It has not run."
	msgRecorded       = "This is a rehearsal. The call was recorded and did not run."
	msgPending        = "An identical call is already waiting or running. Do not repeat it."
	msgMayHaveRun     = "The call failed, but the tool may have run. Do not repeat it; ask the owner to check."
)

// Outcome is what became of a held call that the owner approved.
type Outcome string

const (
	OutcomeRan       Outcome = "ran"
	OutcomeFailed    Outcome = "failed"         // sent upstream, and it may or may not have run
	OutcomeNotRun    Outcome = "not_run"        // approved too late, or the rules changed: nothing ran
	OutcomeReplyLost Outcome = "agent_not_told" // sent upstream, but the agent had given up
)

// Call is one tool call that the gateway holds or queues. Args are the exact argument bytes the
// agent sent; whatever runs later runs these bytes.
type Call struct {
	SessionKey string
	ServerID   string
	ServerName string
	Tool       string // the upstream server's own tool name
	ListedName string // the name the agent saw
	SchemaHash string // the hash of the live definition the owner reviewed
	// Unreviewed is true for a coding session's call to a tool nobody has reviewed, or whose definition
	// changed since the review (D-168). The approval says so.
	Unreviewed bool
	Args       json.RawMessage
	// Repeat is how many times this session already sent this tool with equal arguments upstream
	// after an approval. An approval screen must show it when it is over zero.
	Repeat int
}

// Gate holds a live session's call that the rules say asks the owner. Hold returns when the owner
// answers, or when ctx ends (approved is then false). It must never return true on its own.
type Gate interface {
	Hold(ctx context.Context, c Call) (approved bool)
}

// Queue stores a call that a routine run or a rehearsal may not run. It returns the text the agent
// is told. rehearsal is true for a rehearsal, where nothing may run.
type Queue interface {
	Queue(ctx context.Context, c Call, rehearsal bool) (message string, err error)
}

// Upstream is one MCP server behind the proxy. Tools returns the server's live tool list. Call runs
// one tool by its own name; arguments are a JSON object.
type Upstream interface {
	Tools(ctx context.Context) ([]mcpclient.Tool, error)
	Call(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error)
}

// Catalogue gives the owner's reviewed rules for one server's tools, by tool name: the class, the
// rule and the hash the owner reviewed. The SchemaHash in each entry is ignored; the proxy sets it
// from the live definition. A tool with no entry is not listed.
type Catalogue interface {
	Rules(ctx context.Context, serverID string) (map[string]toolrules.Tool, error)
}

// Server is one upstream server chosen for a session.
type Server struct {
	ID       string
	Name     string
	Upstream Upstream
}

// Options bound the proxy. A zero CallCap takes 200. Audit receives an event, the server name and
// the tool's listed name; it never receives arguments, results or tokens. It may be nil.
type Options struct {
	CallCap int
	Audit   func(event, serverName, toolName string)
	// Gate holds a session's Asks calls for the owner. Nil: Asks tools are not listed and are refused.
	Gate Gate
	// Queue stores a run's Asks calls and a rehearsal's calls. Nil: those tools are not listed and
	// are refused.
	Queue Queue
	// Result is told what became of every held call that Gate approved, so the owner can be shown
	// that an approved call did not run, or ran with the agent no longer listening. It may be nil.
	Result func(c Call, o Outcome)
}

// Proxy is the loopback MCP server.
type Proxy struct {
	cat     Catalogue
	callCap int
	audit   func(event, serverName, toolName string)
	gate    Gate
	queue   Queue
	result  func(Call, Outcome)

	mu       sync.Mutex
	sessions map[string]*session // by session key
	srv      *http.Server
}

type session struct {
	key     string
	mode    toolrules.Mode
	digest  [32]byte // SHA-256 of the bearer token; the token itself is not kept
	servers []Server
	calls   int                // guarded by Proxy.mu
	holds   int                // calls waiting for the owner; guarded by Proxy.mu
	ctx     context.Context    // ends when the session is revoked, replaced or the proxy closes
	cancel  context.CancelFunc // ends ctx
	// waiting holds the calls held or running after a hold, by call identity; sent counts those sent
	// upstream. Both are guarded by Proxy.mu.
	waiting map[string]*hold
	sent    map[string]int
	// run is set for a routine run or rehearsal (MintRun); nil for a session. writes counts its
	// calls that write or are stored, guarded by Proxy.mu.
	run    *runLimits
	writes int
	// local is set for a local session (MintLocal): its one gateway tool, and no servers.
	local *localTool
	// extra is one gateway-owned tool a run session also has (AttachTool, gateway_note). Nil for
	// every other session. It is set once, before the token is handed out.
	extra *localTool
	// askWrites holds every tool not classed read, whatever its rule (MintAskWrites). It stays with
	// the key across new tokens.
	askWrites bool
}

// runLimits is what a run is held to for its whole life (FR-60, NFR-19).
type runLimits struct {
	narrow    map[string]toolrules.Rule            // by "<serverId>/<tool>"
	snapshot  map[string]map[string]toolrules.Tool // the rules when the run started, by server id and tool
	maxWrites int                                  // non-read calls, forwarded or stored
}

// hold is one call waiting for the owner.
type hold struct {
	id   string // the JSON-RPC id, for notifications/cancelled
	stop context.CancelFunc
}

// entry is one tool the proxy may list or run in the current request.
type entry struct {
	server   Server
	tool     mcpclient.Tool
	listed   string
	hash     string
	decision toolrules.Decision
	read     bool // the owner classed the tool as read
	// unreviewed is set for a coding session's tool that has no review of its current definition.
	unreviewed bool
}

// New returns a proxy that is not yet listening.
func New(cat Catalogue, opts Options) *Proxy {
	p := &Proxy{cat: cat, callCap: opts.CallCap, audit: opts.Audit, gate: opts.Gate, queue: opts.Queue, result: opts.Result, sessions: map[string]*session{}}
	if p.callCap <= 0 {
		p.callCap = defaultCallCap
	}
	if p.audit == nil {
		p.audit = func(string, string, string) {}
	}
	return p
}

// Start listens on addr, which must name a loopback IP address (no host name, so no lookup). It
// returns the URL the agent uses, which ends in /mcp.
func (p *Proxy) Start(addr string) (string, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return "", errors.New("the proxy address is not host:port")
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return "", errors.New("the proxy listens on a loopback IP address only")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.srv != nil {
		return "", errors.New("the proxy is already started")
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", errors.New("the proxy could not listen")
	}
	// No WriteTimeout: a call may take long. The reply gets its own deadline when it is written.
	// The error log is dropped, because a panic value may hold arguments or results.
	srv := &http.Server{
		Handler:           http.HandlerFunc(p.serveHTTP),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	p.srv = srv
	go func() { _ = srv.Serve(ln) }()
	return "http://" + ln.Addr().String() + listenPath, nil
}

// Mint gives a session its token and its upstream servers. A session key that already has a token
// loses it: the old token is refused from now on, and the call count carries over, so a new token
// does not reset the cap (only Revoke does). The token is returned once and kept only as a hash.
// The key keeps the mode it had, so a new token never turns a run or a rehearsal into a session; a
// new key is a ModeSession.
func (p *Proxy) Mint(sessionKey string, servers []Server) string {
	return p.mint(sessionKey, servers, "", nil, nil, false)
}

// MintMode is Mint for a session of a given mode. ModeSession lists Runs tools and holds Asks tools
// for the owner; ModeRun forwards Runs and queues Asks; ModeRehearsal runs only read tools and
// records every other call. An unknown mode lists nothing.
func (p *Proxy) MintMode(sessionKey string, servers []Server, mode toolrules.Mode) string {
	if mode == "" {
		mode = "unknown" // the zero value must not take the old mode
	}
	return p.mint(sessionKey, servers, mode, nil, nil, false)
}

// MintRun is MintMode for a routine run or rehearsal. The owner's rules are read now and kept: a
// call gets the stricter of the kept rule and the live one, so a rule loosened while the run is open
// does not widen it, and a tightened one applies at once. narrow (by "<serverId>/<tool>") only
// tightens. maxWrites caps the calls that write or are stored; zero allows none.
func (p *Proxy) MintRun(sessionKey string, servers []Server, mode toolrules.Mode, narrow map[string]string, maxWrites int) string {
	if mode != toolrules.ModeRun && mode != toolrules.ModeRehearsal {
		mode = "unknown"
	}
	run := &runLimits{narrow: map[string]toolrules.Rule{}, snapshot: map[string]map[string]toolrules.Tool{}, maxWrites: maxWrites}
	for k, v := range narrow {
		if v == "" {
			v = string(toolrules.RuleOff) // an empty value is not "no narrowing": take the stricter reading
		}
		run.narrow[k] = toolrules.Rule(v)
	}
	for _, srv := range servers {
		if p.cat == nil {
			break
		}
		// A server whose rules cannot be read now has no snapshot, so none of its tools is usable.
		if rules, err := p.cat.Rules(context.Background(), srv.ID); err == nil {
			run.snapshot[srv.ID] = rules
		}
	}
	return p.mint(sessionKey, servers, mode, run, nil, false)
}

// MintAskWrites is Mint for a session that starts from text the owner did not write (plan.go): a tool
// not classed read is held for the owner even when its rule is Runs. It only tightens, and a later
// token for the same key keeps it.
func (p *Proxy) MintAskWrites(sessionKey string, servers []Server) string {
	return p.mint(sessionKey, servers, "", nil, nil, true)
}

// AsksWrites reports whether the key's live session was minted by MintAskWrites.
func (p *Proxy) AsksWrites(sessionKey string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.sessions[sessionKey]
	return s != nil && s.askWrites
}

// AttachTool gives the live session of sessionKey one gateway-owned tool beside its upstream tools.
// Its calls run the handler in the gateway and nothing upstream; they count with the session's calls
// and end with the session. It is for a session just minted, before its token is given to the agent,
// and it fails for a session that is not live or already has a gateway tool. A name equal to an
// upstream tool's listed name makes tools/list refuse.
func (p *Proxy) AttachTool(sessionKey string, tool LocalTool, handler LocalHandler) error {
	if err := checkLocalTool(tool); err != nil {
		return err
	}
	if handler == nil {
		return errors.New("the tool needs a handler")
	}
	if len(tool.InputSchema) == 0 {
		tool.InputSchema = json.RawMessage(`{"type":"object","properties":{}}`)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	sess := p.sessions[sessionKey]
	if sess == nil || sess.ctx.Err() != nil {
		return errors.New("no live session for this key")
	}
	if sess.local != nil || sess.extra != nil {
		return errors.New("the session already has a gateway tool")
	}
	sess.extra = &localTool{tool: tool, handler: handler}
	return nil
}

func (p *Proxy) mint(sessionKey string, servers []Server, mode toolrules.Mode, run *runLimits, local *localTool, askWrites bool) string {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		panic("proxy: no randomness") // no safe token can be minted without it
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	ctx, cancel := context.WithCancel(context.Background())
	s := &session{key: sessionKey, mode: mode, digest: sha256.Sum256([]byte(token)), servers: append([]Server(nil), servers...), ctx: ctx, cancel: cancel, waiting: map[string]*hold{}, sent: map[string]int{}, run: run, local: local, askWrites: askWrites}
	p.mu.Lock()
	if old := p.sessions[sessionKey]; old != nil {
		// The old token is refused from now on, so its waiting calls end with it.
		s.calls, s.writes, s.askWrites = old.calls, old.writes, s.askWrites || old.askWrites
		if local == nil && s.run == nil && old.run != nil {
			// A run's key keeps the run's limits, and its mode, whatever the new token was asked for.
			s.run, s.mode = old.run, old.mode
		}
		for k, n := range old.sent {
			s.sent[k] = n
		}
		if s.mode == "" {
			s.mode = old.mode
		}
		old.cancel()
	}
	if s.mode == "" {
		s.mode = toolrules.ModeSession
	}
	p.sessions[sessionKey] = s
	p.mu.Unlock()
	return token
}

// Revoke ends a session: its token is refused from now on, and its waiting calls are cancelled.
func (p *Proxy) Revoke(sessionKey string) {
	p.mu.Lock()
	old := p.sessions[sessionKey]
	delete(p.sessions, sessionKey)
	p.mu.Unlock()
	if old != nil {
		old.cancel()
	}
}

// Close stops listening and forgets every session.
func (p *Proxy) Close() error {
	p.mu.Lock()
	srv := p.srv
	p.srv = nil
	for _, s := range p.sessions {
		s.cancel()
	}
	p.sessions = map[string]*session{}
	p.mu.Unlock()
	if srv == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := srv.Shutdown(ctx)
	if err != nil {
		_ = srv.Close()
	}
	return err
}

func (p *Proxy) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != listenPath {
		http.NotFound(w, r)
		return
	}
	// A Host or Origin that is not this machine is a browser or a DNS-rebinding request.
	if !loopbackHost(r.Host) || len(r.Header.Values("Origin")) > 0 {
		p.audit("proxy_rejected", "", "")
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	sess := p.authenticate(r)
	if sess == nil {
		p.audit("proxy_unauthorized", "", "")
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
		return
	}
	if v := r.Header.Get("MCP-Protocol-Version"); v != "" && !supportedVersion(v) {
		http.Error(w, "unsupported protocol version", http.StatusBadRequest)
		return
	}
	// The agent hanging up must not cancel an upstream request: the MCP client kills a stdio server
	// on cancel, and that server is shared with other sessions. The client has its own timeout.
	// The request context is passed on so that a held call ends when the agent hangs up. Upstream
	// calls take their own detached context (execute), so a hang-up never cancels a running tool.
	reply, status := p.dispatch(r.Context(), sess, data)
	if reply == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(writeTimeout))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(reply)
}

// authenticate finds the session of the bearer token. Every stored hash is compared in constant time.
func (p *Proxy) authenticate(r *http.Request) *session {
	const prefix = "Bearer "
	h := r.Header.Get("Authorization")
	if len(h) <= len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return nil
	}
	digest := sha256.Sum256([]byte(strings.TrimSpace(h[len(prefix):])))
	p.mu.Lock()
	defer p.mu.Unlock()
	var found *session
	for _, s := range p.sessions {
		if subtle.ConstantTimeCompare(digest[:], s.digest[:]) == 1 {
			found = s
		}
	}
	return found
}

// loopbackHost reports whether a Host header names this machine: localhost, or a loopback IP.
func loopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func supportedVersion(v string) bool {
	switch v {
	case "2025-11-25", "2025-06-18", "2025-03-26":
		return true
	}
	return false
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// dispatch answers one JSON-RPC message. A nil reply means no body (a notification). The status is
// 200 for an answer and 400 for a message that is not one JSON-RPC request.
func (p *Proxy) dispatch(ctx context.Context, sess *session, data []byte) ([]byte, int) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] == '[' {
		return rpcFail(nil, -32600, "send one JSON-RPC request per message"), http.StatusBadRequest
	}
	// Keys are matched exactly and a repeated key is refused, so what is checked here cannot be
	// read differently by anything else.
	if !utf8.Valid(trimmed) || !json.Valid(trimmed) {
		return rpcFail(nil, -32700, "the message is not JSON"), http.StatusBadRequest
	}
	var obj map[string]json.RawMessage
	if !unambiguous(trimmed) || json.Unmarshal(trimmed, &obj) != nil || obj == nil {
		return rpcFail(nil, -32600, "not a JSON-RPC request"), http.StatusBadRequest
	}
	var version, method string
	_ = json.Unmarshal(obj["jsonrpc"], &version)
	_ = json.Unmarshal(obj["method"], &method)
	id, hasID := obj["id"]
	if hasID && !validID(id) {
		return rpcFail(nil, -32600, "the id must be a string or a number"), http.StatusBadRequest
	}
	if version != "2.0" || method == "" {
		return rpcFail(id, -32600, "not a JSON-RPC request"), http.StatusBadRequest
	}
	if !hasID { // a notification has no answer, and nothing is run for it
		if method == "notifications/cancelled" {
			p.cancelled(sess, obj["params"])
		}
		return nil, http.StatusAccepted
	}
	params := obj["params"]
	var result any
	var perr *rpcError
	switch method {
	case "initialize":
		result = initialize(params)
	case "ping":
		result = map[string]any{}
	case "tools/list":
		if sess.local != nil {
			result, perr = p.listLocal(sess)
		} else {
			result, perr = p.list(ctx, sess)
		}
	case "tools/call":
		if sess.local != nil {
			result, perr = p.callLocal(ctx, sess, params)
		} else {
			result, perr = p.call(ctx, sess, string(id), params)
		}
	default:
		perr = &rpcError{Code: -32601, Message: "method not found"}
	}
	if perr != nil {
		return rpcFail(id, perr.Code, perr.Message), http.StatusOK
	}
	out, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	if err != nil {
		return rpcFail(id, -32603, "internal error"), http.StatusOK
	}
	return out, http.StatusOK
}

// cancelled ends the held calls of a request the agent says it gave up on. The connection may stay
// open, so this notification can be the only sign.
func (p *Proxy) cancelled(sess *session, params json.RawMessage) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(params, &obj) != nil || !validID(obj["requestId"]) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, h := range sess.waiting {
		if h.id == string(obj["requestId"]) {
			h.stop()
		}
	}
}

// validID accepts a JSON string or number.
func validID(id json.RawMessage) bool {
	return len(id) > 0 && (id[0] == '"' || id[0] == '-' || (id[0] >= '0' && id[0] <= '9'))
}

// unambiguous reports whether valid JSON has no object with a repeated key and is at most maxDepth
// deep. Parsers disagree on which of two equal keys wins.
func unambiguous(data []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var walk func(depth int) bool
	walk = func(depth int) bool {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		d, ok := tok.(json.Delim)
		if !ok {
			return true
		}
		if depth >= maxDepth {
			return false
		}
		keys := map[string]bool{}
		for dec.More() {
			if d == '{' {
				k, err := dec.Token()
				name, isString := k.(string)
				if err != nil || !isString || keys[name] {
					return false
				}
				keys[name] = true
			}
			if !walk(depth + 1) {
				return false
			}
		}
		_, err = dec.Token()
		return err == nil
	}
	return walk(0)
}

func rpcFail(id json.RawMessage, code int, text string) []byte {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "error": rpcError{Code: code, Message: text}})
	return out
}

func initialize(params json.RawMessage) map[string]any {
	version := "2025-11-25"
	var req struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if json.Unmarshal(params, &req) == nil && supportedVersion(req.ProtocolVersion) {
		version = req.ProtocolVersion
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo":      map[string]string{"name": "acpcode-gateway-proxy", "version": "dev"},
	}
}

// resolve reads every server's live tools and the owner's rules now, on every call. It returns the
// tools that may be listed (read class, Runs, and a reviewed definition that has not changed), a
// map from listed name to tool, and whether two tools of any server share a listed name. In that
// last case nothing may be listed or called. A server that fails is skipped.
func (p *Proxy) resolve(ctx context.Context, sess *session) ([]entry, map[string]entry, bool) {
	// Upstream reads take a detached context: the agent hanging up must not cancel them.
	ctx = context.WithoutCancel(ctx)
	var entries []entry
	byName := map[string]entry{}
	seen := map[string]bool{}
	dup := false
	// Two servers with one name stay a collision even when one of them fails to answer.
	names := map[string]bool{}
	for _, srv := range sess.servers {
		dup = dup || names[srv.Name]
		names[srv.Name] = true
	}
	for _, srv := range sess.servers {
		if srv.Upstream == nil {
			continue
		}
		live, err := srv.Upstream.Tools(ctx)
		if err != nil {
			p.audit("proxy_upstream_failed", srv.Name, "")
			continue
		}
		var cat map[string]toolrules.Tool
		if p.cat != nil {
			cat, err = p.cat.Rules(ctx, srv.ID)
		}
		if err != nil || cat == nil {
			p.audit("proxy_upstream_failed", srv.Name, "")
			continue
		}
		for _, t := range live {
			listed := toolrules.ListedName(srv.Name, t.Name)
			if seen[listed] {
				dup = true
			}
			seen[listed] = true
			h, err := mcpclient.SchemaHash(t.Name, t.Description, t.InputSchema)
			if err != nil {
				continue
			}
			r, ok := cat[t.Name]
			if !ok {
				continue
			}
			r.ServerID, r.Name, r.SchemaHash = srv.ID, t.Name, h
			var narrow toolrules.Rule
			if sess.run != nil {
				narrow = sess.run.narrow[srv.ID+"/"+t.Name]
			}
			if sess.askWrites && r.Class != toolrules.ClassRead && narrow != toolrules.RuleOff {
				narrow = toolrules.RuleAsks
			}
			dec := toolrules.Decide(r, sess.mode, narrow)
			unreviewed := sess.mode == toolrules.ModeCode && toolrules.Unreviewed(r)
			read := r.Class == toolrules.ClassRead
			if sess.run != nil {
				then, ok := sess.run.snapshot[srv.ID][t.Name]
				if !ok {
					continue // not in the rules when the run started
				}
				then.ServerID, then.Name, then.SchemaHash = srv.ID, t.Name, h
				read = read && then.Class == toolrules.ClassRead
				dec = stricter(dec, toolrules.Decide(then, sess.mode, narrow))
			}
			if !p.listable(sess.mode, dec) {
				continue
			}
			e := entry{server: srv, tool: t, listed: listed, hash: h, decision: dec, read: read, unreviewed: unreviewed}
			entries = append(entries, e)
			byName[listed] = e
		}
	}
	return entries, byName, dup
}

// stricter picks, of two decisions for one tool in one mode, the one that lets less happen: refuse,
// then wait or record, then run.
func stricter(a, b toolrules.Decision) toolrules.Decision {
	rank := func(d toolrules.Decision) int {
		switch d {
		case toolrules.DecisionListAndCall:
			return 0
		case toolrules.DecisionHoldForOwner, toolrules.DecisionQueueAsProposal, toolrules.DecisionRecordOnly:
			return 1
		}
		return 2
	}
	if rank(b) > rank(a) {
		return b
	}
	return a
}

// listable says whether a tool with this decision is listed in a mode. A held or queued call is
// listed only when there is something to hold or queue it, so a nil Gate or Queue refuses it.
func (p *Proxy) listable(mode toolrules.Mode, dec toolrules.Decision) bool {
	switch dec {
	case toolrules.DecisionListAndCall:
		return true
	case toolrules.DecisionHoldForOwner:
		return (mode == toolrules.ModeSession || mode == toolrules.ModeCode) && p.gate != nil
	case toolrules.DecisionQueueAsProposal:
		return mode == toolrules.ModeRun && p.queue != nil
	case toolrules.DecisionRecordOnly:
		return mode == toolrules.ModeRehearsal && p.queue != nil
	}
	return false
}

func (p *Proxy) list(ctx context.Context, sess *session) (any, *rpcError) {
	entries, _, dup := p.resolve(ctx, sess)
	if dup {
		return nil, &rpcError{Code: -32000, Message: "two tools share one name; none are listed"}
	}
	tools := make([]map[string]any, 0, len(entries)+1)
	for _, e := range entries {
		if sess.extra != nil && e.listed == sess.extra.tool.Name {
			return nil, &rpcError{Code: -32000, Message: "two tools share one name; none are listed"}
		}
		schema := e.tool.InputSchema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		tools = append(tools, map[string]any{
			"name":        e.listed,
			"description": e.tool.Description,
			"inputSchema": schema,
		})
	}
	if x := sess.extra; x != nil {
		tools = append(tools, map[string]any{
			"name":        x.tool.Name,
			"description": x.tool.Description,
			"inputSchema": x.tool.InputSchema,
		})
	}
	return map[string]any{"tools": tools}, nil
}

func toolError(text string) map[string]any {
	return map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": true}
}

func (p *Proxy) call(ctx context.Context, sess *session, id string, params json.RawMessage) (any, *rpcError) {
	p.mu.Lock()
	sess.calls++
	count := sess.calls
	p.mu.Unlock()

	// The body was checked for repeated keys; the keys here are matched exactly.
	var req map[string]json.RawMessage
	var name string
	if json.Unmarshal(params, &req) != nil || json.Unmarshal(req["name"], &name) != nil || name == "" {
		return nil, &rpcError{Code: -32602, Message: "tools/call needs a tool name"}
	}
	args := req["arguments"]
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	if args[0] != '{' {
		return nil, &rpcError{Code: -32602, Message: "arguments must be an object"}
	}
	if count > p.callCap {
		p.audit("proxy_refused", "", "")
		return toolError(msgCapReached), nil
	}
	if x := sess.extra; x != nil && name == x.tool.Name {
		return p.runLocal(ctx, sess, x, args)
	}
	// Arguments that another parser could read differently (a lone surrogate, say) would be shown
	// to the owner as something else than what is sent.
	argsHash, err := proposals.ArgsHash(args)
	if err != nil {
		return nil, &rpcError{Code: -32602, Message: "arguments are ambiguous"}
	}
	// The rules and the live definition are read again for this call, so a change since tools/list
	// takes effect at once. The agent's name is looked up in the table; it is never parsed.
	_, byName, dup := p.resolve(ctx, sess)
	e, ok := byName[name]
	if dup || !ok {
		// The agent's text is not written to the audit: only names the proxy listed are.
		p.audit("proxy_refused", "", "")
		return toolError(msgNotAllowed), nil
	}
	held := append(json.RawMessage(nil), args...)
	if sess.run != nil && sess.mode == toolrules.ModeRun && (e.decision == toolrules.DecisionQueueAsProposal || !e.read) {
		p.mu.Lock()
		sess.writes++
		over := sess.writes > sess.run.maxWrites
		p.mu.Unlock()
		if over {
			p.audit("proxy_refused", e.server.Name, e.listed)
			return toolError(msgCapReached), nil
		}
	}
	switch e.decision {
	case toolrules.DecisionListAndCall:
		if !p.live(sess) {
			p.audit("proxy_refused", e.server.Name, e.listed)
			return toolError(msgNotAllowed), nil
		}
		res, _ := p.execute(ctx, e, held)
		return res, nil
	case toolrules.DecisionHoldForOwner:
		return p.holdAndRun(ctx, sess, e, id, e.server.ID+"\x00"+e.tool.Name+"\x00"+argsHash, held)
	case toolrules.DecisionQueueAsProposal:
		return p.queued(ctx, sess, e, held, false)
	case toolrules.DecisionRecordOnly:
		return p.queued(ctx, sess, e, held, true)
	}
	p.audit("proxy_refused", e.server.Name, e.listed)
	return toolError(msgNotAllowed), nil
}

// live reports whether the session's token is still the one in use. Revoke or a new token ends it.
func (p *Proxy) live(sess *session) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sessions[sess.key] == sess && sess.ctx.Err() == nil
}

// holdAndRun asks the owner through the gate and runs the call once if the owner approves. The
// rules and the live definition are read again after the answer: a call whose rule went Off, whose
// definition changed, whose session ended or whose agent gave up does not run. The bytes that run
// are the bytes held. An identical call sent while this one waits or runs is refused, so a retry
// cannot open a second approval for one intent.
func (p *Proxy) holdAndRun(reqCtx context.Context, sess *session, e entry, id, identity string, held json.RawMessage) (any, *rpcError) {
	// The hold ends with the agent's request, with its cancel notification, or with the session.
	hctx, stop := context.WithCancel(reqCtx)
	defer stop()
	stopOnRevoke := context.AfterFunc(sess.ctx, stop)
	defer stopOnRevoke()

	p.mu.Lock()
	refusal := ""
	if sess.waiting[identity] != nil {
		refusal = msgPending
	} else if len(sess.waiting) >= maxHoldsPerSession {
		refusal = msgHoldsFull
	} else {
		sess.waiting[identity] = &hold{id: id, stop: stop}
	}
	repeat := sess.sent[identity]
	p.mu.Unlock()
	if refusal != "" {
		p.audit("proxy_refused", e.server.Name, e.listed)
		return toolError(refusal), nil
	}
	defer func() {
		p.mu.Lock()
		delete(sess.waiting, identity)
		p.mu.Unlock()
	}()

	call := p.callFor(sess, e, held)
	call.Repeat = repeat
	p.audit("proxy_held", e.server.Name, e.listed)
	approved := p.ask(hctx, e, call)
	if !approved {
		p.audit("proxy_hold_declined", e.server.Name, e.listed)
		return toolError(msgNotApproved), nil
	}
	// The owner approved; the rules may have changed while the call waited.
	_, byName, dup := p.resolve(reqCtx, sess)
	now, ok := byName[e.listed]
	stale := dup || !ok || now.hash != e.hash || now.server.ID != e.server.ID || now.tool.Name != e.tool.Name ||
		(now.decision != toolrules.DecisionListAndCall && now.decision != toolrules.DecisionHoldForOwner)
	// Checked last, after the slow read: reqCtx is read directly because AfterFunc is asynchronous.
	if stale || hctx.Err() != nil || reqCtx.Err() != nil || !p.live(sess) {
		p.audit("proxy_refused", e.server.Name, e.listed)
		p.report(call, OutcomeNotRun)
		return toolError(msgNotAllowed), nil
	}
	p.mu.Lock()
	sess.sent[identity]++
	p.mu.Unlock()
	res, ran := p.execute(reqCtx, now, held)
	switch {
	case hctx.Err() != nil:
		p.audit("proxy_reply_lost", e.server.Name, e.listed)
		p.report(call, OutcomeReplyLost)
	case ran:
		p.report(call, OutcomeRan)
	default:
		p.report(call, OutcomeFailed)
	}
	return res, nil
}

// ask is Gate.Hold, with a panic read as no. The panic value is dropped: it may hold arguments.
func (p *Proxy) ask(ctx context.Context, e entry, c Call) (approved bool) {
	defer func() {
		if recover() != nil {
			approved = false
			p.audit("proxy_panic", e.server.Name, e.listed)
		}
	}()
	c.Args = append(json.RawMessage(nil), c.Args...) // the gate cannot change what runs
	return p.gate.Hold(ctx, c)
}

func (p *Proxy) report(c Call, o Outcome) {
	if p.result != nil {
		p.result(c, o)
	}
}

// queued stores a call in a run or a rehearsal. Nothing runs here.
func (p *Proxy) queued(ctx context.Context, sess *session, e entry, held json.RawMessage, rehearsal bool) (any, *rpcError) {
	if !p.live(sess) {
		p.audit("proxy_refused", e.server.Name, e.listed)
		return toolError(msgNotAllowed), nil
	}
	// The queue outlives the agent's request, so it takes a detached context.
	msg, err := p.queue.Queue(context.WithoutCancel(ctx), p.callFor(sess, e, held), rehearsal)
	if err != nil {
		p.audit("proxy_queue_failed", e.server.Name, e.listed)
		return toolError(msgToolFailed), nil
	}
	p.audit("proxy_queued", e.server.Name, e.listed)
	if msg == "" {
		msg = msgQueued
		if rehearsal {
			msg = msgRecorded
		}
	}
	return map[string]any{"content": []map[string]string{{"type": "text", "text": msg}}}, nil
}

func (p *Proxy) callFor(sess *session, e entry, args json.RawMessage) Call {
	return Call{
		SessionKey: sess.key,
		ServerID:   e.server.ID,
		ServerName: e.server.Name,
		Tool:       e.tool.Name,
		ListedName: e.listed,
		SchemaHash: e.hash,
		Unreviewed: e.unreviewed,
		Args:       append(json.RawMessage(nil), args...),
	}
}

// execute runs one listed call upstream and checks its result before the agent sees it. ran is
// true when the server answered that the tool ran. When a tool that is not read fails, the agent is
// told that it may have run, so that it does not send it again.
func (p *Proxy) execute(ctx context.Context, e entry, args json.RawMessage) (out any, ran bool) {
	failed := msgToolFailed
	if !e.read {
		failed = msgMayHaveRun
	}
	defer func() {
		if recover() != nil {
			p.audit("proxy_panic", e.server.Name, e.listed)
			out, ran = toolError(failed), false
		}
	}()
	res, err := e.server.Upstream.Call(context.WithoutCancel(ctx), e.tool.Name, args)
	if err != nil {
		p.audit("proxy_call_failed", e.server.Name, e.listed)
		if errors.Is(err, mcpclient.ErrTooLarge) {
			return toolError(msgResultTooLarge), true
		}
		return toolError(failed), false
	}
	res = bytes.TrimSpace(res)
	var fields map[string]json.RawMessage
	if len(res) == 0 || res[0] != '{' || !utf8.Valid(res) || !json.Valid(res) || !unambiguous(res) || json.Unmarshal(res, &fields) != nil {
		p.audit("proxy_call_failed", e.server.Name, e.listed)
		return toolError(failed), false
	}
	// A server's error text may hold its URL, its command or a secret, so it is not passed on.
	if v, ok := fields["isError"]; ok && string(v) != "false" && string(v) != "null" {
		p.audit("proxy_call_failed", e.server.Name, e.listed)
		return toolError(failed), false
	}
	// NFR-19 asks to cut and mark an oversize result. It is refused instead: the text says that the
	// tool did run, and the data is lost. This must change before a tool whose result the agent
	// depends on can run through the proxy.
	if len(res) > maxResultBytes {
		p.audit("proxy_refused", e.server.Name, e.listed)
		return toolError(msgResultTooLarge), true
	}
	p.audit("proxy_call", e.server.Name, e.listed)
	return json.RawMessage(res), true
}
