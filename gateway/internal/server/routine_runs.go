package server

// Routine runs (D-143, D-144, D-149, plan 10.16 and 12.6). A run is one session in the productivity
// workspace, started with the first prompt of the routine's version. The run row is written before
// the session starts, so the row is the lock: one open run per routine, and a cap on runs at once.
// A run's proxy key is registered in s.runs, so its Asks calls are stored as proposals and never
// sent upstream (proxy_queue.go). The run ends when its turn ends, or at its time limit, with a stop
// of the turn.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	"github.com/coder/websocket"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/proposals"
	"acpcode/gateway/internal/push"
	"acpcode/gateway/internal/routines"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/toolrules"
)

// runMarkerKey is the _meta key a gateway-made run session/new carries. Its value is a random token
// that only this process knows, so a phone cannot start a run session by sending the key. It is
// removed before the agent sees the request.
const runMarkerKey = "acpcode/routineRun"

// maxRunsAtOnce caps the runs open at one time across every routine (D-143, a capacity refusal).
const maxRunsAtOnce = 2

// stopGrace is how long a run waits for its turn to end after it was stopped at its time limit.
const stopGrace = 2 * time.Minute

// runLaunch is a run session the gateway is starting: its run, its routine's servers and, once the
// proxy key exists, that key.
type runLaunch struct {
	run       runContext
	serverIDs []string
	rehearsal bool
	key       string // the proxy key, set when workspaceMCPForRequest builds the session/new
	session   string // the agent's session id, once it is made
}

// runLaunches holds the launches not yet taken by a session/new, and the gate that makes the open-run
// check and the row insert one step. timeLimit overrides a run's time limit (tests only, zero: use the
// routine's limit).
type runLaunches struct {
	mu        sync.Mutex
	pending   map[string]*runLaunch
	gate      sync.Mutex
	timeLimit time.Duration
}

func (r *runLaunches) add(token string, l *runLaunch) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending == nil {
		r.pending = map[string]*runLaunch{}
	}
	r.pending[token] = l
}

// take returns the launch for a token and forgets it, so a token is used once.
func (r *runLaunches) take(token string) *runLaunch {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.pending[token]
	delete(r.pending, token)
	return l
}

func (r *runLaunches) drop(token string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.pending, token)
}

// setKey records the proxy key of a launch, and returns it.
func (r *runLaunches) setKey(l *runLaunch, key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l.key = key
}

func (r *runLaunches) keyOf(l *runLaunch) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return l.key
}

// takeRunMarker removes the run marker from a session/new's _meta and returns its launch, or nil
// when there is no marker or it is not one this process issued. The key is removed in every case.
func (s *Server) takeRunMarker(params *jsonv.Value) *runLaunch {
	meta := params.Get("_meta")
	if meta == nil || meta.Kind != jsonv.Object {
		return nil
	}
	v, ok := meta.Obj[runMarkerKey]
	if !ok {
		return nil
	}
	token, _ := v.StringValue()
	delete(meta.Obj, runMarkerKey)
	keys := meta.Keys[:0]
	for _, k := range meta.Keys {
		if k != runMarkerKey {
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
	if token == "" {
		return nil
	}
	return s.launches.take(token)
}

// runSessionMCP gives a run session its one MCP server: the proxy, with a token in run mode (or
// rehearsal mode), limited to the routine's servers and narrowing (FR-53, FR-60, D-141). The key is
// registered for the run's Asks calls. No server id is stored for the session: a later load of it
// gets no tools, also after the routine is deleted or the gateway crashed mid-start.
func (s *Server) runSessionMCP(a *projectAgent, l *runLaunch, params *jsonv.Value) ([]string, bool) {
	dropEnabledIDs(params)
	key := s.wsMCP.newKey()
	mode := toolrules.ModeRun
	if l.rehearsal {
		mode = toolrules.ModeRehearsal
	}
	s.launches.setKey(l, key)
	if !l.rehearsal {
		l.run.Reads = &runReads{}
	}
	s.runs.set(key, l.run)
	token := s.wsMCP.mintRun(a, key, l.serverIDs, mode, l.run.Narrow, l.run.MaxActions, l.run.Reads)
	if !l.rehearsal {
		s.attachNoteTool(key, l.run) // a rehearsal keeps no notes (run_note.go)
	}
	a.wsKey = key
	params.Set("mcpServers", gatewayEntry(s.wsMCP.url, token))
	return nil, false
}

// mintMode is mint for a session of a given mode (proxy.MintMode).
func (w *workspaceMCP) mintMode(a *projectAgent, key string, ids []string, mode toolrules.Mode) (string, []string) {
	servers, kept := w.workspaceServers(ids)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.owners[key] = a
	return w.proxy.MintMode(key, servers, mode), kept
}

// mintRun is mint for a routine run or rehearsal (proxy.MintRun).
func (w *workspaceMCP) mintRun(a *projectAgent, key string, ids []string, mode toolrules.Mode, narrow map[string]string, maxWrites int, reads *runReads) string {
	servers, _ := w.workspaceServers(ids)
	if reads != nil {
		w.s.recordReads(servers, reads)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.owners[key] = a
	return w.proxy.MintRun(key, servers, mode, narrow, maxWrites)
}

// startRun starts one run of a routine by hand or for a rehearsal. The slot of a manual run is unique,
// so it is never refused as a repeat. A rehearsal does not need a rehearsed version (D-144). The
// refusal reasons are run_open (the routine has a run open), capacity (maxRunsAtOnce runs are open),
// not_rehearsed (the current version has not passed a rehearsal) and the others that startRunSlot
// names. It returns the run id once the row is written; the session starts in the background.
func (s *Server) startRun(ctx context.Context, routineID, trigger string, rehearsal bool) (string, *rpcError) {
	slot := "manual-" + runRandHex(8)
	if rehearsal {
		trigger = store.TriggerRehearsal
	} else if trigger != store.TriggerSchedule && trigger != store.TriggerCatchUp {
		trigger = store.TriggerManual
	}
	return s.startRunSlot(ctx, routineID, trigger, slot, rehearsal)
}

// startRunSlot is startRun for one slot. The scheduler calls it with the slot it is running.
func (s *Server) startRunSlot(ctx context.Context, routineID, trigger, slot string, rehearsal bool) (string, *rpcError) {
	if s.cfg.Productivity == nil || s.wsMCP == nil {
		return "", runRefused("the productivity workspace is not running", "no_workspace")
	}
	// routineMu, then the run gate (the order deleteRoutine uses): a save or a switch cannot land
	// between reading the routine here and writing the run row.
	unlock, lerr := s.lockRoutines()
	if lerr != nil {
		return "", lerr
	}
	defer unlock()
	gate := &s.launches.gate
	gate.Lock()
	defer gate.Unlock()

	routine, err := s.store.GetRoutine(ctx, routineID)
	if err != nil {
		return "", &rpcError{Code: rpcInternal, Message: "cannot read routines"}
	}
	if routine == nil {
		return "", &rpcError{Code: rpcInvalidParams, Message: "unknown routine", Data: map[string]string{"reason": "unknown_routine"}}
	}
	// The scheduler listed the routine a moment ago; it may have been switched off since.
	if (trigger == store.TriggerSchedule || trigger == store.TriggerCatchUp) && !routine.Enabled {
		return "", runRefused("this routine is off", "disabled")
	}
	open, err := s.store.RunningRuns(ctx)
	if err != nil {
		return "", &rpcError{Code: rpcInternal, Message: "cannot read runs"}
	}
	for _, r := range open {
		if r.RoutineID == routineID {
			return "", runRefused("this routine already has a run open", "run_open")
		}
	}
	if len(open) >= maxRunsAtOnce {
		return "", runRefused("too many runs are open", "capacity")
	}
	if !rehearsal && (routine.CurrentVersion < 1 || routine.RehearsedVersion != routine.CurrentVersion) {
		return "", runRefused("this version has not passed a rehearsal", "not_rehearsed")
	}
	versions, err := s.store.RoutineVersions(ctx, routineID)
	if err != nil {
		return "", &rpcError{Code: rpcInternal, Message: "cannot read routines"}
	}
	var digest string
	for _, v := range versions {
		if v.Version == routine.CurrentVersion {
			digest = v.SHA256
		}
	}
	rs, err := routines.NewStore(s.cfg.StateDir)
	if err != nil {
		return "", runRefused("the routine files cannot be read", "version_unreadable")
	}
	agent, skill, extras, err := rs.ReadVersionSkills(routineID, routine.CurrentVersion, digest)
	_ = rs.Close()
	if err != nil {
		return "", runRefused("the routine files cannot be read", "version_unreadable")
	}
	ws, err := s.store.WorkspaceProject(ctx)
	if err != nil {
		return "", &rpcError{Code: rpcInternal, Message: "cannot read projects"}
	}
	if ws == nil {
		return "", runRefused("the productivity workspace is not registered", "no_workspace")
	}
	limits, err := routines.ParseLimits([]byte(routine.Limits))
	if err != nil {
		return "", runRefused("the routine limits are not valid", "limits")
	}
	// The routine's runner (D-169): a workspace runner it names, else the default. A rehearsal runs
	// the same runner without its shell: the shell runner's bash and write do not go through the
	// proxy, so a rehearsal uses the no-shell runner of the same kind instead.
	runner := s.cfg.Productivity.Runner
	if routine.Runner != "" && s.workspaceRunnerKnown(routine.Runner) {
		runner = routine.Runner
	}
	if rehearsal && runner == s.cfg.Productivity.ShellRunner {
		runner = s.cfg.Productivity.Runner
	}
	runID := runRandHex(12)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	inserted, err := s.store.InsertRun(ctx, store.Run{
		ID: runID, RoutineID: routineID, Slot: slot, Trigger: trigger, Version: routine.CurrentVersion,
		State: store.RunRunning, Started: now,
	})
	if err != nil {
		return "", &rpcError{Code: rpcInternal, Message: "cannot record the run"}
	}
	if !inserted {
		return "", runRefused("this slot already has a run", "slot_taken")
	}
	s.noteChanged(changedRoutines)
	s.audit.Log("run_started", audit.Fields{Reason: trigger})
	plan := runPlan{
		runID: runID, routineID: routineID, version: routine.CurrentVersion, rehearsal: rehearsal,
		runner: runner, workspace: *ws, limits: limits, narrow: routine.Narrow, serverIDs: routine.ServerIDs,
		text: routines.FirstPromptSkills(agent, skill, extras),
	}
	go s.executeRun(s.pushCtx, plan)
	return runID, nil
}

// runRefused is a refusal of a run start, with its reason in data.reason (-32001).
func runRefused(message, reason string) *rpcError {
	return &rpcError{Code: rpcBusyRun, Message: message, Data: map[string]string{"reason": reason}}
}

// rpcBusyRun is the code of a run refusal: the state of the workspace, not of the request.
const rpcBusyRun = -32001

// runPlan is what executeRun needs, read before it starts.
type runPlan struct {
	runID     string
	routineID string
	version   int64
	rehearsal bool
	runner    string
	workspace store.Project
	limits    routines.LimitsSpec
	narrow    map[string]string
	serverIDs []string
	text      string
}

// executeRun starts the run's session and sends its first prompt, then waits for the turn to end or
// for its time limit, which counts from here, so an agent that never answers session/new also ends.
// A session the agent refuses, or a prompt it does not take, fails the run. Only a turn that ends
// with end_turn is done: a cancelled or cut-off rehearsal does not count as rehearsed.
func (s *Server) executeRun(ctx context.Context, p runPlan) {
	token := runRandHex(16)
	l := &runLaunch{
		run: runContext{
			RunID: p.runID, RoutineID: p.routineID, Rehearsal: p.rehearsal, Narrow: p.narrow,
			ExpiryHours: p.limits.ExpiryHours, MaxActions: p.limits.MaxActions,
		},
		serverIDs: p.serverIDs,
		rehearsal: p.rehearsal,
	}
	s.launches.add(token, l)
	defer s.launches.drop(token)
	var sid string
	// end refuses the run's proxy token from now on (FR-54). It runs before the run is recorded as
	// ended, so no call can be stored after the count.
	end := func() {
		if key := s.launches.keyOf(l); key != "" && s.wsMCP != nil {
			s.wsMCP.revokeKey(key)
			s.runs.drop(key)
		}
	}
	defer end()
	finish := func(state, code string) {
		end()
		if ctx.Err() != nil {
			return // shutting down: the run is failed as gateway_restart at the next start
		}
		s.finishRun(ctx, p, state, code)
	}

	gc := s.newGatewayCall(audit.Who{Identity: "routine", Source: "routine", Scope: config.ScopeFull})
	defer gc.finish()

	timeout := time.Duration(p.limits.RunMinutes) * time.Minute
	if s.launches.timeLimit > 0 {
		timeout = s.launches.timeLimit
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	// await waits for the answer to one request, until deadline or shutdown.
	await := func(id string, deadline <-chan time.Time) (answer *jsonv.Value, timedOut bool) {
		for {
			select {
			case msg := <-gc.answers:
				if got, _ := msg.Get("id").StringValue(); got == id {
					return msg, false
				}
			case <-deadline:
				return nil, true
			case <-ctx.Done():
				return nil, false
			}
		}
	}

	meta := jsonv.Obj()
	meta.Set(runnerMetaKey, jsonv.Str(p.runner))
	meta.Set(runMarkerKey, jsonv.Str(token))
	params := jsonv.Obj()
	params.Set("cwd", jsonv.Str(p.workspace.Path))
	params.Set("_meta", meta)
	newID := fmt.Sprintf("acpcode-run-new-%d", gatewayCallSeq.Add(1))
	if rerr := gc.send("session/new", newID, params); rerr != nil {
		finish(store.RunFailed, "session_refused")
		return
	}
	ans, timedOut := await(newID, timer.C)
	if timedOut {
		finish(store.RunFailed, "time_limit")
		return
	}
	if ans != nil && ans.Get("error").IsNull() {
		sid, _ = ans.Get("result").Get("sessionId").StringValue()
	}
	if sid == "" {
		finish(store.RunFailed, "session_refused")
		return
	}
	key := s.launches.keyOf(l)
	if key == "" {
		finish(store.RunFailed, "no_proxy") // not set up as a run session: it gets no prompt
		return
	}
	if c, ok := s.runs.get(key); ok {
		c.SessionID = sid
		s.runs.set(key, c)
	}
	if err := s.store.SetRunSession(ctx, p.runID, sid); err != nil {
		finish(store.RunFailed, "store")
		return
	}

	promptID := fmt.Sprintf("acpcode-run-prompt-%d", gatewayCallSeq.Add(1))
	prompt := jsonv.Obj()
	prompt.Set("type", jsonv.Str("text"))
	prompt.Set("text", jsonv.Str(p.text))
	list := &jsonv.Value{Kind: jsonv.Array, Arr: []*jsonv.Value{prompt}}
	turnID, rerr := gc.prompt(promptID, sid, list)
	if rerr != nil || turnID == "" {
		finish(store.RunFailed, "prompt_refused")
		return
	}

	result, timedOut := await(promptID, timer.C)
	if timedOut {
		s.stopRunTurn(sid)
		grace := time.NewTimer(stopGrace)
		defer grace.Stop()
		await(promptID, grace.C)
		finish(store.RunFailed, "time_limit")
		return
	}
	state, code := store.RunDone, ""
	switch {
	case result == nil:
		state, code = store.RunFailed, "no_answer"
	case !result.Get("error").IsNull():
		state, code = store.RunFailed, "agent_error"
	default:
		switch stop, _ := result.Get("result").Get("stopReason").StringValue(); stop {
		case "end_turn":
		case "cancelled":
			state, code = store.RunFailed, "cancelled"
		default:
			state, code = store.RunFailed, "not_finished"
		}
	}
	finish(state, code)
}

// stopRunTurn asks the gateway to stop the run's turn, as the owner's stop does (D-106). It answers
// nothing to anyone; the run waits for the turn to end.
func (s *Server) stopRunTurn(sid string) {
	msg := jsonv.Obj()
	msg.Set("jsonrpc", jsonv.Str("2.0"))
	msg.Set("id", jsonv.Str("acpcode-run-stop"))
	msg.Set("method", jsonv.Str("_acpcode/sessions/stop"))
	params := jsonv.Obj()
	params.Set("sessionId", jsonv.Str(sid))
	params.Set("scope", jsonv.Str("turn"))
	msg.Set("params", params)
	c := s.newGatewayCall(audit.Who{Identity: "routine", Source: "routine", Scope: config.ScopeFull})
	defer c.finish()
	s.handleMessage(c.c.ctx, c.c, websocket.MessageText, msg.Marshal(), func(*jsonv.Value, any, *rpcError) {})
}

// finishRun ends a run once: the row, the proposals it stored, the rehearsal mark, and the owner's
// push.
func (s *Server) finishRun(ctx context.Context, p runPlan, state, code string) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	pending := 0
	if list, err := s.store.ListProposals(ctx, string(proposals.Pending), p.runID); err == nil {
		pending = len(list)
	}
	counts := fmt.Sprintf(`{"pending":%d}`, pending)
	if err := s.store.FinishRun(ctx, p.runID, store.RunEnd{State: state, Ended: now, ErrorCode: code, Counts: counts}); err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "run_end"})
		return
	}
	s.audit.Log("run_ended", audit.Fields{Reason: state})
	defer s.noteChanged(changedRoutines) // after the rehearsal mark, so a reader sees it
	if p.rehearsal {
		if state == store.RunDone {
			if err := s.store.MarkRehearsed(ctx, p.routineID, p.version, now); err != nil {
				s.audit.Log("store_error", audit.Fields{Reason: "rehearsal"})
			}
		}
		return
	}
	if pending > 0 {
		s.pushNotifyRun(push.ActionsWaiting, pending)
	}
	if state == store.RunFailed {
		s.pushNotifyRun(push.RunFailed, 0)
	}
}

// randomHex returns n random bytes in hex. A failing random source leaves no safe id to use.
func runRandHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("routine run: no randomness") // no id can be made without it
	}
	return hex.EncodeToString(b)
}
