package server

// The Mac's side of pairing: the control socket the `pair` command talks to, and the window it opens
// (simplify-build-plan 3, D-177). The socket serves only the pairing exchange. One line from the
// command opens a window and gets the secret back; the command then gets each offer's digits and
// sends its answer. Closing the command's connection ends the window.

import (
	"encoding/json"
	"errors"
	"net"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/control"
	"acpcode/gateway/internal/pairing"
)

// ctlReadTimeout bounds the first line of a command's connection.
const ctlReadTimeout = 10 * time.Second

// ctlWriteTimeout bounds one message to the command.
const ctlWriteTimeout = 5 * time.Second

// errNoOffer is an answer when no offer waits for one.
var errNoOffer = errors.New("no offer is waiting for an answer")

// ctlConn is one `pair` command's connection. Writes come from several goroutines, so they are serialized.
type ctlConn struct {
	conn net.Conn
	wmu  chan struct{} // one writer at a time: a one-slot semaphore
}

func newCtlConn(conn net.Conn) *ctlConn { return &ctlConn{conn: conn, wmu: make(chan struct{}, 1)} }

// send writes one message line. A nil connection or a failed write is ignored: the command has gone.
func (c *ctlConn) send(v any) {
	if c == nil {
		return
	}
	c.wmu <- struct{}{}
	defer func() { <-c.wmu }()
	c.write(v)
}

// write is send for a caller that holds wmu.
func (c *ctlConn) write(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(ctlWriteTimeout))
	_, _ = c.conn.Write(append(data, '\n'))
}

// ctlRequest is one line from the command.
type ctlRequest struct {
	Op  string `json:"op"`
	Yes bool   `json:"yes"`
}

// openControl makes the control socket. Without it the gateway still runs: a second gateway on the
// same state folder has to start as before, and no fault here may stop the one that serves the phones.
func (s *Server) openControl() {
	ln, stop, err := control.Listen(s.cfg.StateDir)
	s.ctlLn, s.ctlStop = ln, stop
	if err != nil {
		s.audit.Log("control_unavailable", audit.Fields{Reason: err.Error()})
	}
}

// closeControl closes the control socket, if there is one, and lets go of its lock.
func (s *Server) closeControl() {
	if s.ctlStop != nil {
		s.ctlStop()
	}
}

// serveControl accepts the commands' connections until the listener closes.
func (s *Server) serveControl(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(100 * time.Millisecond) // out of file handles, say: try again
			continue
		}
		go s.handleControl(conn)
	}
}

// handleControl serves one command: open a window, then answer its offers until the command leaves.
func (s *Server) handleControl(conn net.Conn) {
	defer conn.Close()
	if err := control.CheckPeer(conn); err != nil {
		s.audit.Log("control_refused", audit.Fields{Reason: "peer"})
		return
	}
	ctl := newCtlConn(conn)
	sc := control.NewScanner(conn)
	_ = conn.SetReadDeadline(time.Now().Add(ctlReadTimeout))
	if !sc.Scan() {
		return
	}
	var first ctlRequest
	if err := json.Unmarshal(sc.Bytes(), &first); err != nil || first.Op != "open" {
		ctl.send(map[string]any{"ok": false, "error": "send {\"op\":\"open\"} first"})
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	// Hold the writer until the secret is sent, so a second `pair` that replaces this window at once
	// cannot put its "replaced" in front of the reply.
	ctl.wmu <- struct{}{}
	secret, err := s.pairOpen(ctl)
	if err != nil {
		ctl.write(map[string]any{"ok": false, "error": "the gateway could not open a window"})
		<-ctl.wmu
		return
	}
	defer s.pairCtlGone(ctl)
	ctl.write(map[string]any{"ok": true, "secret": secret, "seconds": int(pairing.WindowLength / time.Second)})
	<-ctl.wmu

	for sc.Scan() {
		var req ctlRequest
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil || req.Op != "answer" {
			ctl.send(map[string]any{"ok": false, "error": "unknown request"})
			continue
		}
		if err := s.pairAnswer(ctl, req.Yes); err != nil {
			ctl.send(map[string]any{"ok": false, "error": err.Error()})
		}
	}
}

// pairOpen opens a window for the command. A window that is open is replaced: its offer, if any, is
// refused, and its command is told so.
func (s *Server) pairOpen(ctl *ctlConn) (string, error) {
	secret, err := pairing.NewSecret()
	if err != nil {
		return "", err
	}
	now := time.Now()
	pw := &pairWindow{
		win:   pairing.NewWindow(secret, now, pairing.WindowLength),
		owner: ctl,
		ended: make(chan struct{}),
	}
	s.pair.mu.Lock()
	if s.pair.closed {
		s.pair.mu.Unlock()
		return "", errors.New("the gateway is stopping")
	}
	var note func()
	if old := s.pair.cur; old != nil {
		note = s.endWindowLocked(old, decideReplaced)
	}
	s.pair.cur = pw
	pw.timer = time.AfterFunc(pairing.WindowLength, func() { s.pairTimeout(pw) })
	s.pair.mu.Unlock()
	if note != nil {
		note()
	}
	s.audit.Log("pair_opened", audit.Fields{Reason: "window"})
	return secret, nil
}

// pairAnswer records the command's answer to the offer waiting in its window. The offer's own socket
// then pays out a yes, or refuses.
func (s *Server) pairAnswer(ctl *ctlConn, yes bool) error {
	s.pair.mu.Lock()
	defer s.pair.mu.Unlock()
	pw := s.pair.cur
	if pw == nil || pw.owner != ctl || pw.offer == nil {
		return errNoOffer
	}
	off := pw.offer
	pw.offer = nil
	pw.win.Finish()
	if yes {
		off.decide <- decideYes
	} else {
		off.decide <- decideNo
	}
	return nil
}

// pairCtlGone ends the command's window when the command leaves. An offer it held is refused.
func (s *Server) pairCtlGone(ctl *ctlConn) {
	s.pair.mu.Lock()
	pw := s.pair.cur
	if pw == nil || pw.owner != ctl {
		s.pair.mu.Unlock()
		return
	}
	note := s.endWindowLocked(pw, decideCLIGone)
	s.pair.mu.Unlock()
	if note != nil {
		note()
	}
}

// pairTimeout ends a window at its time. An offer that holds it is refused as expired by its own socket.
func (s *Server) pairTimeout(pw *pairWindow) {
	s.pair.mu.Lock()
	if s.pair.cur != pw {
		s.pair.mu.Unlock()
		return
	}
	note := s.endWindowLocked(pw, decideExpired)
	s.pair.mu.Unlock()
	if note != nil {
		note()
	}
}

// pairStopWait bounds how long a stop waits for /pair sockets to finish.
const pairStopWait = 6 * time.Second

// endPairing ends pairing at shutdown: no new window or socket, the open window ends, and a pairing
// that is being stored is finished before the gateway goes on to stop.
func (s *Server) endPairing() {
	s.pair.mu.Lock()
	s.pair.closed = true
	var note func()
	if pw := s.pair.cur; pw != nil {
		note = s.endWindowLocked(pw, decideCLIGone)
	}
	s.pair.mu.Unlock()
	if note != nil {
		note()
	}
	served := make(chan struct{})
	go func() {
		s.pair.serving.Wait()
		close(served)
	}()
	select {
	case <-served:
	case <-time.After(pairStopWait):
		s.audit.Log("pair_refused", audit.Fields{Reason: "stop_timeout"})
	}
}

// endWindowLocked ends pw, which must be the current window, and wakes the sockets waiting on it. An
// offer that holds the window is decided, and its own socket reports the result. A window whose offer
// was already decided has nothing left to report. Only a window no offer took is reported here: the
// returned function does that, and must run after the lock is released. Caller holds s.pair.mu.
func (s *Server) endWindowLocked(pw *pairWindow, why pairDecision) func() {
	if s.pair.cur == pw {
		s.pair.cur = nil
	}
	if pw.timer != nil {
		pw.timer.Stop()
	}
	if !pw.done {
		pw.done = true
		close(pw.ended)
	}
	if off := pw.offer; off != nil {
		pw.offer = nil
		pw.win.Finish()
		off.decide <- why
		return nil
	}
	if pw.win.Phase() != pairing.Open {
		return nil
	}
	owner := pw.owner
	switch why {
	case decideExpired:
		return func() {
			s.audit.Log("pair_refused", audit.Fields{Reason: "expired"})
			owner.send(map[string]any{"event": "result", "outcome": outcomeExpired})
		}
	case decideReplaced:
		return func() { owner.send(map[string]any{"event": "result", "outcome": outcomeReplaced}) }
	}
	return nil
}
