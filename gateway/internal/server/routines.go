package server

// The routine methods of the productivity area (plan 14.1 and 14.2, D-143, D-144). A routine's
// definition is a row in the store; its agent.md and SKILL.md are versioned files in the state folder
// (internal/routines). A save that changes anything a run uses writes a new version and pauses the
// routine until a rehearsal of that version passes (FR-62). A saved routine is never on until it is
// rehearsed. A routine may only narrow a tool rule (FR-60, routines.WidensTools). Every method is full
// token scope only (-32003 otherwise) and exists only with the productivity block (-32601 otherwise).

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/routines"
	"acpcode/gateway/internal/schedule"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/toolrules"
)

// routineMu serialises the methods that change a routine's rows or files, so a save, a switch, a
// delete and a draft cannot interleave. Runs take the run gate instead (routine_runs.go).
var routineMu sync.Mutex

// lockRoutines takes routineMu and a lock file in the state folder, so the host CLI's `routine put`
// (another process) cannot interleave with the running gateway. Without it, the loser of a save race
// removes the version folder the winner committed.
func (s *Server) lockRoutines() (func(), *rpcError) {
	routineMu.Lock()
	f, err := os.OpenFile(filepath.Join(s.cfg.StateDir, routineLockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err == nil {
		if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
			f.Close()
		}
	}
	if err != nil {
		routineMu.Unlock()
		return nil, &rpcError{Code: rpcInternal, Message: "cannot lock the routines"}
	}
	return func() {
		f.Close() // closing releases the lock
		routineMu.Unlock()
	}, nil
}

const routineLockName = "routines.lock"

// Refusal reasons (data.reason). Input refusals are -32602; state refusals are -32001 (rpcRefused).
const (
	reasonUnknownRoutine = "unknown_routine"
	reasonStaleVersion   = "stale_version"
	reasonWidensRules    = "widens_rules"
	reasonUnknownTool    = "unknown_tool"
	reasonTooLarge       = "too_large"
	reasonUnknownServer  = "unknown_server"
	reasonNotRehearsed   = "not_rehearsed"
	reasonRunOpen        = "run_open"
	reasonDraftFailed    = "draft_failed"
	reasonUnknownRun     = "unknown_run"
	reasonVersionMissing = "version_unreadable"
)

// routineRefused is a -32001 refusal of the routine's state, with its reason in data.reason.
func routineRefused(message, reason string) *rpcError {
	return &rpcError{Code: rpcRefused, Message: message, Data: map[string]string{"reason": reason}}
}

// routineInvalid is a -32602 refusal of the request, with its reason in data.reason.
func routineInvalid(message, reason string) *rpcError {
	return &rpcError{Code: rpcInvalidParams, Message: message, Data: map[string]string{"reason": reason}}
}

// serveRoutines answers the routine methods. handled is false for any other method, and for every one
// of them when the productivity block is absent.
func (s *Server) serveRoutines(ctx context.Context, who audit.Who, method string, params *jsonv.Value) (any, *rpcError, bool) {
	if s.cfg.Productivity == nil {
		return nil, nil, false
	}
	switch method {
	case "_acpcode/routines/list", "_acpcode/routines/get", "_acpcode/routines/templates",
		"_acpcode/routines/draft", "_acpcode/routines/save", "_acpcode/routines/rehearse",
		"_acpcode/routines/setEnabled", "_acpcode/routines/runNow", "_acpcode/routines/run",
		"_acpcode/routines/delete", "_acpcode/routines/draftStart", "_acpcode/routines/draftStatus",
		"_acpcode/routines/draftCancel":
	default:
		return nil, nil, false
	}
	if who.Scope != config.ScopeFull {
		return nil, forbidden(method), true
	}
	var (
		result any
		rerr   *rpcError
	)
	switch method {
	case "_acpcode/routines/list":
		result, rerr = s.listRoutines(ctx)
	case "_acpcode/routines/get":
		result, rerr = s.getRoutine(ctx, params)
	case "_acpcode/routines/templates":
		result, rerr = routineTemplates(), nil
	case "_acpcode/routines/draft":
		result, rerr = s.draftRoutine(ctx, who, params)
	case "_acpcode/routines/save":
		result, rerr = s.saveRoutine(ctx, who, params)
	case "_acpcode/routines/rehearse":
		result, rerr = s.startRoutineRun(ctx, params, true)
	case "_acpcode/routines/runNow":
		result, rerr = s.startRoutineRun(ctx, params, false)
	case "_acpcode/routines/setEnabled":
		result, rerr = s.setRoutineEnabled(ctx, who, params)
	case "_acpcode/routines/run":
		result, rerr = s.getRun(ctx, params)
	case "_acpcode/routines/delete":
		result, rerr = s.deleteRoutine(ctx, who, params)
	case "_acpcode/routines/draftStart":
		result, rerr = s.draftStart(who, params)
	case "_acpcode/routines/draftStatus":
		result, rerr = s.draftStatus(params)
	case "_acpcode/routines/draftCancel":
		result, rerr = s.draftCancel(params)
	}
	if rerr != nil {
		return nil, rerr, true
	}
	if routineWriteMethods[method] {
		s.noteChanged(changedRoutines) // saved, enabled, deleted or started: the app reads again
	}
	return result, nil, true
}

// routineWriteMethods are the routine methods that change what the app shows (the changed notice). A
// read must never be listed: the app reads again on a notice, so it would repeat without end.
// (_acpcode/routines/run reads one run; a model draft is announced when it is saved, draftCall.)
var routineWriteMethods = map[string]bool{
	"_acpcode/routines/save": true, "_acpcode/routines/setEnabled": true, "_acpcode/routines/delete": true,
	"_acpcode/routines/rehearse": true, "_acpcode/routines/runNow": true, "_acpcode/routines/draft": true,
}

// routineView is one routine as the app shows it. Files are not here; get returns them.
type routineView struct {
	Runner           string                `json:"runner,omitempty"` // the workspace runner the routine's runs use (D-169)
	ID               string                `json:"id"`
	Name             string                `json:"name"`
	Enabled          bool                  `json:"enabled"`
	PausedReason     string                `json:"pausedReason,omitempty"`
	Schedule         routines.ScheduleSpec `json:"schedule"`
	Timezone         string                `json:"timezone"`
	NextRun          string                `json:"nextRun,omitempty"`
	CurrentVersion   int64                 `json:"currentVersion"`
	RehearsedVersion int64                 `json:"rehearsedVersion"`
	Rehearsed        bool                  `json:"rehearsed"`
	ServerIDs        []string              `json:"serverIds"`
	Narrow           map[string]string     `json:"narrow"`
	Limits           routines.LimitsSpec   `json:"limits"`
	Created          string                `json:"created"`
	Updated          string                `json:"updated"`
	LastRuns         []runView             `json:"lastRuns"`
	Problem          string                `json:"problem,omitempty"`
}

// runView is one run's row: its state and fixed codes, never its content.
type runView struct {
	ID        string `json:"id"`
	State     string `json:"state"`
	Trigger   string `json:"trigger"`
	Started   string `json:"started"`
	Ended     string `json:"ended,omitempty"`
	ErrorCode string `json:"errorCode,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
}

func toRunView(r store.Run) runView {
	return runView{ID: r.ID, State: r.State, Trigger: r.Trigger, Started: r.Started, Ended: r.Ended,
		ErrorCode: r.ErrorCode, SessionID: r.SessionID}
}

// routineSchedule reads a stored routine's schedule in its own zone.
func routineSchedule(r store.Routine) (schedule.Schedule, error) {
	spec, err := routines.ParseSchedule([]byte(r.Schedule))
	if err != nil {
		return schedule.Schedule{}, err
	}
	loc, err := time.LoadLocation(r.Timezone)
	if err != nil {
		return schedule.Schedule{}, err
	}
	return spec.Build(loc)
}

// checkOnceNotPast refuses a once schedule whose date and time have already passed (D-169). Every
// other kind is accepted as it is.
func checkOnceNotPast(spec routines.ScheduleSpec, tz string, now time.Time) error {
	if spec.Kind != schedule.KindOnce {
		return nil
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return errors.New("schedule: the time zone is not known")
	}
	sch, err := spec.Build(loc)
	if err != nil {
		return err
	}
	occ, ok := sch.Once()
	if !ok || !occ.At.After(now) {
		return errors.New("schedule: the date and time must be in the future")
	}
	return nil
}

// toRoutineView builds the view of one routine with its last runs. The run list is read per routine,
// so a routine's problem is its last run's fixed error code, or a schedule that no longer parses.
func (s *Server) toRoutineView(ctx context.Context, r store.Routine, now time.Time) (routineView, error) {
	spec, _ := routines.ParseSchedule([]byte(r.Schedule))
	limits, err := routines.ParseLimits([]byte(r.Limits))
	if err != nil {
		limits = routines.DefaultLimits()
	}
	v := routineView{
		ID: r.ID, Name: r.Name, Enabled: r.Enabled, PausedReason: r.PausedReason, Schedule: spec,
		Timezone: r.Timezone, CurrentVersion: r.CurrentVersion, RehearsedVersion: r.RehearsedVersion,
		Rehearsed: r.CurrentVersion > 0 && r.RehearsedVersion == r.CurrentVersion, ServerIDs: r.ServerIDs,
		Narrow: r.Narrow, Limits: limits, Created: r.Created, Updated: r.Updated, LastRuns: []runView{},
		Runner: r.Runner,
	}
	if v.ServerIDs == nil {
		v.ServerIDs = []string{}
	}
	if v.Narrow == nil {
		v.Narrow = map[string]string{}
	}
	sch, err := routineSchedule(r)
	if err != nil {
		v.Problem = "schedule_invalid"
	} else if r.Enabled {
		if occ, ok := sch.Next(now); ok {
			v.NextRun = occ.At.UTC().Format(time.RFC3339Nano)
		}
	}
	runs, err := s.store.RunsByRoutine(ctx, r.ID)
	if err != nil {
		return routineView{}, err
	}
	for i, run := range runs {
		if i == 7 {
			break
		}
		v.LastRuns = append(v.LastRuns, toRunView(run))
	}
	if len(runs) > 0 && runs[0].State == store.RunFailed && v.Problem == "" {
		v.Problem = runs[0].ErrorCode
	}
	return v, nil
}

func (s *Server) listRoutines(ctx context.Context) (any, *rpcError) {
	list, err := s.store.ListRoutines(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
	}
	now := time.Now()
	out := make([]routineView, 0, len(list))
	for _, r := range list {
		v, err := s.toRoutineView(ctx, r, now)
		if err != nil {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
		}
		out = append(out, v)
	}
	return map[string]any{"routines": out}, nil
}

// routineGet is the answer of _acpcode/routines/get.
type routineGet struct {
	Routine     routineView       `json:"routine"`
	Files       map[string]string `json:"files"`
	Skills      []skillView       `json:"skills,omitempty"` // extra skills of the version, by name (D-165)
	Versions    []versionView     `json:"versions"`
	ToolSummary map[string]any    `json:"toolSummary"`
	WeekRuns    map[string]int    `json:"weekRuns"`
}

type versionView struct {
	Version   int64  `json:"version"`
	Note      string `json:"note,omitempty"`
	Created   string `json:"created"`
	Rehearsed string `json:"rehearsedAt,omitempty"`
}

func (s *Server) getRoutine(ctx context.Context, params *jsonv.Value) (any, *rpcError) {
	id, rerr := routineIDParam(params)
	if rerr != nil {
		return nil, rerr
	}
	r, err := s.store.GetRoutine(ctx, id)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
	}
	if r == nil {
		return nil, routineInvalid("unknown routine", reasonUnknownRoutine)
	}
	version := r.CurrentVersion
	if v := params.Get("version"); !v.IsNull() {
		n, ok := v.Int()
		if !ok || n < 1 {
			return nil, invalidParams("version must be a whole number from 1")
		}
		version = n
	}
	versions, err := s.store.RoutineVersions(ctx, id)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
	}
	var digest string
	out := routineGet{Files: map[string]string{}, Versions: []versionView{}}
	for _, v := range versions {
		out.Versions = append(out.Versions, versionView{Version: v.Version, Note: v.Note, Created: v.Created, Rehearsed: v.RehearsedAt})
		if v.Version == version {
			digest = v.SHA256
		}
	}
	if digest == "" && version > 0 {
		return nil, routineInvalid("unknown version", "unknown_version")
	}
	if version > 0 {
		agent, skill, extras, err := s.readRoutineVersion(id, version, digest)
		if err != nil {
			return nil, routineRefused("the routine files cannot be read", reasonVersionMissing)
		}
		out.Files = map[string]string{"agent": string(agent), "skill": string(skill)}
		for _, x := range extras {
			out.Skills = append(out.Skills, skillView{Name: x.Name, Content: string(x.Content)})
		}
	}
	view, err := s.toRoutineView(ctx, *r, time.Now())
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
	}
	out.Routine = view
	out.ToolSummary = map[string]any{"serverIds": view.ServerIDs, "narrow": view.Narrow}
	out.WeekRuns = map[string]int{}
	runs, err := s.store.RunsByRoutine(ctx, id)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
	}
	cutoff := time.Now().AddDate(0, 0, -7)
	for _, run := range runs {
		if t, err := time.Parse(time.RFC3339Nano, run.Started); err == nil && t.After(cutoff) {
			out.WeekRuns[run.State]++
		}
	}
	return out, nil
}

// readRoutineFiles reads one version's files, checking its stored digest.
func (s *Server) readRoutineFiles(id string, version int64, digest string) ([]byte, []byte, error) {
	rs, err := routines.NewStore(s.cfg.StateDir)
	if err != nil {
		return nil, nil, err
	}
	defer rs.Close()
	return rs.ReadVersion(id, version, digest)
}

// routineTemplates lists the built-in templates (static text, no permission).
func routineTemplates() any {
	type tv struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Detail string `json:"detail"`
	}
	out := []tv{}
	for _, t := range routines.Templates() {
		out = append(out, tv{ID: t.ID, Name: t.Name, Detail: t.Detail})
	}
	return map[string]any{"templates": out}
}

// routineIDParam reads a routine id: 12 lowercase hex digits.
func routineIDParam(params *jsonv.Value) (string, *rpcError) {
	id, ok := params.Get("id").StringValue()
	if !ok || !routines.ValidID(id) {
		return "", invalidParams("id must be a routine id")
	}
	return id, nil
}

// presentKey reports whether a parameter is given and not null.
func presentKey(params *jsonv.Value, key string) bool { return !params.Get(key).IsNull() }

// nowText is the time stamp the routine rows use.
func nowText() string { return time.Now().UTC().Format(time.RFC3339Nano) }

// saveRoutine creates a routine (no id) or changes one (with id and the currentVersion it was read
// at). A change to anything a run uses writes a new version and pauses the routine (FR-62). A change
// that only renames keeps the routine as it is.
func (s *Server) saveRoutine(ctx context.Context, who audit.Who, params *jsonv.Value) (any, *rpcError) {
	unlock, lerr := s.lockRoutines()
	if lerr != nil {
		return nil, lerr
	}
	defer unlock()
	tz := s.cfg.Productivity.Timezone
	var cur *store.Routine
	if presentKey(params, "id") {
		id, ok := params.Get("id").StringValue()
		if !ok || id == "" {
			return nil, invalidParams("id must be a routine id")
		}
		if !routines.ValidID(id) {
			return nil, routineInvalid("unknown routine", reasonUnknownRoutine)
		}
		r, err := s.store.GetRoutine(ctx, id)
		if err != nil {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
		}
		if r == nil {
			return nil, routineInvalid("unknown routine", reasonUnknownRoutine)
		}
		n, ok := params.Get("currentVersion").Int()
		if !ok {
			return nil, invalidParams("currentVersion must be a whole number")
		}
		if n != r.CurrentVersion {
			return nil, routineRefused("the routine changed since it was read", reasonStaleVersion)
		}
		cur = r
	}
	// The values as the request gives them. An absent value keeps the routine's own.
	next := store.Routine{Timezone: tz, Enabled: false}
	if cur != nil {
		next = *cur
	}
	if presentKey(params, "name") || cur == nil {
		name, ok := params.Get("name").StringValue()
		if !ok {
			return nil, invalidParams("name is required")
		}
		if err := routines.ValidateName(name); err != nil {
			return nil, invalidParams("%s", err)
		}
		next.Name = name
	}
	// The runner a run uses (D-169, FR-103). It is one of the workspace runners; absent keeps the
	// current one, and a new routine takes the workspace's default. It is kept with the version: a
	// change makes a new version, which is off until it is rehearsed (saveRoutine below).
	if presentKey(params, "runner") {
		id, ok := params.Get("runner").StringValue()
		if !ok || !s.workspaceRunnerKnown(id) {
			return nil, invalidParams("runner must be one of the productivity workspace's runners")
		}
		next.Runner = id
	} else if cur == nil {
		next.Runner = s.cfg.Productivity.Runner
	}
	schedJSON := ""
	if presentKey(params, "schedule") {
		spec, err := routines.ParseSchedule(params.Get("schedule").Marshal())
		if err != nil {
			return nil, invalidParams("%s", err)
		}
		if err := checkOnceNotPast(spec, tz, time.Now()); err != nil {
			return nil, invalidParams("%s", err)
		}
		b, _ := json.Marshal(spec)
		schedJSON = string(b)
	} else if cur != nil {
		schedJSON = cur.Schedule
	}
	if schedJSON == "" {
		return nil, invalidParams("schedule is required")
	}
	next.Schedule = schedJSON

	serverIDs := next.ServerIDs
	if presentKey(params, "serverIds") {
		ids, rerr := routineStringList(params.Get("serverIds"), "serverIds")
		if rerr != nil {
			return nil, rerr
		}
		for i, id := range ids {
			if slices.Contains(ids[:i], id) {
				return nil, invalidParams("serverIds lists a server twice")
			}
		}
		_, missing, err := s.library().Resolve(ids)
		if err != nil {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot read the MCP server list"}
		}
		if len(missing) > 0 {
			return nil, routineInvalid("a server id is not in the gateway's list", reasonUnknownServer)
		}
		serverIDs = ids
	}
	if serverIDs == nil {
		serverIDs = []string{}
	}
	next.ServerIDs = serverIDs

	narrow := next.Narrow
	if presentKey(params, "narrow") {
		m, err := routines.ParseNarrow(params.Get("narrow").Marshal())
		if err != nil {
			return nil, invalidParams("%s", err)
		}
		narrow = m
		if rerr := s.checkNarrow(ctx, m, cur); rerr != nil {
			return nil, rerr
		}
	}
	if narrow == nil {
		narrow = map[string]string{}
	}
	next.Narrow = narrow

	limitsText := next.Limits
	if limitsText == "" {
		limitsText = limitsJSON(routines.DefaultLimits())
	}
	if presentKey(params, "limits") {
		spec, err := routines.ParseLimits(params.Get("limits").Marshal())
		if err != nil {
			return nil, invalidParams("%s", err)
		}
		b, _ := json.Marshal(spec)
		limitsText = string(b)
	}
	next.Limits = limitsText

	// Files: a new version needs both. An absent file keeps the current version's text. When both are
	// given, files that cannot be read do not stop the save that replaces them.
	var agent, skill []byte
	var extras []routines.NamedSkill
	if cur != nil {
		digest, err := s.versionDigest(ctx, cur.ID, cur.CurrentVersion)
		if err == nil {
			agent, skill, extras, err = s.readRoutineVersion(cur.ID, cur.CurrentVersion, digest)
		}
		if err != nil && !(presentKey(params, "agent") && presentKey(params, "skill")) {
			return nil, routineRefused("the routine files cannot be read", reasonVersionMissing)
		}
	}
	filesChanged := false
	if presentKey(params, "agent") || cur == nil {
		text, ok := params.Get("agent").StringValue()
		if !ok {
			return nil, invalidParams("agent is required")
		}
		if len(text) > routines.MaxFileBytes {
			return nil, routineInvalid("agent is too large", reasonTooLarge)
		}
		if string(agent) != text {
			filesChanged = true
		}
		agent = []byte(text)
	}
	if presentKey(params, "skill") || cur == nil {
		text, ok := params.Get("skill").StringValue()
		if !ok {
			return nil, invalidParams("skill is required")
		}
		if len(text) > routines.MaxFileBytes {
			return nil, routineInvalid("skill is too large", reasonTooLarge)
		}
		if string(skill) != text {
			filesChanged = true
		}
		skill = []byte(text)
	}

	if cur == nil {
		view, rerr := s.createRoutine(ctx, next, agent, skill, who)
		if rerr != nil {
			return nil, rerr
		}
		return map[string]any{"routine": view}, nil
	}

	runAffecting := filesChanged || schedJSON != cur.Schedule || (presentKey(params, "limits") && limitsText != cur.Limits) ||
		!sameList(serverIDs, cur.ServerIDs) || !sameNarrow(narrow, cur.Narrow) || next.Runner != cur.Runner
	now := nowText()
	next.Updated = now
	if runAffecting {
		if err := s.writeNewVersionSkills(ctx, next, cur.CurrentVersion+1, agent, skill, extras, now); err != nil {
			return nil, err
		}
		s.audit.Log("routine_version", with(who, audit.Fields{Reason: "edited"}))
	} else if next.Name != cur.Name {
		if err := s.store.PutRoutine(ctx, next); err != nil {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot save the routine"}
		}
	}
	return s.routineResult(ctx, cur.ID)
}

// sameList and sameNarrow compare what a run uses. Order matters for lists, as it is stored.
func sameList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sameNarrow(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// routineStringList reads a JSON array of strings, at most 64 items.
func routineStringList(v *jsonv.Value, field string) ([]string, *rpcError) {
	if v == nil || v.Kind != jsonv.Array {
		return nil, invalidParams("%s must be a list of strings", field)
	}
	if len(v.Arr) > 64 {
		return nil, invalidParams("%s holds at most 64 entries", field)
	}
	out := make([]string, 0, len(v.Arr))
	for _, item := range v.Arr {
		s, ok := item.StringValue()
		if !ok || s == "" {
			return nil, invalidParams("%s must be a list of strings", field)
		}
		out = append(out, s)
	}
	return out, nil
}

// checkNarrow checks a narrowing against the global tool rules (routines.WidensTools) and against the
// routine's own narrowing (a narrowing may not loosen what it had). A key that names no tool, or a
// loosening, is refused with its key named, never the rule's internals.
func (s *Server) checkNarrow(ctx context.Context, narrow map[string]string, cur *store.Routine) *rpcError {
	servers := map[string]bool{}
	for key := range narrow {
		if i := strings.IndexByte(key, '/'); i > 0 {
			servers[key[:i]] = true
		}
	}
	var tools []toolrules.Tool
	for id := range servers {
		list, err := s.store.ListTools(ctx, id)
		if err != nil {
			return &rpcError{Code: rpcInternal, Message: "cannot read the tool catalogue"}
		}
		for _, t := range list {
			tools = append(tools, toToolrule(t))
		}
	}
	// A narrowing the routine already has is kept as it is, also when its tool has left the list or
	// its rule has since become stricter: the stricter of the two applies.
	changed := map[string]string{}
	for key, v := range narrow {
		if cur == nil || cur.Narrow[key] != v {
			changed[key] = v
		}
	}
	err := routines.WidensTools(changed, tools)
	switch {
	case errors.Is(err, routines.ErrUnknownTool):
		return routineInvalid("the narrowing names a tool that is not listed", reasonUnknownTool)
	case errors.Is(err, routines.ErrWidens):
		return routineInvalid("the narrowing would loosen a tool's rule", reasonWidensRules)
	case err != nil:
		return invalidParams("narrow is not valid")
	}
	if cur != nil {
		if w := routines.Widens(cur.Narrow, narrow); len(w) > 0 {
			return routineInvalid("the narrowing would loosen a rule that was narrowed", reasonWidensRules)
		}
	}
	return nil
}

// versionDigest returns the stored digest of one version.
func (s *Server) versionDigest(ctx context.Context, id string, version int64) (string, error) {
	versions, err := s.store.RoutineVersions(ctx, id)
	if err != nil {
		return "", err
	}
	for _, v := range versions {
		if v.Version == version {
			return v.SHA256, nil
		}
	}
	return "", routines.ErrNotFound
}

// writeNewVersion writes the files of version n and then, in one transaction, the routine row and the
// version (store.SaveRoutineVersion). The row never changes before its files exist, so a failed save
// leaves the routine as it was. The caller holds routineMu.
func (s *Server) writeNewVersion(ctx context.Context, next store.Routine, n int64, agent, skill []byte, now string) *rpcError {
	return s.writeNewVersionSkills(ctx, next, n, agent, skill, nil, now)
}

// writeNewVersionSkills is writeNewVersion with the version's extra skills (D-165).
func (s *Server) writeNewVersionSkills(ctx context.Context, next store.Routine, n int64, agent, skill []byte, extras []routines.NamedSkill, now string) *rpcError {
	failed := &rpcError{Code: rpcInternal, Message: "cannot save the routine files"}
	rs, err := routines.NewStore(s.cfg.StateDir)
	if err != nil {
		return failed
	}
	defer rs.Close()
	// No committed row has version n, so a folder of that number is what a crashed save left.
	if err := s.removeRoutineVersion(next.ID, n); err != nil {
		return failed
	}
	digest, err := rs.WriteVersionSkills(next.ID, n, agent, skill, extras)
	if err != nil {
		return failed
	}
	note := ""
	if n > 1 {
		note = "edited"
	}
	next.Updated = now
	err = s.store.SaveRoutineVersion(ctx, next, store.RoutineVersion{Version: n, SHA256: digest, Note: note, Created: now})
	if err != nil {
		_ = s.removeRoutineVersion(next.ID, n)
		if errors.Is(err, store.ErrStaleRoutine) {
			return routineRefused("the routine changed since it was read", reasonStaleVersion)
		}
		return &rpcError{Code: rpcInternal, Message: "cannot save the routine"}
	}
	return nil
}

// removeRoutineVersion removes one version's folder. A missing one is not an error. It cannot leave
// the routines folder, also through a link.
func (s *Server) removeRoutineVersion(id string, n int64) error {
	root, err := os.OpenRoot(filepath.Join(s.cfg.StateDir, "routines"))
	if err != nil {
		return err
	}
	defer root.Close()
	return root.RemoveAll(id + "/v" + strconv.FormatInt(n, 10))
}

// createRoutine stores a new routine with its first version. It is disabled until rehearsed.
func (s *Server) createRoutine(ctx context.Context, r store.Routine, agent, skill []byte, who audit.Who) (routineView, *rpcError) {
	return s.createRoutineWith(ctx, r, agent, skill, nil, who)
}

// createRoutineWith is createRoutine with extra skills, and with the id the caller chose when r.ID is
// set (an agent import keeps its routine id across a retry, D-165).
func (s *Server) createRoutineWith(ctx context.Context, r store.Routine, agent, skill []byte, extras []routines.NamedSkill, who audit.Who) (routineView, *rpcError) {
	id := r.ID
	if id == "" {
		var err error
		id, err = routines.NewID()
		if err != nil {
			return routineView{}, &rpcError{Code: rpcInternal, Message: "cannot make a routine id"}
		}
	}
	now := nowText()
	r.ID, r.Created, r.Updated = id, now, now
	r.Enabled, r.PausedReason = false, ""
	if r.Timezone == "" {
		r.Timezone = s.cfg.Productivity.Timezone
	}
	if r.Limits == "" {
		r.Limits = limitsJSON(routines.DefaultLimits())
	}
	if rerr := s.writeNewVersionSkills(ctx, r, 1, agent, skill, extras, now); rerr != nil {
		_ = s.removeRoutineFiles(id)
		return routineView{}, rerr
	}
	s.audit.Log("routine_created", with(who, audit.Fields{}))
	stored, err := s.store.GetRoutine(ctx, id)
	if err != nil || stored == nil {
		return routineView{}, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
	}
	v, err := s.toRoutineView(ctx, *stored, time.Now())
	if err != nil {
		return routineView{}, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
	}
	return v, nil
}

func (s *Server) removeRoutineFiles(id string) error {
	rs, err := routines.NewStore(s.cfg.StateDir)
	if err != nil {
		return err
	}
	defer rs.Close()
	return rs.DeleteRoutine(id)
}

// routineResult returns the routine as one object, for save and setEnabled.
func (s *Server) routineResult(ctx context.Context, id string) (any, *rpcError) {
	r, err := s.store.GetRoutine(ctx, id)
	if err != nil || r == nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
	}
	v, err := s.toRoutineView(ctx, *r, time.Now())
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
	}
	return map[string]any{"routine": v}, nil
}

// setRoutineEnabled turns a routine on or off. Turning it on needs its current version rehearsed
// (not_rehearsed otherwise). Turning it off records the owner as the reason.
func (s *Server) setRoutineEnabled(ctx context.Context, who audit.Who, params *jsonv.Value) (any, *rpcError) {
	unlock, lerr := s.lockRoutines()
	if lerr != nil {
		return nil, lerr
	}
	defer unlock()
	id, rerr := routineIDParam(params)
	if rerr != nil {
		return nil, rerr
	}
	ev := params.Get("enabled")
	if ev == nil || ev.Kind != jsonv.Bool {
		return nil, invalidParams("enabled must be true or false")
	}
	r, err := s.store.GetRoutine(ctx, id)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
	}
	if r == nil {
		return nil, routineInvalid("unknown routine", reasonUnknownRoutine)
	}
	if ev.B {
		if r.CurrentVersion < 1 || r.RehearsedVersion != r.CurrentVersion {
			return nil, routineRefused("this version has not passed a rehearsal", reasonNotRehearsed)
		}
		if _, err := routineSchedule(*r); err != nil {
			return nil, invalidParams("the routine's schedule is not valid")
		}
		r.Enabled, r.PausedReason = true, ""
		s.audit.Log("routine_enabled", with(who, audit.Fields{}))
	} else {
		r.Enabled, r.PausedReason = false, "owner"
		s.audit.Log("routine_disabled", with(who, audit.Fields{}))
	}
	r.Updated = nowText()
	if err := s.store.PutRoutine(ctx, *r); err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot save the routine"}
	}
	return s.routineResult(ctx, id)
}

// startRoutineRun starts a rehearsal or a manual run (routine_runs.go). The refusals are the run's own.
func (s *Server) startRoutineRun(ctx context.Context, params *jsonv.Value, rehearsal bool) (any, *rpcError) {
	id, rerr := routineIDParam(params)
	if rerr != nil {
		return nil, rerr
	}
	runID, rerr := s.startRun(ctx, id, store.TriggerManual, rehearsal)
	if rerr != nil {
		return nil, rerr
	}
	return map[string]any{"runId": runID}, nil
}

// getRun returns one run, the proposals it stored and whether it was stopped at its time limit.
func (s *Server) getRun(ctx context.Context, params *jsonv.Value) (any, *rpcError) {
	runID, ok := params.Get("runId").StringValue()
	if !ok || runID == "" || len(runID) > 64 {
		return nil, invalidParams("runId must be a run id")
	}
	run, err := s.store.GetRun(ctx, runID)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read runs"}
	}
	if run == nil {
		return nil, routineInvalid("unknown run", reasonUnknownRun)
	}
	list, err := s.store.ListProposals(ctx, "", runID)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read proposals"}
	}
	props := make([]proposalSummary, 0, len(list))
	for _, p := range list {
		props = append(props, summarize(p))
	}
	return map[string]any{"run": toRunView(*run), "proposals": props, "stopped": run.ErrorCode == "time_limit"}, nil
}

// deleteRoutine removes a routine's rows and files. A routine with a run open is refused (D-143).
// It holds the run gate, so no run can start between the check and the delete. Its pending proposals
// are discarded with it; the retention sweep removes their arguments (D-148).
func (s *Server) deleteRoutine(ctx context.Context, who audit.Who, params *jsonv.Value) (any, *rpcError) {
	unlock, lerr := s.lockRoutines()
	if lerr != nil {
		return nil, lerr
	}
	defer unlock()
	id, rerr := routineIDParam(params)
	if rerr != nil {
		return nil, rerr
	}
	s.launches.gate.Lock()
	defer s.launches.gate.Unlock()
	r, err := s.store.GetRoutine(ctx, id)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
	}
	if r == nil {
		return nil, routineInvalid("unknown routine", reasonUnknownRoutine)
	}
	open, err := s.store.RunningRuns(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read runs"}
	}
	for _, run := range open {
		if run.RoutineID == id {
			return nil, routineRefused("this routine has a run open", reasonRunOpen)
		}
	}
	if err := s.store.DeleteRoutine(ctx, id); err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot delete the routine"}
	}
	s.dropAgentForRoutine(id) // an agent that made this routine: its tools go too (D-165)
	if err := s.removeRoutineFiles(id); err != nil {
		s.audit.Log("store_error", with(who, audit.Fields{Reason: "routine_files"}))
	}
	s.audit.Log("routine_deleted", with(who, audit.Fields{}))
	return map[string]any{}, nil
}

// draftRoutine makes a disabled routine from a template or from a description. A description is not
// a model draft: the agent.md is the owner's text under a fixed header, and the SKILL.md is a fixed
// general one. A draft from a session is refused (draft_failed): the session's text is untrusted and
// no model draft exists yet (D-144).
func (s *Server) draftRoutine(ctx context.Context, who audit.Who, params *jsonv.Value) (any, *rpcError) {
	unlock, lerr := s.lockRoutines()
	if lerr != nil {
		return nil, lerr
	}
	defer unlock()
	if presentKey(params, "sessionId") {
		return nil, routineRefused("a routine cannot be drafted from a session yet", reasonDraftFailed)
	}
	hasDesc, hasTpl := presentKey(params, "description"), presentKey(params, "templateId")
	if hasDesc == hasTpl {
		return nil, invalidParams("give exactly one of description or templateId")
	}
	if hasTpl {
		tid, ok := params.Get("templateId").StringValue()
		if !ok {
			return nil, invalidParams("templateId must be a string")
		}
		t, found := routines.TemplateByID(tid)
		if !found {
			return nil, routineInvalid("unknown template", "unknown_template")
		}
		if len(t.Agent) > routines.MaxFileBytes || len(t.Skill) > routines.MaxFileBytes {
			return nil, routineRefused("the template is too large", reasonDraftFailed)
		}
		r := store.Routine{
			Name: t.Name, Schedule: scheduleJSON(t.Schedule), Timezone: s.cfg.Productivity.Timezone,
			Limits: limitsJSON(t.Limits), ServerIDs: []string{}, Narrow: map[string]string{},
		}
		view, rerr := s.createRoutine(ctx, r, []byte(t.Agent), []byte(t.Skill), who)
		if rerr != nil {
			return nil, rerr
		}
		s.audit.Log("routine_draft", with(who, audit.Fields{Reason: "template"}))
		return map[string]any{"routine": view}, nil
	}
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
	agent := draftAgentHeader + strings.TrimSpace(desc) + "\n"
	if len(agent) > routines.MaxFileBytes {
		return nil, routineInvalid("description is too large", reasonTooLarge)
	}
	spec := routines.ScheduleSpec{Days: []int{1, 2, 3, 4, 5}, Times: []string{"09:00"}}
	r := store.Routine{
		Name: draftName(desc), Schedule: scheduleJSON(spec), Timezone: s.cfg.Productivity.Timezone,
		Limits: limitsJSON(routines.DefaultLimits()), ServerIDs: []string{}, Narrow: map[string]string{},
	}
	view, rerr := s.createRoutine(ctx, r, []byte(agent), []byte(draftSkill), who)
	if rerr != nil {
		return nil, rerr
	}
	s.audit.Log("routine_draft", with(who, audit.Fields{Reason: "description"}))
	return map[string]any{"routine": view}, nil
}

// draftAgentHeader and draftSkill are fixed text around a description. They grant nothing; every tool
// call is still decided by the gateway's rules.
const draftAgentHeader = "The owner wrote this routine as a description. Carry it out with the tools the gateway allows. " +
	"Anything that would change data is held for the owner's approval. Do not send anything yourself.\n\nDescription:\n"

const draftSkill = "Working from an owner's description\n\nKeep to what the description asks. " +
	"Say what you could not do, in one line each. Do not invent items or dates.\n"

// draftName is the first line of a description, cut to 60 characters, or a fixed name.
func draftName(desc string) string {
	line := strings.TrimSpace(strings.SplitN(desc, "\n", 2)[0])
	runes := []rune(line)
	if len(runes) > 60 {
		line = string(runes[:60])
	}
	if line == "" || !utf8.ValidString(line) || routines.ValidateName(line) != nil {
		return "New routine"
	}
	return line
}

func scheduleJSON(spec routines.ScheduleSpec) string {
	b, _ := json.Marshal(spec)
	return string(b)
}

func limitsJSON(spec routines.LimitsSpec) string {
	b, _ := json.Marshal(spec)
	return string(b)
}
