package server

// The `_acpcode/productivity/changed {what}` notification (productivity-area-plan, section 6). It has
// no content: the app reads again what it shows. It goes only to sockets that read a productivity
// state method with the full scope (the same sockets that may read the state), and each change kind
// is sent at most once per gap (500 ms), so a burst is one message. The send is queued without
// waiting, and the socket list is copied under the notifier's lock and sent after it is released.

import (
	"sort"
	"sync"
	"time"

	"acpcode/gateway/internal/jsonv"
)

const productivityChangedMethod = "_acpcode/productivity/changed"

// changedGap is the least time between two sends of the notification.
const changedGap = 500 * time.Millisecond

// changeNotifier holds the sockets to tell and the kinds that changed since the last send.
type changeNotifier struct {
	gap time.Duration

	mu      sync.Mutex
	subs    map[*client]struct{}
	pending map[string]struct{}
	last    time.Time   // when the last send ran
	timer   *time.Timer // a send is due, or nil
}

func newChangeNotifier(gap time.Duration) *changeNotifier {
	return &changeNotifier{gap: gap, subs: map[*client]struct{}{}, pending: map[string]struct{}{}}
}

// changedMessage is the notification for one kind. Its params hold the kind only.
func changedMessage(what string) []byte {
	params := jsonv.Obj()
	params.Set("what", jsonv.Str(what))
	msg := jsonv.Obj()
	msg.Set("jsonrpc", jsonv.Str("2.0"))
	msg.Set("method", jsonv.Str(productivityChangedMethod))
	msg.Set("params", params)
	return msg.Marshal()
}

// subscribe adds a socket to the ones told of changes.
func (n *changeNotifier) subscribe(c *client) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.subs[c] = struct{}{}
}

// pruneLocked drops closed sockets. It must be called with n.mu held.
func (n *changeNotifier) pruneLocked() {
	for c := range n.subs {
		if closedClient(c) {
			delete(n.subs, c)
		}
	}
}

// note records that a kind changed. It returns at once; the send happens later, on a timer.
func (n *changeNotifier) note(what string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.pruneLocked()
	if len(n.subs) == 0 {
		return
	}
	n.pending[what] = struct{}{}
	if n.timer != nil {
		return // a send is due and will carry this kind
	}
	wait := n.gap - time.Since(n.last)
	if wait < 0 {
		wait = 0
	}
	n.timer = time.AfterFunc(wait, n.flush)
}

// flush sends one message per pending kind to the sockets that are still open.
func (n *changeNotifier) flush() {
	n.mu.Lock()
	n.timer = nil
	kinds := make([]string, 0, len(n.pending))
	for k := range n.pending {
		kinds = append(kinds, k)
	}
	n.pending = map[string]struct{}{}
	n.last = time.Now()
	n.pruneLocked()
	subs := make([]*client, 0, len(n.subs))
	for c := range n.subs {
		subs = append(subs, c)
	}
	n.mu.Unlock()
	sort.Strings(kinds)
	for _, what := range kinds {
		msg := changedMessage(what)
		for _, c := range subs {
			c.send(msg)
		}
	}
}

// changes returns the notifier, making it on first use.
func (s *Server) changes() *changeNotifier {
	s.changesOnce.Do(func() { s.chg = newChangeNotifier(changedGap) })
	return s.chg
}

// noteChanged tells the sockets that read the productivity state that a kind changed.
func (s *Server) noteChanged(what string) {
	s.changes().note(what)
}

// watchChanges makes the socket with this connection one of those told of changes.
func (s *Server) watchChanges(conn int) {
	if c := s.clientByConn(conn); c != nil {
		s.changes().subscribe(c)
	}
}
