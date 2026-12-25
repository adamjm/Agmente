package server

// Tail replay (docs/design/goals-build-plan.md, phase 23, extension "tail").
//
// `_acpcode/sessions/subscribe {sessionId, afterSeq: 0, tailTurns: 1..50}` replays only from the
// start of the n-th last turn, not from the beginning of the session. The reply adds:
//   - fromSeq: the seq the replay starts at (1 when the session has no more turns than asked);
//   - turnsBefore: the turns logged before fromSeq, so turn numbers stay right;
//   - state: the last of each session-wide update kind logged before fromSeq, as logged, so the
//     phone still shows the commands, mode, config, usage, title and plan.
//
// headSeq, fromSeq and the subscription are decided under the same lock as the plain subscribe
// (subscribe.go), so the replay and the live events meet at headSeq with no gap or duplicate. The
// history below headSeq never changes, so turnsBefore and state are read after the lock is
// released; the subscription is registered first and its live events wait until the replay runs.

import (
	"context"
	"encoding/json"
	"sort"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/store"
)

const (
	maxTailTurns = 50
	// tailStateScan bounds how far back the state search reads: at most this many events before
	// fromSeq, in pages, and it stops early once every kind is found.
	tailStateScan = 2000
	tailStatePage = 500
)

// tailGroups maps a session/update kind to the state group it belongs to. plan_update is Bob's name
// for the plan (D-070), so both share one group; the newest of the group wins.
var tailGroups = map[string]string{
	"available_commands_update": "available_commands_update",
	"current_mode_update":       "current_mode_update",
	"config_option_update":      "config_option_update",
	"usage_update":              "usage_update",
	"session_info_update":       "session_info_update",
	"plan":                      "plan",
	"plan_update":               "plan",
	"plan_removed":              "plan",
}

// tailParams reads tailTurns. It returns 0 when the key is absent. A bad value, or tailTurns with a
// non-zero afterSeq, is refused: a tail is a way to start a replay, not to resume one.
func tailParams(params *jsonv.Value, after int64) (int, *rpcError) {
	v := params.Get("tailTurns")
	if v.IsNull() {
		return 0, nil
	}
	n, ok := v.Int()
	if !ok || v.Kind != jsonv.Number || n < 1 || n > maxTailTurns {
		return 0, invalidParams("tailTurns must be an integer from 1 to 50")
	}
	if after != 0 {
		return 0, invalidParams("tailTurns cannot be used with afterSeq")
	}
	return int(n), nil
}

// tailFrom decides fromSeq from the last n+1 turn starts: the start of the n-th last turn, or 1 when
// the session has no more turns than n. Called under the event lock with the head.
func (s *Server) tailFrom(ctx context.Context, sid string, n int) (int64, error) {
	starts, err := s.store.TurnStartSeqs(ctx, sid, n+1)
	if err != nil {
		return 0, err
	}
	if len(starts) > n {
		return starts[len(starts)-n], nil
	}
	return 1, nil
}

// tailState reads, backwards from fromSeq, the last message of each state group. It reads at most
// tailStateScan events in pages of tailStatePage, and stops once every group is found. A group whose
// newest message is plan_removed is left out. The messages are returned as logged, oldest first.
func (s *Server) tailState(ctx context.Context, sid string, from int64) ([]json.RawMessage, error) {
	found := map[string]store.Event{} // group -> newest event of that group
	gone := map[string]bool{}         // group whose newest message removed it
	seen := map[string]bool{}
	cursor := from
	scanned := 0
	groups := len(allTailGroups())
	for scanned < tailStateScan && len(seen) < groups {
		page := min(tailStatePage, tailStateScan-scanned)
		evs, err := s.store.EventsBefore(ctx, sid, cursor, page)
		if err != nil {
			return nil, err
		}
		if len(evs) == 0 {
			break
		}
		for _, e := range evs {
			scanned++
			cursor = e.Seq
			if e.Kind != "update" {
				continue
			}
			var m struct {
				Params struct {
					Update struct {
						SessionUpdate string `json:"sessionUpdate"`
					} `json:"update"`
				} `json:"params"`
			}
			if json.Unmarshal([]byte(e.Message), &m) != nil {
				continue
			}
			group, ok := tailGroups[m.Params.Update.SessionUpdate]
			if !ok || seen[group] {
				continue
			}
			seen[group] = true
			if m.Params.Update.SessionUpdate == "plan_removed" {
				gone[group] = true
				continue
			}
			found[group] = e
		}
	}
	var events []store.Event
	for group, e := range found {
		if !gone[group] {
			events = append(events, e)
		}
	}
	sort.Slice(events, func(i, j int) bool { return events[i].Seq < events[j].Seq })
	out := make([]json.RawMessage, 0, len(events))
	for _, e := range events {
		out = append(out, json.RawMessage(e.Message))
	}
	return out, nil
}

// allTailGroups lists the distinct state groups once.
func allTailGroups() []string {
	seen := map[string]bool{}
	var out []string
	for _, g := range tailGroups {
		if !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	return out
}

// subscribeTail is the tailTurns branch of subscribe. It registers the subscription and reads the
// head and fromSeq under the event lock, then the history below fromSeq, then answers.
func (s *Server) subscribeTail(c *client, id *jsonv.Value, sid, pid string, n int) {
	reply := func(result any, rerr *rpcError) {
		if rerr != nil {
			c.send(rpcErrorResponse(id, rerr))
		} else {
			c.send(rpcResult(id, result))
		}
	}
	ctx, cancel := context.WithCancel(c.ctx)
	sub := &subscription{c: c, sid: sid, cancel: cancel, replaying: true, project: pid}
	s.evMu.Lock()
	if s.isDeleting(sid) { // delete_mark.go
		s.evMu.Unlock()
		cancel()
		reply(nil, unknownSessionError())
		return
	}
	head, err := s.store.HeadSeq(ctx, sid)
	var from int64
	if err == nil {
		from, err = s.tailFrom(ctx, sid, n)
	}
	if err != nil {
		s.evMu.Unlock()
		cancel()
		reply(nil, &rpcError{Code: rpcInternal, Message: "cannot read events"})
		return
	}
	set := s.subs[sid]
	if set == nil {
		set = map[*client]*subscription{}
		s.subs[sid] = set
	}
	if old := set[c]; old != nil {
		old.cancel()
	}
	set[c] = sub
	s.evMu.Unlock()

	turnsBefore, err := s.store.TurnStartsBefore(ctx, sid, from)
	var state []json.RawMessage
	if err == nil {
		state, err = s.tailState(ctx, sid, from)
	}
	if err != nil {
		s.evMu.Lock()
		if s.subs[sid][c] == sub {
			delete(s.subs[sid], c)
			if len(s.subs[sid]) == 0 {
				delete(s.subs, sid)
			}
		}
		s.evMu.Unlock()
		cancel()
		reply(nil, &rpcError{Code: rpcInternal, Message: "cannot read events"})
		return
	}
	if state == nil {
		state = []json.RawMessage{}
	}
	reply(map[string]any{"headSeq": head, "fromSeq": from, "turnsBefore": turnsBefore, "state": state}, nil)
	s.audit.Log("subscribe", with(c.who, audit.Fields{Project: pid, Reason: "tail"}))
	go s.replay(ctx, sub, from-1, head)
}
