package server

// The productivity cache (docs/design/productivity-area-plan.md, 13.2, D-145). For each gateway MCP
// server with a mapping, the refresher calls only the mapped read tools whose catalogue class is read
// and whose rule is runs, with the owner's reviewed definition, and stores the normalised records. A
// server that fails keeps its cached rows and records a fixed error word; the other servers are not
// affected. No gateway lock is held during an upstream call. Reads run on the gateway's context, not
// a socket's, and Shutdown waits for them.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"sync"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/mapping"
	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/toolrules"
)

// agendaWindowDays is how far ahead a refresh reads: today to today plus this many days.
const agendaWindowDays = 15

// agendaCallTimeout bounds one upstream call of a refresh or an act.
const agendaCallTimeout = 30 * time.Second

// refreshManualWait is the least time between two refreshes the phone asks for.
const refreshManualWait = 30 * time.Second

// agendaFirstWait is how long a view waits for the first read, when there is nothing to show yet.
const agendaFirstWait = 3 * time.Second

// Fixed error words of a source. They never carry upstream text.
const (
	srcOffline       = "server_offline"
	srcNoReply       = "no_reply"
	srcRuleOff       = "rule_off"
	srcToolError     = "tool_error"
	srcNotStructured = "not_structured"
	srcShape         = "shape"
	srcTooLarge      = "too_large"
	srcStore         = "store_error"
	srcNotChecked    = "not_checked"
)

// refresher owns the cache refreshes. The fields behind mu are the single-flight set and the act
// records (agenda_api.go).
type refresher struct {
	st       *store.Store
	audit    *audit.Logger
	now      func() time.Time
	loc      *time.Location
	timeout  time.Duration
	maxAge   time.Duration // a source older than this is read again on a request
	resolve  func(ctx context.Context, serverID string) (proposalUpstream, bool)
	mappings func(ctx context.Context) (map[string]mapping.Mapping, error)
	name     func(serverID string) string
	changed  func() // the cached items or a source's state changed; nil in tests

	ctx context.Context // ends at shutdown; nil in tests
	wg  sync.WaitGroup  // reads and acts in progress

	mu         sync.Mutex
	stopped    bool
	flight     map[string]flight // server id -> its refresh in progress
	lastManual time.Time
	acts       map[string]*actEntry // clientId -> the act's outcome (agenda_api.go)
}

// flight is a refresh in progress: done is closed when it ends, print is the mapping it reads with.
type flight struct {
	done  chan struct{}
	print string
}

// mappingPrint tells two mappings apart.
func mappingPrint(m mapping.Mapping) string {
	data, _ := json.Marshal(m)
	return string(data)
}

// mappedKind is one kind a mapping reads: events or tasks.
type mappedKind struct {
	kind    string // "event" or "task", as the store names it
	source  string // "events" or "tasks", as the phone names it
	read    mapping.Read
	perform func(r mapping.Read, res json.RawMessage, loc *time.Location) ([]store.Item, bool, error)
}

// mappedKinds lists the reads a mapping defines, events first.
func mappedKinds(serverID string, m mapping.Mapping) []mappedKind {
	var out []mappedKind
	if m.Events != nil {
		out = append(out, mappedKind{kind: "event", source: "events", read: *m.Events, perform: func(r mapping.Read, res json.RawMessage, loc *time.Location) ([]store.Item, bool, error) {
			list, truncated, err := mapping.Events(r, res, loc)
			items := make([]store.Item, 0, len(list))
			for _, e := range list {
				data, _ := json.Marshal(e)
				items = append(items, store.Item{ServerID: serverID, Kind: "event", ItemID: e.ID, Data: string(data)})
			}
			return items, truncated, err
		}})
	}
	if m.Tasks != nil {
		out = append(out, mappedKind{kind: "task", source: "tasks", read: *m.Tasks, perform: func(r mapping.Read, res json.RawMessage, loc *time.Location) ([]store.Item, bool, error) {
			list, truncated, err := mapping.Tasks(r, res, loc)
			items := make([]store.Item, 0, len(list))
			for _, t := range list {
				data, _ := json.Marshal(t)
				items = append(items, store.Item{ServerID: serverID, Kind: "task", ItemID: t.ID, Data: string(data)})
			}
			return items, truncated, err
		}})
	}
	return out
}

// window is the read range in the gateway's zone: local midnight today, and fifteen days later.
func (r *refresher) window() map[string]string {
	y, m, d := r.now().In(r.loc).Date()
	from := mapping.Midnight(y, m, d, r.loc)
	to := from.AddDate(0, 0, agendaWindowDays)
	return map[string]string{"from": from.Format(time.RFC3339), "to": to.Format(time.RFC3339)}
}

// usableTool reports whether the owner's rule for the tool is one of rules, the owner reviewed the
// current definition, and the server still lists that definition. It never calls the tool.
func usableTool(tool *store.Tool, live []mcpclient.Tool, rules ...string) bool {
	if tool == nil || !slices.Contains(rules, effectiveRule(*tool)) || tool.ReviewedHash == "" || tool.ReviewedHash != tool.SchemaHash {
		return false
	}
	return sameDefinition(live, tool.Name, tool.SchemaHash)
}

// storeUsable is usableTool without the server's list: it reads only the catalogue, so a view that
// must not call a server can use it.
func storeUsable(tool *store.Tool, rules ...string) bool {
	return tool != nil && slices.Contains(rules, effectiveRule(*tool)) && tool.ReviewedHash != "" && tool.ReviewedHash == tool.SchemaHash
}

// findTool returns the catalogue row of a tool name, or nil.
func findTool(list []store.Tool, name string) *store.Tool {
	for i := range list {
		if list[i].Name == name {
			return &list[i]
		}
	}
	return nil
}

// refreshAll reads every mapped server, one after another, in id order.
func (r *refresher) refreshAll(ctx context.Context, maps map[string]mapping.Mapping) {
	for _, id := range sortedKeys(maps) {
		r.run(ctx, id, maps[id])
	}
}

// base is the context of upstream work.
func (r *refresher) base() context.Context {
	if r.ctx == nil {
		return context.Background()
	}
	return r.ctx
}

// enter counts one piece of upstream work, so stop waits for it. It is false after stop, and then no
// server may be called. The caller calls r.wg.Done.
func (r *refresher) enter() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return false
	}
	r.wg.Add(1)
	return true
}

// stop refuses new work and waits for the work in progress. The base context is cancelled first.
func (r *refresher) stop() {
	r.mu.Lock()
	r.stopped = true
	r.mu.Unlock()
	r.wg.Wait()
}

// ensureFresh starts a read of each server whose source is older than maxAge, or was never read, and
// does not wait for it: a view answers from the cache. Only when no source was ever read does it
// wait, for at most agendaFirstWait.
func (r *refresher) ensureFresh(ctx context.Context, maps map[string]mapping.Mapping) {
	var stale []string
	read := false
	for _, id := range sortedKeys(maps) {
		old := false
		for _, k := range mappedKinds(id, maps[id]) {
			src, err := r.st.ItemSourceOf(ctx, id, k.kind)
			if err != nil || src == nil {
				old = true
				continue
			}
			read = true
			checked, err := time.Parse(time.RFC3339, src.Checked)
			if err != nil || r.now().Sub(checked) >= r.maxAge {
				old = true
			}
		}
		if old {
			stale = append(stale, id)
		}
	}
	// One goroutine per server, so a slow one does not hold the others back.
	var all sync.WaitGroup
	for _, id := range stale {
		if !r.enter() {
			return
		}
		all.Add(1)
		go func(m mapping.Mapping) {
			defer r.wg.Done()
			defer all.Done()
			r.run(r.base(), id, m)
		}(maps[id])
	}
	if read || len(stale) == 0 {
		return
	}
	done := make(chan struct{})
	go func() { all.Wait(); close(done) }()
	wait := time.NewTimer(agendaFirstWait)
	defer wait.Stop()
	select {
	case <-done:
	case <-wait.C:
	case <-ctx.Done():
	}
}

// run reads one server. A read already in flight for the same server with the same mapping is waited
// for, not repeated. One with another mapping (a new use was just stored) is waited for, and the
// server is then read again with the mapping as it is now.
func (r *refresher) run(ctx context.Context, id string, m mapping.Mapping) {
	if !r.enter() {
		return
	}
	defer r.wg.Done()
	print := mappingPrint(m)
	r.mu.Lock()
	if r.flight == nil {
		r.flight = map[string]flight{}
	}
	for {
		busy, ok := r.flight[id]
		if !ok {
			break
		}
		r.mu.Unlock()
		select {
		case <-busy.done:
		case <-ctx.Done():
			return
		}
		maps, err := r.mappings(ctx)
		if err != nil {
			return
		}
		if m, ok = maps[id]; !ok || mappingPrint(m) == busy.print {
			return
		}
		print = mappingPrint(m)
		r.mu.Lock()
	}
	ch := make(chan struct{})
	r.flight[id] = flight{done: ch, print: print}
	r.mu.Unlock()
	defer func() {
		if v := recover(); v != nil {
			r.audit.Log("panic", audit.Fields{Reason: fmt.Sprintf("%T", v)})
		}
		r.mu.Lock()
		delete(r.flight, id)
		r.mu.Unlock()
		close(ch)
	}()
	r.refreshServer(ctx, id, m)
}

// refreshServer does one server's reads. Every failure is recorded on its source and never stops the
// next kind.
func (r *refresher) refreshServer(ctx context.Context, id string, m mapping.Mapping) {
	checked := r.now().UTC().Format(time.RFC3339)
	kinds := mappedKinds(id, m)
	fail := func(k mappedKind, code string) {
		if ctx.Err() != nil {
			return // shutdown, not the server's failure
		}
		prev, perr := r.st.ItemSourceOf(ctx, id, k.kind)
		if err := r.st.MarkItemSourceFailed(ctx, id, k.kind, checked, code); err != nil {
			r.audit.Log("store_error", audit.Fields{Reason: "items_source"})
		} else if perr == nil && (prev == nil || prev.OK || prev.ErrorCode != code) {
			// Only a new failure is news: the app reads again on it, and a repeat would loop.
			r.noteChanged()
		}
		r.audit.Log("productivity_refresh", audit.Fields{Reason: id + " " + k.source + " " + code})
	}
	failAll := func(code string) {
		for _, k := range kinds {
			fail(k, code)
		}
	}
	up, ok := r.resolve(ctx, id)
	if !ok {
		failAll(srcOffline)
		return
	}
	listCtx, cancelList := context.WithTimeout(ctx, r.timeout)
	live, err := up.Tools(listCtx)
	cancelList()
	if err != nil {
		failAll(srcOffline)
		return
	}
	values := r.window()
	for _, k := range kinds {
		// Read for each call: a rule turned off during a slow call stops the next one.
		tools, err := r.st.ListTools(ctx, id)
		if err != nil {
			fail(k, srcStore)
			continue
		}
		tool := findTool(tools, k.read.Tool)
		if tool == nil || tool.Class != string(toolrules.ClassRead) || !usableTool(tool, live, string(toolrules.RuleRuns)) {
			fail(k, srcRuleOff)
			continue
		}
		args := mapping.Expand(k.read.Args, values)
		if args == nil {
			args = map[string]any{}
		}
		raw, err := json.Marshal(args)
		if err != nil {
			fail(k, srcShape)
			continue
		}
		callCtx, cancelCall := context.WithTimeout(ctx, r.timeout)
		res, err := up.Call(callCtx, k.read.Tool, raw)
		cancelCall()
		if err != nil {
			code := srcNoReply
			if errors.Is(err, mcpclient.ErrTooLarge) {
				code = srcTooLarge
			}
			fail(k, code)
			continue
		}
		items, truncated, err := k.perform(k.read, res, r.loc)
		if err != nil {
			fail(k, readErrorWord(err))
			continue
		}
		src := store.ItemSource{ServerID: id, Kind: k.kind, FetchedAt: checked, Checked: checked, Truncated: truncated}
		same := r.sameAsCached(ctx, src, items)
		if err := r.st.ReplaceItems(ctx, src, items); err != nil {
			fail(k, srcStore)
			continue
		}
		if !same {
			r.noteChanged()
		}
		r.audit.Log("productivity_refresh", audit.Fields{Reason: fmt.Sprintf("%s %s ok %d", id, k.source, len(items))})
	}
}

func (r *refresher) noteChanged() {
	if r.changed != nil {
		r.changed()
	}
}

// sameAsCached reports whether a read brought nothing new: the source was fine before, with the same
// truncation, and the records are the ones cached. The read's time alone is not a change. When the
// cache cannot be read it answers true, so a broken store does not make the app read without end.
func (r *refresher) sameAsCached(ctx context.Context, src store.ItemSource, items []store.Item) bool {
	prev, err := r.st.ItemSourceOf(ctx, src.ServerID, src.Kind)
	if err != nil {
		return true
	}
	if prev == nil || !prev.OK || prev.Truncated != src.Truncated {
		return false
	}
	rows, err := r.st.ListItems(ctx, src.Kind)
	if err != nil {
		return true
	}
	cached := map[string]string{}
	for _, row := range rows {
		if row.ServerID == src.ServerID {
			cached[row.ItemID] = row.Data
		}
	}
	fresh := map[string]string{}
	for _, it := range items {
		if _, seen := fresh[it.ItemID]; !seen { // the store keeps the first of a repeated id
			fresh[it.ItemID] = it.Data
		}
	}
	return maps.Equal(cached, fresh)
}

// readErrorWord turns a mapping error into the fixed word the source records.
func readErrorWord(err error) string {
	switch {
	case errors.Is(err, mapping.ErrToolError):
		return srcToolError
	case errors.Is(err, mapping.ErrNotStructured):
		return srcNotStructured
	default:
		return srcShape
	}
}

// sortedKeys returns the keys of a mapping set in order, so a refresh runs the same way each time.
func sortedKeys(maps map[string]mapping.Mapping) []string {
	out := make([]string, 0, len(maps))
	for id := range maps {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
