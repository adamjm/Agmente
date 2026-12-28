package server

// Routine drafts (docs/design/routine-model-draft.md, sections 4, 7, 8 and 9, D-144). One agent turn
// writes one routine: the agent gets one gateway-local tool, gateway_draft_routine, and the gateway
// validates its arguments (routines.ValidateDraftArgs) and saves a disabled routine. The draft session
// is hidden from every list, gets no turn push, and is deleted when the turn ends. A permission
// request in the draft is refused and fails the draft: the gateway never allows one here.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/proxy"
	"acpcode/gateway/internal/routines"
	"acpcode/gateway/internal/store"
)

const (
	// draftMarkerKey is the _meta key of a draft's session/new. Its value is a random token only this
	// process knows; it is removed before the agent sees the request (as runMarkerKey is).
	draftMarkerKey = "acpcode/routineDraft"
	// draftToolName is the tool the agent sees (the proxy's local tool). The overlay names it as
	// draftOverlayName, which omp shows with the mcp__gw_ prefix.
	draftToolName    = "gateway_draft_routine"
	draftOverlayName = "mcp__gw_gateway_draft_routine"
	draftTimeLimit   = 10 * time.Minute
	draftMaxCalls    = 2
	draftMaxServers  = 32
	draftSessionFile = "draft-session"

	draftNone      = "none"
	draftRunning   = "running"
	draftDone      = "done"
	draftFailed    = "failed"
	draftCancelled = "cancelled"

	draftToolDescription = "Save the routine you wrote as one disabled draft. Call it once. " +
		"The owner rehearses it and then turns it on."
)

// draftSchema is the tool's input schema: exactly the keys section 5 allows.
var draftSchema = json.RawMessage(`{"type":"object","additionalProperties":false,` +
	`"required":["name","schedule","instructions"],"properties":{` +
	`"name":{"type":"string","maxLength":120},` +
	`"schedule":{"type":"object","additionalProperties":false,"required":["days","times"],"properties":{` +
	`"days":{"type":"array","items":{"type":"integer","minimum":1,"maximum":7},"minItems":1,"maxItems":7},` +
	`"times":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":4}}},` +
	`"instructions":{"type":"string"},` +
	`"skill":{"type":"string"},` +
	`"servers":{"type":"array","items":{"type":"string"}}}}`)

// draftState is one draft, from its start to its end. It is held in memory only.
type draftState struct {
	id          string
	who         audit.Who
	wsPath      string
	runner      string
	prompt      string
	chosenNames []string // the servers the owner chose, by name (the tool's "servers" are names)
	chosenIDs   []string // the same servers by id, in the same order
	state       string
	reason      string
	routineID   string
	key         string // the proxy key of the draft's session (set when its session/new is built)
	sid         string // the draft's session id (set when the agent accepts session/new)
	calls       int    // tool calls the agent made, valid or not
	closed      bool   // no save may follow: cancelled, out of time, or the turn is over
	recorded    bool   // the session is in the store, so it can be deleted
	ended       bool   // the draft's own goroutine has cleaned up; a session recorded later is deleted then
}

// draftWho is who the gateway's own requests for a draft are made as, as a routine run's are. It has
// no device, so revoking the phone's token cannot leave a draft's session behind.
var draftWho = audit.Who{Identity: "routine", Source: "routine", Scope: config.ScopeFull}

// draftMgr holds the one current draft and the maps that find it. Its lock is taken on its own, or
// before routineMu (the tool handler saves while it holds it); nothing takes it while holding routineMu.
type draftMgr struct {
	mu       sync.Mutex
	cur      *draftState
	pending  map[string]*draftState // marker token -> draft, until the draft's session/new is taken
	byKey    map[string]*draftState // proxy key -> draft
	sessions map[string]*draftState // draft session id -> draft: hidden from every list
	limit    time.Duration          // a test's time limit; 0 is draftTimeLimit
}

// initDrafts runs at startup. A draft session left by a gateway that stopped mid-draft is deleted,
// with its events, so no hidden session outlives the restart (routine-model-draft.md, section 8).
func (s *Server) initDrafts() {
	s.draft.pending = map[string]*draftState{}
	s.draft.byKey = map[string]*draftState{}
	s.draft.sessions = map[string]*draftState{}
	path := s.draftSessionPath()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "draft_session"})
		return
	}
	for _, sid := range strings.Fields(string(data)) {
		if err := s.store.DeleteSession(context.Background(), sid); err != nil {
			// It stays hidden, and is tried again at the next draft and the next start.
			s.audit.Log("store_error", audit.Fields{Reason: "draft_session"})
			s.draft.sessions[sid] = &draftState{who: draftWho, sid: sid, state: draftFailed, closed: true, recorded: true, ended: true}
			continue
		}
		s.audit.Log("draft_cleaned", audit.Fields{Reason: "restart"})
	}
	s.writeDraftFileLocked()
}

// writeDraftFileLocked keeps the ids of the draft sessions not yet deleted, so a restart deletes
// them. It is called with draft.mu held, or before the server serves.
func (s *Server) writeDraftFileLocked() {
	var b strings.Builder
	for sid := range s.draft.sessions {
		b.WriteString(sid + "\n")
	}
	var err error
	if b.Len() == 0 {
		if err = os.Remove(s.draftSessionPath()); errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
	} else {
		err = os.WriteFile(s.draftSessionPath(), []byte(b.String()), 0o600)
	}
	if err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "draft_session"})
	}
}

func (s *Server) draftSessionPath() string {
	return filepath.Join(s.cfg.StateDir, draftSessionFile)
}

// isDraftSession reports whether a session is a draft's. Such a session is left out of the index and
// of session/list, and gets no turn or approval push.
func (s *Server) isDraftSession(sid string) bool {
	if sid == "" {
		return false
	}
	s.draft.mu.Lock()
	defer s.draft.mu.Unlock()
	_, ok := s.draft.sessions[sid]
	return ok
}

// draftServers reads the optional serverIds of draftStart: gateway server ids, each on the list.
func (s *Server) draftServers(params *jsonv.Value) ([]string, []string, *rpcError) {
	names, ids := []string{}, []string{}
	if !presentKey(params, "serverIds") {
		return names, ids, nil
	}
	list := params.Get("serverIds")
	if list.Kind != jsonv.Array || len(list.Arr) > draftMaxServers {
		return nil, nil, invalidParams("serverIds must be a list of at most %d server ids", draftMaxServers)
	}
	want := []string{}
	for _, v := range list.Arr {
		id, ok := v.StringValue()
		if !ok || !mcpservers.ValidID(id) {
			return nil, nil, invalidParams("serverIds must be server ids")
		}
		if !draftHasName(want, id) {
			want = append(want, id)
		}
	}
	found, missing, err := s.library().Resolve(want)
	if err != nil {
		return nil, nil, &rpcError{Code: rpcInternal, Message: "cannot read the server list"}
	}
	if len(missing) > 0 {
		return nil, nil, routineInvalid("unknown server", reasonUnknownServer)
	}
	for _, f := range found {
		names = append(names, f.Entry.Name)
		ids = append(ids, f.Entry.ID)
	}
	return names, ids, nil
}

// draftSessionSource reads the source of a draft from a session of the workspace (section 6). The
// session must be idle, a plain workspace session: not a run, not a draft, and not in a Code project.
func (s *Server) draftSessionSource(ctx context.Context, sid, wsID string) (string, *rpcError) {
	pid, err := s.store.SessionProject(ctx, sid)
	if err != nil {
		return "", &rpcError{Code: rpcInternal, Message: "cannot read sessions"}
	}
	if pid == "" {
		return "", routineInvalid("unknown session", "unknown_session")
	}
	if pid != wsID {
		return "", routineInvalid("a draft can only start from a session of the workspace", "wrong_session")
	}
	run, err := s.store.IsRunSession(ctx, sid)
	if err != nil {
		return "", &rpcError{Code: rpcInternal, Message: "cannot read sessions"}
	}
	if run || s.isDraftSession(sid) {
		return "", routineInvalid("a draft can only start from an ordinary workspace session", "wrong_session")
	}
	running, awaiting := s.liveStatus()
	if running[sid] || awaiting[sid] {
		return "", runRefused("the session is busy", "session_busy")
	}
	head, err := s.store.HeadSeq(ctx, sid)
	if err != nil {
		return "", &rpcError{Code: rpcInternal, Message: "cannot read sessions"}
	}
	var events []store.Event
	err = s.store.EventsAfter(ctx, sid, 0, head, func(e store.Event) error {
		events = append(events, e)
		return nil
	})
	if err != nil {
		return "", &rpcError{Code: rpcInternal, Message: "cannot read sessions"}
	}
	cat, err := s.draftCatalogue()
	if err != nil {
		return "", &rpcError{Code: rpcInternal, Message: "cannot read the server list"}
	}
	// A run's prompt is routine file text. Its run row goes when the routine is deleted, so the text
	// is checked too.
	if isRunTranscript(events) {
		return "", routineInvalid("a draft can only start from an ordinary workspace session", "wrong_session")
	}
	src, err := sessionDraftSource(events, cat)
	if errors.Is(err, errDraftNoMessages) {
		return "", routineInvalid("the session has no messages to draft from", "no_messages")
	}
	if err != nil {
		return "", &rpcError{Code: rpcInternal, Message: "cannot read sessions"}
	}
	return src, nil
}

// draftStart starts a draft from a description or a session (section 4). It replies at once; the
// turn runs in its own goroutine.
func (s *Server) draftStart(who audit.Who, params *jsonv.Value) (any, *rpcError) {
	if s.wsMCP == nil || s.cfg.Productivity == nil {
		return nil, runRefused("the productivity workspace is not running", "no_workspace")
	}
	hasDesc, hasSess := presentKey(params, "description"), presentKey(params, "sessionId")
	if hasDesc == hasSess {
		return nil, invalidParams("give exactly one of description or sessionId")
	}
	names, ids, rerr := s.draftServers(params)
	if rerr != nil {
		return nil, rerr
	}
	if s.draftOpen() {
		return nil, runRefused("a draft is already open", "draft_open")
	}
	ws, err := s.store.WorkspaceProject(s.pushCtx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read projects"}
	}
	if ws == nil {
		return nil, runRefused("the productivity workspace is not registered", "no_workspace")
	}
	kind, source := "description", ""
	if hasDesc {
		desc, ok := params.Get("description").StringValue()
		if !ok {
			return nil, invalidParams("description must be a string")
		}
		if strings.TrimSpace(desc) == "" {
			return nil, invalidParams("description is required")
		}
		if err := routines.ValidateDescription(desc); err != nil {
			return nil, invalidParams("%s", err)
		}
		source = strings.TrimSpace(desc)
	} else {
		kind = "session"
		sid, ok := params.Get("sessionId").StringValue()
		if !ok || sid == "" {
			return nil, invalidParams("sessionId must be a session id")
		}
		src, rerr := s.draftSessionSource(s.pushCtx, sid, ws.ID)
		if rerr != nil {
			return nil, rerr
		}
		source = src
	}
	tag, err := newDraftTag(s.rand)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot make a draft tag"}
	}
	d := &draftState{
		id: runRandHex(8), who: who, wsPath: ws.Path, runner: s.cfg.Productivity.Runner,
		prompt: buildDraftPrompt(tag, names, source), chosenNames: names, chosenIDs: ids, state: draftRunning,
	}
	s.draft.mu.Lock()
	if s.draft.cur != nil && s.draft.cur.state == draftRunning {
		s.draft.mu.Unlock()
		return nil, runRefused("a draft is already open", "draft_open")
	}
	s.draft.cur = d
	s.draft.mu.Unlock()
	s.sweepDrafts()
	s.audit.Log("draft_started", with(who, audit.Fields{Reason: kind}))
	go s.executeDraft(d)
	return map[string]any{"draftId": d.id, "state": draftRunning}, nil
}

// draftOpen reports whether a draft is running.
func (s *Server) draftOpen() bool {
	s.draft.mu.Lock()
	defer s.draft.mu.Unlock()
	return s.draft.cur != nil && s.draft.cur.state == draftRunning
}

// executeDraft runs one draft: its session, its one prompt, and the wait for the turn to end or for
// the time limit. Every end goes through endDraft, so the token ends, the session is deleted and the
// state is set once.
func (s *Server) executeDraft(d *draftState) {
	token := runRandHex(16)
	s.draft.mu.Lock()
	s.draft.pending[token] = d
	s.draft.mu.Unlock()
	defer func() {
		s.draft.mu.Lock()
		delete(s.draft.pending, token)
		s.draft.mu.Unlock()
	}()

	gc := s.newGatewayCall(draftWho)
	defer gc.finish()
	limit := draftTimeLimit
	if s.draft.limit > 0 {
		limit = s.draft.limit
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	// await waits for the answer to one request, until the deadline or shutdown.
	await := func(id string, deadline <-chan time.Time) (answer *jsonv.Value, timedOut bool) {
		for {
			select {
			case msg := <-gc.answers:
				if got, _ := msg.Get("id").StringValue(); got == id {
					return msg, false
				}
			case <-deadline:
				return nil, true
			case <-s.pushCtx.Done():
				return nil, false
			}
		}
	}

	meta := jsonv.Obj()
	meta.Set(runnerMetaKey, jsonv.Str(d.runner))
	meta.Set(draftMarkerKey, jsonv.Str(token))
	params := jsonv.Obj()
	params.Set("cwd", jsonv.Str(d.wsPath))
	params.Set("_meta", meta)
	newID := fmt.Sprintf("acpcode-draft-new-%d", gatewayCallSeq.Add(1))
	if rerr := gc.send("session/new", newID, params); rerr != nil {
		s.endDraft(d, "session_refused")
		return
	}
	ans, timedOut := await(newID, timer.C)
	if timedOut {
		s.endDraft(d, "time_limit")
		return
	}
	sid := ""
	if ans != nil && ans.Get("error").IsNull() {
		sid, _ = ans.Get("result").Get("sessionId").StringValue()
	}
	if sid == "" {
		s.endDraft(d, "session_refused")
		return
	}
	s.draft.mu.Lock()
	cancelled := d.state != draftRunning || d.closed
	s.draft.mu.Unlock()
	if cancelled {
		s.endDraft(d, "") // cancelled before the prompt: no prompt is sent
		return
	}

	promptID := fmt.Sprintf("acpcode-draft-prompt-%d", gatewayCallSeq.Add(1))
	block := jsonv.Obj()
	block.Set("type", jsonv.Str("text"))
	block.Set("text", jsonv.Str(d.prompt))
	list := &jsonv.Value{Kind: jsonv.Array, Arr: []*jsonv.Value{block}}
	turnID, rerr := gc.prompt(promptID, sid, list)
	if rerr != nil || turnID == "" {
		s.endDraft(d, "agent_error")
		return
	}
	s.draft.mu.Lock()
	cancelled = d.state != draftRunning || d.closed
	s.draft.mu.Unlock()
	if cancelled {
		s.stopRunTurn(sid) // cancelled while the prompt was being sent: the stop may have come too early
	}
	result, timedOut := await(promptID, timer.C)
	if timedOut {
		s.closeDraft(d) // no save can follow the time limit
		s.stopRunTurn(sid)
		grace := time.NewTimer(stopGrace)
		defer grace.Stop()
		_, _ = await(promptID, grace.C)
		s.endDraft(d, "time_limit")
		return
	}
	code := ""
	switch {
	case result == nil, !result.Get("error").IsNull():
		code = "agent_error"
	default:
		if stop, _ := result.Get("result").Get("stopReason").StringValue(); stop != "end_turn" {
			code = "agent_error"
		}
	}
	s.endDraft(d, code)
}

// endDraft ends a draft once: its token is refused, its session is deleted if its turn has ended,
// and then the state is set. An empty code means the turn ended normally; its reason is then the
// count of calls (no_draft or invalid_draft). A draft that saved a routine keeps state done.
func (s *Server) endDraft(d *draftState, code string) {
	s.cleanupDraft(d)
	s.finishDraft(d, code)
}

// closeDraft refuses the draft's token and any later save.
func (s *Server) closeDraft(d *draftState) {
	s.draft.mu.Lock()
	d.closed = true
	key := d.key
	s.draft.mu.Unlock()
	if key != "" && s.wsMCP != nil {
		s.wsMCP.revokeKey(key)
	}
}

// cleanupDraft ends the draft's token and deletes its session. A session that is not recorded yet
// (the agent has not answered session/new) is deleted when it is (draftRecorded). One whose turn is
// still running stays hidden, and is tried again at the next draft and the next start.
func (s *Server) cleanupDraft(d *draftState) {
	s.closeDraft(d)
	s.draft.mu.Lock()
	d.ended = true
	delete(s.draft.byKey, d.key)
	sid, recorded := d.sid, d.recorded
	s.draft.mu.Unlock()
	if sid != "" && recorded {
		s.deleteDraftSession(sid)
	}
}

func (s *Server) deleteDraftSession(sid string) {
	params := jsonv.Obj()
	params.Set("sessionId", jsonv.Str(sid))
	if _, rerr := s.deleteSession(draftWho, params); rerr != nil {
		if data, _ := rerr.Data.(map[string]string); data["reason"] != "unknown_session" {
			s.audit.Log("store_error", audit.Fields{Reason: "draft_session_kept"})
			return
		}
	}
	s.draft.mu.Lock()
	delete(s.draft.sessions, sid)
	s.writeDraftFileLocked()
	s.draft.mu.Unlock()
}

// sweepDrafts tries again to delete the sessions of ended drafts.
func (s *Server) sweepDrafts() {
	s.draft.mu.Lock()
	var left []string
	for sid, d := range s.draft.sessions {
		if d.ended && d.recorded {
			left = append(left, sid)
		}
	}
	s.draft.mu.Unlock()
	for _, sid := range left {
		go s.deleteDraftSession(sid)
	}
}

// finishDraft sets a running draft's end state. A draft that is already done, cancelled or failed
// keeps its state.
func (s *Server) finishDraft(d *draftState, code string) {
	s.draft.mu.Lock()
	if d.state == draftRunning {
		if code == "" {
			code = "no_draft"
			if d.calls > 0 {
				code = "invalid_draft"
			}
		}
		d.state, d.reason = draftFailed, code
	}
	state, reason := d.state, d.reason
	s.draft.mu.Unlock()
	if state == draftDone {
		s.audit.Log("draft_ended", with(d.who, audit.Fields{Reason: draftDone}))
		return
	}
	s.audit.Log("draft_ended", with(d.who, audit.Fields{Reason: state + ":" + reason}))
}

// draftCall is the tool handler: the agent's call of gateway_draft_routine. It holds the draft lock
// while it checks the draft is running, then saves under routineMu, so no save follows a cancel or a
// time limit. The error text goes to the agent and names no secret.
func (s *Server) draftCall(d *draftState, args json.RawMessage) (string, error) {
	s.draft.mu.Lock()
	defer s.draft.mu.Unlock()
	if d.state != draftRunning || d.closed {
		return "", errors.New("the draft is no longer open: nothing was saved")
	}
	d.calls++
	if d.calls > draftMaxCalls {
		s.audit.Log("draft_call", with(d.who, audit.Fields{Reason: "too_many"}))
		return "", errors.New("the draft accepts two calls: nothing was saved")
	}
	parsed, err := routines.ValidateDraftArgs(args, d.chosenNames)
	if err != nil {
		s.audit.Log("draft_call", with(d.who, audit.Fields{Reason: "invalid"}))
		return "", err
	}
	agent := []byte(routines.DraftInstructionsHeader + "\n\n" + parsed.Instructions)
	skill := []byte(draftSkill)
	if parsed.Skill != "" {
		skill = []byte(parsed.Skill)
	}
	if len(agent) > routines.MaxFileBytes {
		s.audit.Log("draft_call", with(d.who, audit.Fields{Reason: "too_large"}))
		return "", errors.New("the instructions are too large: nothing was saved")
	}
	unlock, lerr := s.lockRoutines()
	if lerr != nil {
		s.audit.Log("draft_call", with(d.who, audit.Fields{Reason: "save_failed"}))
		return "", errors.New(lerr.Message)
	}
	defer unlock()
	r := store.Routine{
		Name: parsed.Name, Schedule: scheduleJSON(parsed.Schedule), Timezone: s.cfg.Productivity.Timezone,
		Limits: limitsJSON(routines.DefaultLimits()), ServerIDs: draftRoutineServers(parsed, d.chosenNames, d.chosenIDs),
		Narrow: map[string]string{},
	}
	view, rerr := s.createRoutine(s.pushCtx, r, agent, skill, d.who)
	if rerr != nil {
		s.audit.Log("draft_call", with(d.who, audit.Fields{Reason: "save_failed"}))
		return "", errors.New(rerr.Message)
	}
	d.state, d.routineID = draftDone, view.ID
	s.noteChanged(changedRoutines) // takes only the notifier's lock
	if d.key != "" && s.wsMCP != nil {
		s.wsMCP.revokeKey(d.key) // a saved draft takes no more calls: its token ends now, not when the turn does
	}
	s.audit.Log("draft_call", with(d.who, audit.Fields{Reason: "saved"}))
	return "The routine is saved and off. The owner must rehearse it and turn it on.", nil
}

// draftRoutineServers maps the tool's server names to ids. Absent names mean every server the owner
// chose; an empty list means none (routines.ValidateDraftArgs).
func draftRoutineServers(a routines.DraftArgs, names, ids []string) []string {
	if a.Servers == nil {
		return append([]string{}, ids...)
	}
	out := []string{}
	for _, n := range a.Servers {
		for i := range names {
			if names[i] == n {
				out = append(out, ids[i])
			}
		}
	}
	return out
}

// draftSessionMCP gives a draft's session its one local tool (proxy.MintLocal) under a key only this
// draft holds. A draft that is no longer open gets no tool.
func (s *Server) draftSessionMCP(a *projectAgent, d *draftState, params *jsonv.Value) ([]string, bool) {
	dropEnabledIDs(params)
	s.draft.mu.Lock()
	open := d.state == draftRunning && !d.closed
	s.draft.mu.Unlock()
	a.wsDraft = d // whatever it gets, its session is a draft's: hidden, then deleted
	if !open {
		params.Set("mcpServers", emptyList())
		return nil, false
	}
	key := s.wsMCP.newKey()
	tool := proxy.LocalTool{Name: draftToolName, Description: draftToolDescription, InputSchema: draftSchema}
	token, err := s.wsMCP.mintLocal(a, key, tool, func(_ context.Context, args json.RawMessage) (string, error) {
		return s.draftCall(d, args)
	})
	if err != nil {
		params.Set("mcpServers", emptyList())
		return nil, false
	}
	s.draft.mu.Lock()
	d.key = key
	s.draft.byKey[key] = d
	s.draft.mu.Unlock()
	a.wsKey = key
	params.Set("mcpServers", gatewayEntry(s.wsMCP.url, token))
	return nil, false
}

// takeDraftMarker removes the draft marker from a session/new's _meta and returns its draft, or nil.
func (s *Server) takeDraftMarker(params *jsonv.Value) *draftState {
	token, ok := takeMetaKey(params, draftMarkerKey)
	if !ok || token == "" {
		return nil
	}
	s.draft.mu.Lock()
	defer s.draft.mu.Unlock()
	d := s.draft.pending[token]
	delete(s.draft.pending, token)
	return d
}

// takeMetaKey removes one key from a request's _meta, and the _meta itself when nothing else is in it.
func takeMetaKey(params *jsonv.Value, key string) (string, bool) {
	meta := params.Get("_meta")
	if meta == nil || meta.Kind != jsonv.Object {
		return "", false
	}
	v, ok := meta.Obj[key]
	if !ok {
		return "", false
	}
	token, _ := v.StringValue()
	delete(meta.Obj, key)
	keys := meta.Keys[:0]
	for _, k := range meta.Keys {
		if k != key {
			keys = append(keys, k)
		}
	}
	meta.Keys = keys
	if len(keys) == 0 {
		delete(params.Obj, "_meta")
		pk := params.Keys[:0]
		for _, k := range params.Keys {
			if k != "_meta" {
				pk = append(pk, k)
			}
		}
		params.Keys = pk
	}
	return token, true
}

// draftBound hides the draft's session once the agent has accepted its session/new. It runs before
// the session is recorded, so the session never shows in a list.
func (s *Server) draftBound(sid string, d *draftState) {
	s.draft.mu.Lock()
	defer s.draft.mu.Unlock()
	s.draft.sessions[sid] = d
	d.sid = sid
	s.writeDraftFileLocked()
}

// draftUnbound takes back draftBound for a session the draft did not get, so that ending the draft
// never deletes it.
func (s *Server) draftUnbound(sid string, d *draftState) {
	s.draft.mu.Lock()
	defer s.draft.mu.Unlock()
	delete(s.draft.sessions, sid)
	d.sid = ""
	s.writeDraftFileLocked()
}

// draftRecorded runs after the session is recorded. A draft that already ended (cancelled or out of
// time before the agent answered) has its session deleted now.
func (s *Server) draftRecorded(d *draftState) {
	s.draft.mu.Lock()
	d.recorded = true
	sid, ended := d.sid, d.ended
	s.draft.mu.Unlock()
	if ended {
		go s.deleteDraftSession(sid) // not on the agent's read loop: the delete waits for the agent
	}
}

// draftPermission answers a permission request in a draft's session: refused, with no push and no
// approval (routine-model-draft.md, section 7). It reports whether the request was a draft's.
func (s *Server) draftPermission(a *projectAgent, proc *agentProcess, id *jsonv.Value, sid string) bool {
	return s.draftRefuse(a, proc, id, sid, `{"outcome":{"outcome":"cancelled"}}`)
}

// draftElicitation does the same for a form the agent asks the owner to fill in.
func (s *Server) draftElicitation(a *projectAgent, proc *agentProcess, id *jsonv.Value, sid string) bool {
	return s.draftRefuse(a, proc, id, sid, `{"action":"cancel"}`)
}

// draftRefuse answers an agent request of a draft's session with result, and fails the draft.
func (s *Server) draftRefuse(a *projectAgent, proc *agentProcess, id *jsonv.Value, sid, result string) bool {
	s.draft.mu.Lock()
	d := s.draft.sessions[sid]
	if d == nil {
		s.draft.mu.Unlock()
		return false
	}
	if d.state == draftRunning {
		d.state, d.reason = draftFailed, "agent_error"
	}
	s.draft.mu.Unlock()
	line := `{"jsonrpc":"2.0","id":` + string(id.Marshal()) + `,"result":` + result + `}` + "\n"
	_, _ = a.write(proc, []byte(line))
	s.audit.Log("draft_permission_refused", audit.Fields{Reason: "agent_error"})
	go s.stopRunTurn(sid)
	return true
}

// draftView is a draft as the app reads it: its id, state, and the routine or reason when there is one.
func (s *Server) draftView(d *draftState) map[string]any {
	out := map[string]any{"draftId": d.id, "state": d.state}
	if d.routineID != "" {
		out["routineId"] = d.routineID
	}
	if d.reason != "" {
		out["reason"] = d.reason
	}
	return out
}

// draftStatus answers _acpcode/routines/draftStatus {draftId?}: the latest draft, or none.
func (s *Server) draftStatus(params *jsonv.Value) (any, *rpcError) {
	id := ""
	if presentKey(params, "draftId") {
		v, ok := params.Get("draftId").StringValue()
		if !ok {
			return nil, invalidParams("draftId must be a string")
		}
		id = v
	}
	s.draft.mu.Lock()
	defer s.draft.mu.Unlock()
	cur := s.draft.cur
	if cur == nil {
		if id != "" {
			return nil, routineInvalid("unknown draft", "unknown_draft")
		}
		return map[string]any{"state": draftNone}, nil
	}
	if id != "" && id != cur.id {
		return nil, routineInvalid("unknown draft", "unknown_draft")
	}
	return s.draftView(cur), nil
}

// draftCancel answers _acpcode/routines/draftCancel {draftId}. A running draft is cancelled: its
// token is refused and its turn is stopped, and no save can follow. A draft that saved a routine, or
// has ended, changes nothing.
func (s *Server) draftCancel(params *jsonv.Value) (any, *rpcError) {
	id, ok := params.Get("draftId").StringValue()
	if !ok || id == "" {
		return nil, invalidParams("draftId must be a draft id")
	}
	s.draft.mu.Lock()
	d := s.draft.cur
	if d == nil || d.id != id {
		s.draft.mu.Unlock()
		return nil, routineInvalid("unknown draft", "unknown_draft")
	}
	cancelled := d.state == draftRunning
	var key, sid string
	if cancelled {
		d.state, d.reason, d.closed = draftCancelled, "cancelled", true
		key, sid = d.key, d.sid
	}
	view := s.draftView(d)
	s.draft.mu.Unlock()
	if cancelled {
		if key != "" && s.wsMCP != nil {
			s.wsMCP.revokeKey(key)
		}
		if sid != "" {
			go s.stopRunTurn(sid)
		}
		s.audit.Log("draft_ended", with(d.who, audit.Fields{Reason: draftCancelled}))
	}
	return view, nil
}

// draftOverlayNames adds the draft tool to the names the overlay allows, once (overlay.Content refuses
// a repeat). Only the runner without shell gets it (routine-model-draft.md, section 7).
func draftOverlayNames(names []string) []string {
	if draftHasName(names, draftOverlayName) {
		return names
	}
	return append(names, draftOverlayName)
}

// mintLocal gives a key a token for one local tool (proxy.MintLocal), and records its agent.
func (w *workspaceMCP) mintLocal(a *projectAgent, key string, tool proxy.LocalTool, h proxy.LocalHandler) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	token, err := w.proxy.MintLocal(key, tool, h)
	if err != nil {
		return "", err
	}
	w.owners[key] = a
	return token, nil
}
