package server

// Health of the productivity area's MCP servers (productivity-area-plan, D-145). A check starts the
// server the way the workspace proxy does (upstream.Connect, with the same sandbox for a stdio
// server), sends initialize and tools/list, and closes it. It never calls a tool, never changes the
// catalogue or the owner's rules, and writes only reachable, error_code, since and checked. The
// error words are fixed: no URL, command, argument or server text is stored or logged.
//
// The loop checks a server when it has not been checked for healthEvery, at start, when the rules
// list is read (wake), and on its timer. It runs off the request path, so a slow server never holds
// a socket or the gateway lock.

import (
	"context"
	"errors"
	"sync"
	"time"

	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/upstream"
)

// healthEvery is how old a check may be before the server is checked again.
const healthEvery = 5 * time.Minute

// healthTimeout bounds one whole check of one server.
const healthTimeout = 20 * time.Second

// healthConn is the part of an MCP client a check uses. It has no call of a tool, so a check cannot
// run one.
type healthConn interface {
	Initialize(ctx context.Context) error
	ListTools(ctx context.Context) ([]mcpclient.Tool, error)
	Close() error
}

// checked is one server's last check: when, and of which definition of the server.
type checked struct {
	at          time.Time
	fingerprint string
}

// healthChecker runs the checks. Its fields are set before start; the test hooks are the clock, the
// server list and the dial function.
type healthChecker struct {
	st    *store.Store
	now   func() time.Time
	list  func() ([]mcpservers.Full, error)
	dial  func(ctx context.Context, f mcpservers.Full) (healthConn, error)
	every time.Duration
	// timeout bounds one check.
	timeout time.Duration
	// changed is called when a server's reachable state changes; nil in tests.
	changed func()

	wakeCh chan struct{}
	done   chan struct{}
	cancel context.CancelFunc

	mu   sync.Mutex
	last map[string]checked // server id -> its last check
}

// newHealthChecker makes a checker with the production cadence. list and dial come from the server.
func newHealthChecker(st *store.Store, list func() ([]mcpservers.Full, error), dial func(context.Context, mcpservers.Full) (healthConn, error)) *healthChecker {
	return &healthChecker{
		st: st, now: time.Now, list: list, dial: dial,
		every: healthEvery, timeout: healthTimeout,
		wakeCh: make(chan struct{}, 1), last: map[string]checked{},
	}
}

// healthCode maps a client error to one of the fixed words.
func healthCode(err error) string {
	switch {
	case errors.Is(err, mcpclient.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, mcpclient.ErrTransport), errors.Is(err, mcpclient.ErrClosed):
		return "unreachable"
	default:
		return "bad_reply"
	}
}

// checkOne runs one check of one server. It returns whether the server answered, and the error word
// when it did not.
func (h *healthChecker) checkOne(ctx context.Context, f mcpservers.Full) (bool, string) {
	cctx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	c, err := h.dial(cctx, f)
	if err != nil || c == nil {
		return false, "start_failed"
	}
	defer func() { _ = c.Close() }()
	if err := c.Initialize(cctx); err != nil {
		return false, healthCode(err)
	}
	if _, err := c.ListTools(cctx); err != nil {
		return false, healthCode(err)
	}
	return true, ""
}

// runDue checks every server that is due, and records each result. A server is due when it was not
// checked for every, or its entry or secrets changed since. A check cut short by shutdown is not
// recorded.
//
// A stdio server marked sandbox "none" is never started here (D-147). It runs as the gateway user
// with no sandbox and may drive Mac apps, so only a use the owner set up starts it, not a timer. Its
// state is "unknown".
func (h *healthChecker) runDue(ctx context.Context) {
	list, err := h.list()
	if err != nil {
		return
	}
	for _, f := range list {
		if ctx.Err() != nil {
			return
		}
		if unsandboxed(f.Entry) {
			h.forget(ctx, f.Entry.ID)
			continue
		}
		fp := proxyFingerprint(f)
		now := h.now()
		h.mu.Lock()
		last, seen := h.last[f.Entry.ID]
		h.mu.Unlock()
		if seen && last.fingerprint == fp && now.Sub(last.at) < h.every {
			continue
		}
		reach, code := h.checkOne(ctx, f)
		if ctx.Err() != nil {
			return
		}
		at := h.now()
		h.mu.Lock()
		h.last[f.Entry.ID] = checked{at: at, fingerprint: fp}
		h.mu.Unlock()
		h.record(ctx, f.Entry.ID, reach, code, at)
	}
}

func unsandboxed(e mcpservers.Entry) bool { return e.Transport == "stdio" && e.SandboxMode() == "none" }

// record stores one result and tells of a change of state. An unchanged state is not told: the app
// reads the rules list again on a notice, and that read wakes this loop.
func (h *healthChecker) record(ctx context.Context, id string, reach bool, code string, at time.Time) {
	before, _, berr := h.st.SourceState(ctx, id)
	if err := h.st.SetSourceHealth(ctx, id, reach, code, at.UTC().Format(time.RFC3339Nano)); err != nil {
		return
	}
	after := "offline"
	if reach {
		after = "ok"
	}
	if berr == nil && before != after && h.changed != nil {
		h.changed()
	}
}

// forget drops the recorded state of a server that is no longer checked (it was sandboxed before).
func (h *healthChecker) forget(ctx context.Context, id string) {
	state, _, err := h.st.SourceState(ctx, id)
	if err != nil || state == "unknown" {
		return
	}
	if err := h.st.ClearSourceHealth(ctx, id); err == nil && h.changed != nil {
		h.changed()
	}
}

// runSafe keeps a panic in a check from ending the gateway (D-033). Its value is not logged.
func (h *healthChecker) runSafe(ctx context.Context) {
	defer func() { _ = recover() }()
	h.runDue(ctx)
}

// wake asks the loop to look now. It never blocks: one request waits at most.
func (h *healthChecker) wake() {
	select {
	case h.wakeCh <- struct{}{}:
	default:
	}
}

// start runs the loop until stop. It runs once at once.
func (h *healthChecker) start() {
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.done = make(chan struct{})
	go func() {
		defer close(h.done)
		h.runSafe(ctx)
		// The loop looks more often than it checks, so a server checked between two looks (after a
		// wake) is not left until almost twice every.
		t := time.NewTicker(max(h.every/5, time.Millisecond))
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-h.wakeCh:
				h.runSafe(ctx)
			case <-t.C:
				h.runSafe(ctx)
			}
		}
	}()
}

// stop ends the loop and waits for a check in progress to end.
func (h *healthChecker) stop() {
	if h.cancel == nil {
		return
	}
	h.cancel()
	<-h.done
}

// healthOf returns the server's checker, making it on first use.
func (s *Server) healthOf() *healthChecker {
	s.healthOnce.Do(func() {
		s.health = newHealthChecker(s.store, s.healthList, s.healthDial)
		s.health.changed = func() { s.noteChanged(changedRules) } // the rules list shows the state
	})
	return s.health
}

// startHealth starts the checks. Without the productivity block there are no productivity servers to
// check, so nothing starts.
func (s *Server) startHealth() {
	if s.cfg.Productivity == nil {
		return
	}
	s.healthOf().start()
}

// stopHealth ends the checks. It runs at shutdown, before the upstream clients close.
func (s *Server) stopHealth() {
	if s.cfg.Productivity == nil || s.health == nil {
		return
	}
	s.health.stop()
}

// wakeHealth asks for a check soon (the rules list calls it, so a new server is checked at once).
func (s *Server) wakeHealth() {
	if s.cfg.Productivity == nil {
		return
	}
	s.healthOf().wake()
}

// healthList returns every server of the gateway's list, with its secrets, for a check.
func (s *Server) healthList() ([]mcpservers.Full, error) {
	entries, err := s.library().Entries()
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.ID)
	}
	found, _, err := s.library().Resolve(ids)
	return found, err
}

// healthDial starts a server's client as the workspace proxy does: a stdio server under its sandbox,
// with the launches spaced (srtLaunchGate).
func (s *Server) healthDial(ctx context.Context, f mcpservers.Full) (healthConn, error) {
	if f.Entry.Transport == "stdio" {
		srtLaunchGate()
	}
	c, err := upstream.Connect(f.Entry, f.Secrets, s.upstreamOptions())
	if err != nil {
		return nil, err
	}
	return c, nil
}
