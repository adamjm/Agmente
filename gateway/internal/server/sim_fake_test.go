package server

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"

	"acpcode/gateway/internal/store"
)

type simFrame struct {
	typ  websocket.MessageType
	data []byte
}

type simConn struct {
	inbound   chan simFrame
	outbound  chan simFrame
	closed    chan struct{}
	closeOnce sync.Once
	mu        sync.Mutex
	frames    []simFrame
}

func newSimConn() *simConn {
	return &simConn{
		inbound:  make(chan simFrame),
		outbound: make(chan simFrame, 128),
		closed:   make(chan struct{}),
	}
}

func (c *simConn) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	select {
	case f := <-c.inbound:
		return f.typ, f.data, nil
	case <-ctx.Done():
		return websocket.MessageText, nil, ctx.Err()
	case <-c.closed:
		return websocket.MessageText, nil, errors.New("sim connection closed")
	}
}

func (c *simConn) Write(ctx context.Context, typ websocket.MessageType, b []byte) error {
	select {
	case <-c.closed:
		return errors.New("sim connection closed")
	default:
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.closed:
		return errors.New("sim connection closed")
	case c.outbound <- simFrame{typ: typ, data: append([]byte(nil), b...)}:
		c.mu.Lock()
		c.frames = append(c.frames, simFrame{typ: typ, data: append([]byte(nil), b...)})
		c.mu.Unlock()
		return nil
	}
}

func (c *simConn) Close(websocket.StatusCode, string) error {
	return c.CloseNow()
}

func (c *simConn) CloseNow() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return nil
}

func (c *simConn) sentFrames() []simFrame {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]simFrame, len(c.frames))
	copy(out, c.frames)
	return out
}

type simAgentState struct {
	inbox        chan []byte
	outbox       chan []byte
	exited       chan struct{}
	stdoutDone   chan struct{}
	inputClosed  chan struct{}
	outputClosed chan struct{}
	inputOnce    sync.Once
	outputOnce   sync.Once
	exitOnce     sync.Once
	mu           sync.Mutex
	pid          int
	exitCode     *int
	exitSignal   string
	written      [][]byte
	emitted      [][]byte
	signals      []syscall.Signal
}

func newSimAgentState(pid int) *simAgentState {
	return &simAgentState{
		inbox:        make(chan []byte, 128),
		outbox:       make(chan []byte, 128),
		exited:       make(chan struct{}),
		stdoutDone:   make(chan struct{}),
		inputClosed:  make(chan struct{}),
		outputClosed: make(chan struct{}),
		pid:          pid,
	}
}

func (s *simAgentState) write(line []byte) (int, error) {
	select {
	case <-s.inputClosed:
		return 0, errors.New("sim agent input closed")
	default:
	}
	select {
	case <-s.inputClosed:
		return 0, errors.New("sim agent input closed")
	case s.inbox <- append([]byte(nil), line...):
		s.mu.Lock()
		s.written = append(s.written, append([]byte(nil), line...))
		s.mu.Unlock()
		return len(line), nil
	default:
		return 0, os.ErrDeadlineExceeded
	}
}

func (s *simAgentState) setWriteDeadline(time.Time) error { return nil }

func (s *simAgentState) closeInput() error {
	s.inputOnce.Do(func() { close(s.inputClosed) })
	return nil
}

func (s *simAgentState) read() ([]byte, error) {
	select {
	case <-s.outputClosed:
		return nil, io.EOF
	default:
	}
	select {
	case <-s.outputClosed:
		return nil, io.EOF
	case b := <-s.outbox:
		s.mu.Lock()
		s.emitted = append(s.emitted, append([]byte(nil), b...))
		s.mu.Unlock()
		return b, nil
	}
}

func (s *simAgentState) closeOutput() error {
	s.outputOnce.Do(func() { close(s.outputClosed) })
	return nil
}

func (s *simAgentState) exit(code int, signal syscall.Signal) {
	s.exitOnce.Do(func() {
		s.mu.Lock()
		c := code
		s.exitCode = &c
		if signal != 0 {
			s.exitCode = nil
			s.exitSignal = signalName(signal)
		}
		s.mu.Unlock()
		_ = s.closeOutput()
		close(s.exited)
	})
}

type simAgentWriter struct{ state *simAgentState }

func (w *simAgentWriter) Write(p []byte) (int, error) { return w.state.write(p) }
func (w *simAgentWriter) SetWriteDeadline(t time.Time) error {
	return w.state.setWriteDeadline(t)
}
func (w *simAgentWriter) Close() error { return w.state.closeInput() }

type simAgentReader struct{ state *simAgentState }

func (r *simAgentReader) Read(p []byte) (int, error) {
	b, err := r.state.read()
	if err != nil {
		return 0, err
	}
	return copy(p, b), nil
}
func (r *simAgentReader) Close() error { return r.state.closeOutput() }

type simAgentLifecycle struct{ state *simAgentState }

func (l *simAgentLifecycle) pid() int {
	l.state.mu.Lock()
	defer l.state.mu.Unlock()
	return l.state.pid
}
func (l *simAgentLifecycle) exitInfo() (*int, string) {
	l.state.mu.Lock()
	defer l.state.mu.Unlock()
	return l.state.exitCode, l.state.exitSignal
}
func (l *simAgentLifecycle) terminate(time.Duration) { l.state.exit(0, 0) }
func (l *simAgentLifecycle) signal(sig syscall.Signal) {
	l.state.mu.Lock()
	l.state.signals = append(l.state.signals, sig)
	l.state.mu.Unlock()
	if sig == syscall.SIGKILL {
		l.state.exit(0, sig)
	}
}

type simRunner struct {
	mu      sync.Mutex
	nextPID int
	agents  map[string]*simAgentState
	starts  []store.Project
	ready   chan *simAgentState
}

func newSimRunner() *simRunner {
	return &simRunner{agents: map[string]*simAgentState{}, ready: make(chan *simAgentState, 16)}
}

func (r *simRunner) start(p store.Project, home string) (*agentProcess, error) {
	r.mu.Lock()
	r.nextPID++
	state := newSimAgentState(r.nextPID)
	key := p.ID
	if p.Secondary && p.Runner != "" {
		key += "@" + p.Runner
	}
	r.agents[key] = state
	r.starts = append(r.starts, p)
	r.mu.Unlock()
	r.ready <- state
	return &agentProcess{
		stdin:      &simAgentWriter{state: state},
		stdout:     &simAgentReader{state: state},
		exited:     state.exited,
		stdoutDone: state.stdoutDone,
		lifecycle:  &simAgentLifecycle{state: state},
	}, nil
}

func (r *simRunner) exec(context.Context, store.Project, string, []string, []string, []byte) (gitResult, error) {
	return gitResult{}, errors.New("sim runner cannot execute git")
}

func (r *simRunner) oneOff(context.Context, store.Project, string, oneOffCmd, []byte) (gitResult, error) {
	return gitResult{}, errors.New("sim runner cannot execute one-off commands")
}

func (r *simRunner) agent(projectID string) *simAgentState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.agents[projectID]
}

func (r *simRunner) agentFor(p store.Project) *simAgentState {
	key := p.ID
	if p.Secondary && p.Runner != "" {
		key += "@" + p.Runner
	}
	return r.agent(key)
}

var _ clientConn = (*websocket.Conn)(nil)
var _ agentWriter = (*os.File)(nil)
var _ agentReader = (*os.File)(nil)
var _ runner = (*simRunner)(nil)
