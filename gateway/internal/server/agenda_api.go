package server

// The productivity views and actions (docs/design/productivity-area-plan.md, 5.2, 13.3, 13.4): today,
// upcoming, tasks, refresh and act. They answer from the cache; a view reads a server only when its
// data is older than the refresh interval. act is the phone user's own tap, one upstream call per
// clientId (task_done may come without one). Nothing here approves a call an agent asked for (D-009).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"acpcode/gateway/internal/agenda"
	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/mapping"
	"acpcode/gateway/internal/proposals"
	"acpcode/gateway/internal/routines"
	"acpcode/gateway/internal/schedule"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/toolrules"
)

// Limits of act and of the caches it keeps.
const (
	actTitleMax    = 200
	actItemMax     = 1024
	actRecordMax   = 512
	actRecordKeep  = time.Hour
	actClaimKeep   = 7 * 24 * time.Hour // finished act outcomes are kept this long after they finish
	defaultAgendaD = 14
)

var (
	uuidPattern    = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	serverIDRegexp = regexp.MustCompile(`^[0-9a-f]{32}$`)
	dueDatePattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
)

// actEntry is one clientId's act: done closes when the outcome is known. A refusal that made no call
// is forgotten, so the same clientId may be sent again after the owner fixes the cause.
type actEntry struct {
	done    chan struct{}
	request string // actDigest of the first request
	res     any
	rerr    *rpcError
	at      time.Time
}

// isAgendaMethod reports one of the five methods serveAgenda answers.
func isAgendaMethod(method string) bool {
	switch method {
	case "_acpcode/productivity/today", "_acpcode/productivity/upcoming", "_acpcode/productivity/tasks",
		"_acpcode/productivity/refresh", "_acpcode/productivity/act":
		return true
	}
	return false
}

// serveAgenda answers the five productivity methods. handled is false for any other method, and for
// all of them when the productivity block is absent (method not found).
func (s *Server) serveAgenda(ctx context.Context, who audit.Who, method string, params *jsonv.Value) (any, *rpcError, bool) {
	if !isAgendaMethod(method) || s.cfg.Productivity == nil {
		return nil, nil, false
	}
	if who.Scope != config.ScopeFull {
		return nil, forbidden(method), true
	}
	switch method {
	case "_acpcode/productivity/today":
		res, rerr := s.agendaToday(ctx)
		return res, rerr, true
	case "_acpcode/productivity/upcoming":
		res, rerr := s.agendaUpcoming(ctx, params)
		return res, rerr, true
	case "_acpcode/productivity/tasks":
		res, rerr := s.agendaTasks(ctx, params)
		return res, rerr, true
	case "_acpcode/productivity/refresh":
		res, rerr := s.agendaRefreshNow(ctx)
		return res, rerr, true
	default:
		res, rerr := s.agendaAct(ctx, who, params)
		return res, rerr, true
	}
}

// refresher returns the gateway's refresher, made on first use. Tests set s.agenda before that.
func (s *Server) refresher() *refresher {
	s.agendaOnce.Do(func() {
		if s.agenda == nil {
			s.agenda = s.newRefresher()
		}
	})
	return s.agenda
}

// newRefresher wires the refresher to the gateway: the proxy's upstreams, the mapping files and the
// server list.
func (s *Server) newRefresher() *refresher {
	pc := s.cfg.Productivity
	loc, err := time.LoadLocation(pc.Timezone)
	if err != nil {
		loc = time.UTC
	}
	return &refresher{
		st: s.store, audit: s.audit, now: time.Now, loc: loc, timeout: agendaCallTimeout,
		maxAge:   time.Duration(pc.RefreshSeconds) * time.Second,
		resolve:  s.resolveProposalUpstream,
		mappings: s.agendaMappings,
		name:     s.agendaServerName,
		ctx:      s.pushCtx,
		changed:  func() { s.noteChanged(changedItems) },
	}
}

// agendaMappings returns the mapping of each gateway server that has events or tasks. A mapping file
// that does not parse is audited and that server is left out.
func (s *Server) agendaMappings(ctx context.Context) (map[string]mapping.Mapping, error) {
	entries, err := s.library().Entries()
	if err != nil {
		return nil, err
	}
	dir := mapping.Dir(s.cfg.StateDir)
	out := map[string]mapping.Mapping{}
	for _, e := range entries {
		m, ok, err := mapping.Load(dir, e.ID)
		if err != nil {
			s.audit.Log("store_error", audit.Fields{Reason: "mapping_load"})
			continue
		}
		if ok && (m.Events != nil || m.Tasks != nil) {
			out[e.ID] = m
		}
	}
	return out, nil
}

// agendaServerName is the name of a gateway server, for the sources list. It is "" when the server
// is not on the list.
func (s *Server) agendaServerName(id string) string {
	entries, err := s.library().Entries()
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.ID == id {
			return e.Name
		}
	}
	return ""
}

// agendaRecords decodes the cached events and tasks of the servers that still map them. A record that
// does not decode is skipped.
func (s *Server) agendaRecords(ctx context.Context, maps map[string]mapping.Mapping) ([]agenda.Event, []agenda.Task, error) {
	evRows, err := s.store.ListItems(ctx, "event")
	if err != nil {
		return nil, nil, err
	}
	tkRows, err := s.store.ListItems(ctx, "task")
	if err != nil {
		return nil, nil, err
	}
	events := []agenda.Event{}
	for _, row := range evRows {
		var e mapping.Event
		if maps[row.ServerID].Events != nil && json.Unmarshal([]byte(row.Data), &e) == nil {
			events = append(events, agenda.Event{ServerID: row.ServerID, Event: e, Flags: []string{}})
		}
	}
	tasks := []agenda.Task{}
	for _, row := range tkRows {
		var t mapping.Task
		if maps[row.ServerID].Tasks != nil && json.Unmarshal([]byte(row.Data), &t) == nil {
			tasks = append(tasks, agenda.Task{ServerID: row.ServerID, Task: t, Flags: []string{}})
		}
	}
	// The gateway's own tasks come from the store, with no mapping and no server (D-180).
	own, err := s.store.OwnTasks(ctx)
	if err != nil {
		return nil, nil, err
	}
	loc := s.agendaConfig().Location
	for _, t := range own {
		tasks = append(tasks, ownAgenda(t, loc))
	}
	return events, tasks, nil
}

// agendaRoutines reads the schedules of the enabled routines, for the upcoming days.
func (s *Server) agendaRoutines(ctx context.Context) ([]agenda.Routine, error) {
	list, err := s.store.ListRoutines(ctx)
	if err != nil {
		return nil, err
	}
	out := []agenda.Routine{}
	for _, r := range list {
		if !r.Enabled {
			continue
		}
		spec, err := routines.ParseSchedule([]byte(r.Schedule))
		if err != nil {
			continue
		}
		loc, err := time.LoadLocation(r.Timezone)
		if err != nil {
			continue
		}
		sch, err := spec.Build(loc)
		if err != nil {
			continue
		}
		out = append(out, agenda.Routine{Name: r.Name, Slots: slotLabels(sch)})
	}
	return out, nil
}

// slotLabels returns the run times of a schedule in a window, as "HH:MM", oldest first (D-169).
func slotLabels(sch schedule.Schedule) func(from, through time.Time) []string {
	return func(from, through time.Time) []string {
		var out []string
		for _, occ := range sch.Between(from, through) {
			out = append(out, occ.Slot[len(occ.Slot)-5:])
		}
		return out
	}
}

// agendaConfig is the day logic's settings from the productivity block.
func (s *Server) agendaConfig() agenda.Config {
	pc := s.cfg.Productivity
	loc, err := time.LoadLocation(pc.Timezone)
	if err != nil {
		loc = time.UTC
	}
	return agenda.Config{Location: loc, WorkStart: pc.WorkingStart, WorkEnd: pc.WorkingEnd, EarlyBefore: pc.EarlyBefore}
}

// wireEvent and wireTask are the records on the wire (docs/design/productivity-area-plan.md, 5.2).
// Lists are never null.
type wireEvent struct {
	ServerID string   `json:"serverId"`
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Start    string   `json:"start"`
	End      string   `json:"end"`
	AllDay   bool     `json:"allDay"`
	Location string   `json:"location,omitempty"`
	People   []string `json:"people"`
	Video    string   `json:"video,omitempty"`
	Flags    []string `json:"flags"`
	// AssistantNote is a routine run's note on this event, shown as the assistant's (run_note.go).
	AssistantNote *wireNote `json:"assistantNote,omitempty"`
	// MissingPreparation is a routine run's note that preparation is missing (worth_planning.go).
	MissingPreparation *wireNote `json:"missingPreparation,omitempty"`
}

type wireTask struct {
	ServerID    string   `json:"serverId"`
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Due         string   `json:"due,omitempty"`
	DueAllDay   bool     `json:"dueAllDay"`
	Note        string   `json:"note,omitempty"`
	Origin      string   `json:"origin,omitempty"`
	Done        bool     `json:"done"`
	CanComplete bool     `json:"canComplete"`
	Flags       []string `json:"flags"`
	// AssistantNote is a routine run's note on this task, shown as the assistant's (run_note.go).
	AssistantNote *wireNote `json:"assistantNote,omitempty"`
	// MissingPreparation is a routine run's note that preparation is missing (worth_planning.go).
	MissingPreparation *wireNote `json:"missingPreparation,omitempty"`
}

func wireEvents(list []agenda.Event, notes map[string]wireNote) []wireEvent {
	out := make([]wireEvent, 0, len(list))
	for _, e := range list {
		people := e.People
		if people == nil {
			people = []string{}
		}
		flags := e.Flags
		if flags == nil {
			flags = []string{}
		}
		w := wireEvent{ServerID: e.ServerID, ID: e.ID, Title: e.Title, Start: e.Start.Format(time.RFC3339),
			End: e.End.Format(time.RFC3339), AllDay: e.AllDay, Location: e.Location, People: people, Video: e.Video, Flags: flags}
		if n, ok := notes[noteKey(e.ServerID, "event", e.ID)]; ok {
			w.AssistantNote = &n
		}
		out = append(out, w)
	}
	return out
}

// wireTasks converts tasks; canComplete says, per server, whether its task_done tool may be called.
func wireTasks(list []agenda.Task, canComplete map[string]bool, notes map[string]wireNote) []wireTask {
	out := make([]wireTask, 0, len(list))
	for _, t := range list {
		w := wireTaskOf(t, canComplete[t.ServerID])
		if n, ok := notes[noteKey(t.ServerID, "task", t.ID)]; ok {
			w.AssistantNote = &n
		}
		out = append(out, w)
	}
	return out
}

func wireTaskOf(t agenda.Task, canComplete bool) wireTask {
	flags := t.Flags
	if flags == nil {
		flags = []string{}
	}
	w := wireTask{ServerID: t.ServerID, ID: t.ID, Title: t.Title, DueAllDay: t.DueAllDay, Note: t.Note, Origin: t.Origin,
		Done: t.Done, CanComplete: canComplete && !t.Done, Flags: flags}
	if t.Due != nil {
		if t.DueAllDay {
			w.Due = t.Due.Format("2006-01-02")
		} else {
			w.Due = t.Due.Format(time.RFC3339)
		}
	}
	return w
}

// tappable reports whether a phone tap may call the tool: never one that sends or that the owner
// has not marked reversible (FR-83).
func tappable(t store.Tool) bool {
	return t.Reversible && t.Class != string(toolrules.ClassSend)
}

// addTarget is the server a new task goes to: the first that may add, else the first that maps
// task_add, so that the refusal says rule_off. It is "" when none does: the own list takes the task.
func addTarget(maps map[string]mapping.Mapping, may map[string]bool) string {
	target := ""
	for _, id := range sortedKeys(maps) {
		if _, ok := maps[id].Writes["task_add"]; !ok {
			continue
		}
		if may[id] {
			return id
		}
		if target == "" {
			target = id
		}
	}
	return target
}

// canWrite tells, from the catalogue alone, which servers have a mapped write that may run now.
// It never calls a server.
func (s *Server) canWrite(ctx context.Context, maps map[string]mapping.Mapping, action string) (map[string]bool, error) {
	// The own list can always finish a task: the owner's tap is the approval (D-180).
	out := map[string]bool{ownServerID: true}
	for id, m := range maps {
		w, ok := m.Writes[action]
		if !ok {
			continue
		}
		tools, err := s.store.ListTools(ctx, id)
		if err != nil {
			return nil, err
		}
		tool := findTool(tools, w.Tool)
		out[id] = storeUsable(tool, string(toolrules.RuleRuns), string(toolrules.RuleAsks)) && tappable(*tool)
	}
	return out, nil
}

// sourceList is the sources of every mapped server and kind, for the views and the refresh answer.
// checked is the latest attempt, "" when none was made.
func (s *Server) sourceList(ctx context.Context, maps map[string]mapping.Mapping) ([]map[string]any, string, error) {
	r := s.refresher()
	rows, err := s.store.ListItemSources(ctx)
	if err != nil {
		return nil, "", err
	}
	byKey := map[string]store.ItemSource{}
	for _, r := range rows {
		byKey[r.ServerID+"/"+r.Kind] = r
	}
	out := []map[string]any{}
	checked := ""
	for _, id := range sortedKeys(maps) {
		for _, k := range mappedKinds(id, maps[id]) {
			src, have := byKey[id+"/"+k.kind]
			item := map[string]any{"serverId": id, "name": r.name(id), "kind": k.source}
			if !have {
				item["ok"] = false
				item["errorCode"] = srcNotChecked
				item["truncated"] = false
				out = append(out, item)
				continue
			}
			item["ok"] = src.OK
			if !src.OK {
				item["errorCode"] = src.ErrorCode
			}
			if src.FetchedAt != "" {
				item["fetchedAt"] = src.FetchedAt
			}
			item["truncated"] = src.Truncated
			if src.Checked > checked {
				checked = src.Checked
			}
			out = append(out, item)
		}
	}
	return out, checked, nil
}

// pendingSummaries are the pending proposals in the proposals list shape, never null.
func (s *Server) pendingSummaries(ctx context.Context) ([]proposalSummary, error) {
	list, err := s.store.ListProposals(ctx, string(proposals.Pending), "")
	if err != nil {
		return nil, err
	}
	out := []proposalSummary{}
	for _, p := range list {
		out = append(out, summarize(p))
	}
	return out, nil
}

// agendaToday answers _acpcode/productivity/today.
func (s *Server) agendaToday(ctx context.Context) (any, *rpcError) {
	r := s.refresher()
	maps, err := r.mappings(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the mappings"}
	}
	r.ensureFresh(ctx, maps)
	events, tasks, err := s.agendaRecords(ctx, maps)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the items"}
	}
	now := r.now()
	cfg := s.agendaConfig()
	agenda.Flag(now, events, tasks, cfg)
	date, ev, due := agenda.Today(now, events, tasks, cfg)
	completable, err := s.canWrite(ctx, maps, "task_done")
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the tools"}
	}
	addable, err := s.canWrite(ctx, maps, "task_add")
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the tools"}
	}
	sources, checked, err := s.sourceList(ctx, maps)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the sources"}
	}
	props, err := s.pendingSummaries(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read proposals"}
	}
	notes, err := s.assistantNotes(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the notes"}
	}
	missing, err := s.missingNotes(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the notes"}
	}
	wev, wtk := wireEvents(ev, notes), wireTasks(due, completable, notes)
	markMissing(wev, wtk, missing)
	out := map[string]any{
		"date": date, "timezone": s.cfg.Productivity.Timezone, "configured": len(maps) > 0,
		"canAddTask": takesAdds(maps, addable), "sources": sources, "proposals": props,
		"events": wev, "tasks": wtk, "notes": []any{},
	}
	if checked != "" {
		out["checkedAt"] = checked
	}
	return out, nil
}

// agendaUpcoming answers _acpcode/productivity/upcoming with `days` 1 to 14 (default 14).
func (s *Server) agendaUpcoming(ctx context.Context, params *jsonv.Value) (any, *rpcError) {
	days := defaultAgendaD
	if v := params.Get("days"); !v.IsNull() {
		n, ok := v.Int()
		if !ok || n < 1 || n > 14 {
			return nil, invalidParams("days must be a whole number from 1 to 14")
		}
		days = int(n)
	}
	r := s.refresher()
	maps, err := r.mappings(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the mappings"}
	}
	r.ensureFresh(ctx, maps)
	events, tasks, err := s.agendaRecords(ctx, maps)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the items"}
	}
	routines, err := s.agendaRoutines(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
	}
	now := r.now()
	cfg := s.agendaConfig()
	agenda.Flag(now, events, tasks, cfg)
	list := agenda.Upcoming(now, days, events, tasks, routines, cfg)
	completable, err := s.canWrite(ctx, maps, "task_done")
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the tools"}
	}
	sources, checked, err := s.sourceList(ctx, maps)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the sources"}
	}
	notes, err := s.assistantNotes(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the notes"}
	}
	missing, err := s.missingNotes(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the notes"}
	}
	var dueAll []agenda.Task
	type wireDay struct {
		Date     string      `json:"date"`
		Events   []wireEvent `json:"events"`
		Due      []wireTask  `json:"due"`
		Routines []string    `json:"routines"`
		Proposed []any       `json:"proposed"`
		Flags    []string    `json:"flags"`
	}
	wd := make([]wireDay, 0, len(list))
	for _, d := range list {
		routineNames := d.Routines
		if routineNames == nil {
			routineNames = []string{}
		}
		we, wt := wireEvents(d.Events, notes), wireTasks(d.Due, completable, notes)
		markMissing(we, wt, missing)
		dueAll = append(dueAll, d.Due...)
		wd = append(wd, wireDay{Date: d.Date, Events: we, Due: wt,
			Routines: routineNames, Proposed: []any{}, Flags: []string{}})
	}
	out := map[string]any{
		"timezone": s.cfg.Productivity.Timezone, "configured": len(maps) > 0, "sources": sources, "days": wd,
		"worthPlanning": worthPlanning(dueAll, missing),
	}
	if len(list) > 0 {
		out["from"] = list[0].Date
		out["to"] = list[len(list)-1].Date
	}
	if checked != "" {
		out["checkedAt"] = checked
	}
	return out, nil
}

// agendaTasks answers _acpcode/productivity/tasks: the open count and the sections by due date.
func (s *Server) agendaTasks(ctx context.Context, params *jsonv.Value) (any, *rpcError) {
	// Paging is asked for: with no cursor member the Later section is whole, so a client that does
	// not page never loses tasks. "" asks for the first page.
	cursor, paged := "", false
	if v := params.Get("cursor"); !v.IsNull() {
		raw, ok := v.StringValue()
		if ok {
			_, _, err := agenda.PageTasks(nil, raw)
			ok = err == nil
		}
		if !ok {
			return nil, invalidParams("cursor is not one of the cursors this method returns")
		}
		cursor, paged = raw, true
	}
	r := s.refresher()
	maps, err := r.mappings(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the mappings"}
	}
	r.ensureFresh(ctx, maps)
	events, tasks, err := s.agendaRecords(ctx, maps)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the items"}
	}
	now := r.now()
	cfg := s.agendaConfig()
	agenda.Flag(now, events, tasks, cfg)
	open, sections := agenda.Sections(now, tasks, cfg)
	completable, err := s.canWrite(ctx, maps, "task_done")
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the tools"}
	}
	addable, err := s.canWrite(ctx, maps, "task_add")
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the tools"}
	}
	sources, checked, err := s.sourceList(ctx, maps)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the sources"}
	}
	notes, err := s.assistantNotes(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the notes"}
	}
	type wireSection struct {
		ID    string     `json:"id"`
		Total int        `json:"total"`
		Tasks []wireTask `json:"tasks"`
	}
	// Only the Later section pages (design 6.5), agenda.LaterPageSize at a time. Today and This week
	// are always whole.
	secs := make([]wireSection, 0, len(sections))
	var nextCursor string
	for _, sec := range sections {
		list := sec.Tasks
		if sec.ID == "later" && paged {
			page, next, err := agenda.PageTasks(sec.Tasks, cursor)
			if err != nil {
				return nil, &rpcError{Code: rpcInternal, Message: "cannot page the tasks"}
			}
			list, nextCursor = page, next
		}
		secs = append(secs, wireSection{ID: sec.ID, Total: sec.Total, Tasks: wireTasks(list, completable, notes)})
	}
	out := map[string]any{
		"openCount": open, "timezone": s.cfg.Productivity.Timezone, "configured": len(maps) > 0,
		"canAddTask": takesAdds(maps, addable), "sources": sources, "sections": secs, "proposals": []any{},
	}
	if nextCursor != "" {
		out["nextCursor"] = nextCursor
	}
	if checked != "" {
		out["checkedAt"] = checked
	}
	return out, nil
}

// takesAdds says whether a new task would be taken now: by the own list, or by the server it goes to.
func takesAdds(maps map[string]mapping.Mapping, may map[string]bool) bool {
	target := addTarget(maps, may)
	return target == "" || may[target]
}

// agendaRefreshNow answers _acpcode/productivity/refresh: every mapped server is read now. A second
// request within refreshManualWait is refused with reason too_soon.
func (s *Server) agendaRefreshNow(ctx context.Context) (any, *rpcError) {
	r := s.refresher()
	now := r.now()
	r.mu.Lock()
	if !r.lastManual.IsZero() && now.Sub(r.lastManual) < refreshManualWait {
		r.mu.Unlock()
		return nil, &rpcError{Code: rpcRefused, Message: "refreshed a moment ago", Data: map[string]string{"reason": "too_soon"}}
	}
	r.lastManual = now
	r.mu.Unlock()
	maps, err := r.mappings(ctx)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the mappings"}
	}
	r.refreshAll(r.base(), maps)
	sources, checked, err := s.sourceList(ctx, maps)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the sources"}
	}
	if checked == "" {
		checked = now.UTC().Format(time.RFC3339) // nothing is mapped
	}
	return map[string]any{"sources": sources, "checkedAt": checked}, nil
}

// actRequest is a parsed and checked _acpcode/productivity/act.
type actRequest struct {
	action   string
	clientID string
	title    string
	due      string
	serverID string
	itemID   string
}

// parseAct checks the parameters before anything is sent anywhere.
func parseAct(params *jsonv.Value) (actRequest, *rpcError) {
	var req actRequest
	action, ok := params.Get("action").StringValue()
	if !ok {
		return req, invalidParams("action must be task_add or task_done")
	}
	req.action = action
	// task_done and task_undo may leave clientId out: the item names the act.
	if v := params.Get("clientId"); action == "task_add" || !v.IsNull() {
		cid, ok := v.StringValue()
		if !ok || !uuidPattern.MatchString(cid) {
			return req, invalidParams("clientId must be a UUID")
		}
		req.clientID = strings.ToLower(cid)
	}
	switch action {
	case "task_add":
		title, ok := params.Get("title").StringValue()
		title = strings.TrimSpace(title)
		if !ok || title == "" || utf8.RuneCountInString(title) > actTitleMax || hasControl(title) {
			return req, invalidParams("title must be 1 to 200 characters")
		}
		req.title = title
		if v := params.Get("due"); !v.IsNull() {
			due, ok := v.StringValue()
			if !ok || !dueDatePattern.MatchString(due) {
				return req, invalidParams("due must be a date, YYYY-MM-DD")
			}
			if _, err := time.Parse("2006-01-02", due); err != nil {
				return req, invalidParams("due must be a date, YYYY-MM-DD")
			}
			req.due = due
		}
	case "task_done", "task_undo":
		sid, ok := params.Get("serverId").StringValue()
		// The gateway's own list is named by "gateway"; every other server by its 32-digit id.
		if !ok || (sid != ownServerID && !serverIDRegexp.MatchString(sid)) {
			return req, invalidParams("serverId must name a gateway server or the gateway's own list")
		}
		iid, ok := params.Get("itemId").StringValue()
		if !ok || iid == "" || len(iid) > actItemMax {
			return req, invalidParams("itemId must name a task")
		}
		req.serverID, req.itemID = sid, iid
	default:
		return req, invalidParams("action must be task_add, task_done or task_undo")
	}
	return req, nil
}

// hasControl reports a control character, which a title may not carry.
func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// agendaAct answers _acpcode/productivity/act. A clientId is one upstream call: a resend waits for
// the first call's outcome and returns it, and a call that failed is not sent again. The outcome is
// also stored (act_claims, schema 16), so a resend after a restart is answered the same way; a claim
// with no stored outcome means the gateway stopped during the call, and is answered no_reply.
// A clientId belongs to one identity's one request: sent with anything else it is refused.
func (s *Server) agendaAct(ctx context.Context, who audit.Who, params *jsonv.Value) (res any, rerr *rpcError) {
	req, perr := parseAct(params)
	if perr != nil {
		return nil, perr
	}
	r := s.refresher()
	if !r.enter() {
		return nil, notSent("the gateway is stopping")
	}
	defer r.wg.Done()
	ctx = r.base() // a socket that closes does not abort a call that was asked for
	// Without a clientId, the same tap on one item shares a call only while it runs; then the cache says done.
	key, keep := req.clientID, req.clientID != ""
	if !keep {
		key = req.action + " " + req.serverID + " " + req.itemID
	}
	digest := actDigest(who.Identity, req)
	// Checked before this request takes the clientId, so a refused one changes nothing. A stored
	// request never changes, and one that is still running is compared under the lock below.
	var stored *store.ActRecord
	if keep {
		var err error
		if stored, err = s.store.ActRecord(ctx, req.clientID); err != nil {
			s.audit.Log("store_error", audit.Fields{Reason: "act_read"})
			return nil, notSent("cannot read the act record")
		}
		if stored != nil && stored.Request != digest {
			return nil, clientIDReused()
		}
	}
	r.mu.Lock()
	if r.acts == nil {
		r.acts = map[string]*actEntry{}
	}
	if e, seen := r.acts[key]; seen {
		r.mu.Unlock()
		if keep && e.request != digest {
			return nil, clientIDReused()
		}
		select {
		case <-e.done:
			return e.res, e.rerr
		case <-ctx.Done():
			return nil, inProgress()
		}
	}
	now := r.now()
	entry := &actEntry{done: make(chan struct{}), request: digest, at: now}
	r.acts[key] = entry
	pruneActs(r.acts, now)
	r.mu.Unlock()

	called := false
	defer func() {
		if v := recover(); v != nil {
			s.audit.Log("panic", with(who, audit.Fields{Reason: fmt.Sprintf("%T", v)}))
			res, rerr = nil, &rpcError{Code: rpcInternal, Message: "internal error"}
			called = true
		}
		entry.res, entry.rerr = res, rerr
		if called && keep {
			s.recordAct(ctx, req.clientID, res, rerr)
		}
		r.mu.Lock()
		if !called || !keep {
			delete(r.acts, key)
		}
		r.mu.Unlock()
		close(entry.done)
	}()

	// A clientId this gateway acted on before a restart: answer from the stored record, with no call.
	// A request that finished since the read above left its entry in the table, so was seen there.
	if stored != nil {
		called = true
		return s.recordedAct(who, req, stored)
	}
	res, rerr = s.performAct(ctx, who, req, digest, &called)
	return res, rerr
}

// actDigest names who asked for what. It is stored in place of the request, so it keeps no title.
// The device is left out: every device of one identity may resend (FR-25).
func actDigest(identity string, req actRequest) string {
	raw, _ := json.Marshal([]string{identity, req.action, req.title, req.due, req.serverID, req.itemID})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// clientIDReused refuses a clientId that was first sent with another request or by another identity.
func clientIDReused() *rpcError {
	return &rpcError{Code: rpcInvalidParams, Message: "clientId was used for another request", Data: map[string]string{"reason": "client_id_reused"}}
}

// recordedAct answers a clientId whose record was stored by an earlier run. A claim with no outcome
// is reported as no_reply: its call may have acted, so it is never made again.
func (s *Server) recordedAct(who audit.Who, req actRequest, rec *store.ActRecord) (any, *rpcError) {
	if rec.Done {
		if rec.OK {
			return json.RawMessage(rec.Result), nil
		}
		return nil, actErrorOf(rec.Result)
	}
	s.audit.Log("productivity_act", with(who, audit.Fields{Reason: req.action + " no_reply"}))
	return nil, noReplyError()
}

// recordAct stores the outcome of a claimed clientId and drops records older than actClaimKeep.
// A failure is audited; the claim then stays unfinished, so a resend is answered no_reply and not
// sent again.
func (s *Server) recordAct(ctx context.Context, clientID string, res any, rerr *rpcError) {
	ctx = context.WithoutCancel(ctx)
	ok := rerr == nil
	var raw []byte
	var err error
	if ok {
		raw, err = json.Marshal(res)
	} else {
		raw, err = json.Marshal(rerr)
	}
	if err != nil {
		ok, raw = false, []byte(`{"code":-32603,"message":"internal error"}`)
	}
	now := s.refresher().now().UTC()
	if err := s.store.FinishAct(ctx, clientID, actStamp(now), ok, string(raw)); err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "act_finish"})
		return
	}
	if err := s.store.PruneActs(ctx, actStamp(now.Add(-actClaimKeep))); err != nil {
		s.audit.Log("store_error", audit.Fields{Reason: "act_prune"})
	}
}

// actStamp is the fixed-width UTC time the act table orders by.
func actStamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// actErrorOf decodes a stored error outcome.
func actErrorOf(raw string) *rpcError {
	var e struct {
		Code    int               `json:"code"`
		Message string            `json:"message"`
		Data    map[string]string `json:"data"`
	}
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		return &rpcError{Code: rpcInternal, Message: "internal error"}
	}
	out := &rpcError{Code: e.Code, Message: e.Message}
	if e.Data != nil {
		out.Data = e.Data
	}
	return out
}

// noReplyError is the answer for a call that ended without a usable reply.
func noReplyError() *rpcError {
	return &rpcError{Code: rpcInternal, Message: "the server did not answer", Data: map[string]string{"reason": "no_reply"}}
}

// pruneActs forgets finished acts older than actRecordKeep once the table is full.
func pruneActs(acts map[string]*actEntry, now time.Time) {
	if len(acts) < actRecordMax {
		return
	}
	for id, e := range acts {
		select {
		case <-e.done:
			if now.Sub(e.at) > actRecordKeep {
				delete(acts, id)
			}
		default:
		}
	}
}

// performAct makes the one call of an act. called is set before the call, so a panic after it keeps
// the outcome.
func (s *Server) performAct(ctx context.Context, who audit.Who, req actRequest, digest string, called *bool) (any, *rpcError) {
	r := s.refresher()
	maps, err := r.mappings(ctx)
	if err != nil {
		return nil, notSent("cannot read the mappings")
	}
	// The gateway's own list is changed here, not through a server (D-180). An undo is for that list only.
	if req.action == "task_undo" && req.serverID != ownServerID {
		return nil, invalidParams("only a task on the gateway's own list can be undone")
	}
	if (req.action == "task_done" || req.action == "task_undo") && req.serverID == ownServerID {
		return s.ownAct(ctx, who, req, digest, called)
	}
	serverID := req.serverID
	var write mapping.Write
	values := map[string]string{}
	var cached *mapping.Task
	switch req.action {
	case "task_add":
		serverID = ""
		may, err := s.canWrite(ctx, maps, "task_add")
		if err != nil {
			return nil, notSent("cannot read the tools")
		}
		serverID = addTarget(maps, may)
		write = maps[serverID].Writes["task_add"]
		// No server maps task_add, so the add goes to the gateway's own list.
		if serverID == "" {
			return s.ownAct(ctx, who, req, digest, called)
		}
		values["title"] = req.title
		values["due"] = req.due
	case "task_done":
		m, ok := maps[serverID]
		if !ok {
			return nil, actRefusal("no_mapping")
		}
		w, ok := m.Writes["task_done"]
		if !ok || m.Tasks == nil {
			return nil, actRefusal("no_mapping")
		}
		write = w
		c, err := s.cachedTask(ctx, serverID, req.itemID)
		if err != nil {
			return nil, notSent("cannot read the items")
		}
		if c == nil {
			return nil, &rpcError{Code: rpcInvalidParams, Message: "unknown item", Data: map[string]string{"reason": "unknown_item"}}
		}
		if c.Done {
			return map[string]any{"item": wireTaskOf(agenda.Task{ServerID: serverID, Task: *c}, true)}, nil
		}
		cached = c
		values["id"] = req.itemID
		values["title"] = c.Title
		if c.Due != nil {
			values["due"] = c.Due.Format("2006-01-02")
		}
	}

	up, ok := r.resolve(ctx, serverID)
	if !ok {
		return nil, &rpcError{Code: rpcRefused, Message: "the server is not reachable", Data: map[string]string{"reason": "server_offline"}}
	}
	listCtx, cancelList := context.WithTimeout(ctx, r.timeout)
	live, lerr := up.Tools(listCtx)
	cancelList()
	if lerr != nil {
		return nil, &rpcError{Code: rpcRefused, Message: "the server is not reachable", Data: map[string]string{"reason": "server_offline"}}
	}
	// The rule is read after the server answers, so one turned off meanwhile still refuses.
	tools, err := s.store.ListTools(ctx, serverID)
	if err != nil {
		return nil, notSent("cannot read the tools")
	}
	tool := findTool(tools, write.Tool)
	if !usableTool(tool, live, string(toolrules.RuleRuns), string(toolrules.RuleAsks)) {
		return nil, actRefusal("rule_off")
	}
	// The tap shows a task, not the call's arguments, so it cannot approve an irreversible call.
	if !tappable(*tool) {
		return nil, actRefusal("irreversible")
	}
	args := mapping.Expand(write.Args, values)
	if args == nil {
		args = map[string]any{}
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, notSent("cannot build the call")
	}
	// The claim is stored before the call, so a stop during the call leaves a record that forbids a
	// second call. A refusal above makes no claim.
	if req.clientID != "" {
		claimed, err := s.store.ClaimAct(ctx, req.clientID, digest, actStamp(r.now()))
		if err != nil || !claimed {
			s.audit.Log("store_error", audit.Fields{Reason: "act_claim"})
			return nil, notSent("cannot record the act")
		}
	}
	*called = true
	callCtx, cancelCall := context.WithTimeout(ctx, r.timeout)
	res, callErr := up.Call(callCtx, write.Tool, raw)
	cancelCall()
	if callErr != nil {
		s.audit.Log("productivity_act", with(who, audit.Fields{Reason: req.action + " " + serverID + " no_reply"}))
		return nil, noReplyError()
	}
	// An answer that is an error, or cannot be read without doubt, is not success.
	if len(res) > 0 {
		if state, code := outcomeOf(res, nil); state != proposals.Executed {
			s.audit.Log("productivity_act", with(who, audit.Fields{Reason: req.action + " " + serverID + " " + code}))
			return nil, &rpcError{Code: rpcInternal, Message: "the server did not do it", Data: map[string]string{"reason": code}}
		}
	}
	s.audit.Log("productivity_act", with(who, audit.Fields{Reason: req.action + " " + serverID + " ok"}))

	var item wireTask
	if req.action == "task_add" {
		t := agenda.Task{ServerID: serverID, Task: mapping.Task{Title: req.title}}
		if req.due != "" {
			d, _ := time.ParseInLocation("2006-01-02", req.due, r.loc)
			t.Due, t.DueAllDay = &d, true
		}
		item = wireTaskOf(t, true)
	} else {
		done := agenda.Task{ServerID: serverID, Task: *cached}
		done.Done = true
		// The cache reads done at once; the next refresh replaces it with the server's answer.
		data, _ := json.Marshal(done.Task)
		if err := s.store.SetItemData(ctx, serverID, "task", req.itemID, string(data)); err != nil {
			s.audit.Log("store_error", audit.Fields{Reason: "items_done"})
		} else {
			s.noteChanged(changedItems) // the other devices see it done
		}
		item = wireTaskOf(done, true)
	}
	return map[string]any{"item": item}, nil
}

// cachedTask is the cached task with this id on this server, or nil.
func (s *Server) cachedTask(ctx context.Context, serverID, itemID string) (*mapping.Task, error) {
	rows, err := s.store.ListItems(ctx, "task")
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.ServerID != serverID || row.ItemID != itemID {
			continue
		}
		var t mapping.Task
		if err := json.Unmarshal([]byte(row.Data), &t); err != nil {
			return nil, nil
		}
		return &t, nil
	}
	return nil, nil
}

// notSent is an internal error for a request that made no upstream call. The reason "not_sent" tells
// the app the action did not happen, so a resend with the same clientId is safe. It is never stored
// as an outcome: each caller returns before the claim, or leaves the claim unfinished (recordAct).
func notSent(message string) *rpcError {
	return &rpcError{Code: rpcInternal, Message: message, Data: map[string]string{"reason": "not_sent"}}
}

// inProgress is the answer to a waiting caller whose action is still running: nothing was decided yet.
func inProgress() *rpcError {
	return &rpcError{Code: rpcInternal, Message: "the action is still running", Data: map[string]string{"reason": "in_progress"}}
}

// actRefusal is a refusal that made no call: -32001 with a reason.
func actRefusal(reason string) *rpcError {
	return &rpcError{Code: rpcRefused, Message: "the action is refused: " + reason, Data: map[string]string{"reason": reason}}
}

// startAgenda runs the refresh timer until the server stops. It runs with the server, so the gateway
// makes no upstream call after shutdown. Without the productivity block it does nothing.
func (s *Server) startAgenda() {
	pc := s.cfg.Productivity
	if pc == nil {
		return
	}
	r := s.refresher()
	if !r.enter() {
		return
	}
	every := time.Duration(pc.RefreshSeconds) * time.Second
	go func() {
		defer r.wg.Done()
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-r.base().Done():
				return
			case <-t.C:
				maps, err := r.mappings(r.base())
				if err == nil {
					r.refreshAll(r.base(), maps)
				}
			}
		}
	}()
}

// stopAgenda waits for upstream reads and acts. The gateway's context is cancelled before it.
func (s *Server) stopAgenda() {
	if s.cfg.Productivity != nil {
		s.refresher().stop()
	}
}
