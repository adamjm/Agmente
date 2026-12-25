package mcpclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"sync"
)

// stdioTransport speaks newline-delimited JSON-RPC with a child process. Replies are matched by id.
// Any failure (a timeout, an oversize line, the output closing) kills the process, and the transport
// stays dead: a stopped server is not restarted by the client.
type stdioTransport struct {
	launch   Launcher
	maxBytes int

	started bool
	isDead  bool
	proc    Stdio
	lines   chan lineMsg
	done    chan struct{}
	once    sync.Once
}

type lineMsg struct {
	data []byte
	err  error
}

func newStdioTransport(launch Launcher, maxBytes int) *stdioTransport {
	return &stdioTransport{launch: launch, maxBytes: maxBytes}
}

// start launches the server once. A failed start is fatal.
func (s *stdioTransport) start(ctx context.Context) error {
	if s.isDead {
		return ErrClosed
	}
	if s.started {
		return nil
	}
	s.started = true
	p, err := s.launch(ctx)
	if err != nil || p.In == nil || p.Out == nil || p.Kill == nil {
		s.isDead = true
		if p.Kill != nil {
			p.Kill() // a process that started but cannot be used must not be left running
		}
		// A refusal the owner must see (a tool whose code changed) keeps its reason; any other start
		// failure stays the fixed transport error.
		var refused *Error
		if errors.As(err, &refused) && refused.Kind == KindToolChanged {
			return refused
		}
		return ErrTransport
	}
	s.proc = p
	s.lines = make(chan lineMsg, 16)
	s.done = make(chan struct{})
	go s.read(p.Out)
	return nil
}

// read splits the server's output into lines of at most maxBytes. It stops when done is closed.
func (s *stdioTransport) read(out io.Reader) {
	br := bufio.NewReaderSize(out, 64<<10)
	for {
		line, err := readLine(br, s.maxBytes)
		if err != nil {
			select {
			case s.lines <- lineMsg{err: err}:
			case <-s.done:
			}
			return
		}
		select {
		case s.lines <- lineMsg{data: line}:
		case <-s.done:
			return
		}
	}
}

func readLine(br *bufio.Reader, max int) ([]byte, error) {
	var out []byte
	for {
		chunk, more, err := br.ReadLine()
		if err != nil {
			return nil, err
		}
		out = append(out, chunk...)
		if len(out) > max {
			return nil, ErrTooLarge
		}
		if !more {
			return out, nil
		}
	}
}

// write sends one line, giving up when the context ends.
func (s *stdioTransport) write(ctx context.Context, line []byte) error {
	res := make(chan error, 1)
	go func() {
		_, err := s.proc.In.Write(append(line, '\n'))
		res <- err
	}()
	select {
	case err := <-res:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *stdioTransport) roundTrip(ctx context.Context, body []byte, id int64, version string) (rpcReply, error) {
	if err := s.start(ctx); err != nil {
		return rpcReply{}, err
	}
	if err := s.write(ctx, body); err != nil {
		s.fail()
		return rpcReply{}, err
	}
	want := strconv.FormatInt(id, 10)
	for {
		select {
		case <-ctx.Done():
			s.fail()
			return rpcReply{}, ctx.Err()
		case m := <-s.lines:
			if m.err != nil {
				s.fail()
				return rpcReply{}, m.err
			}
			if !json.Valid(m.data) {
				continue // not JSON: ignored, as noise on the output
			}
			env, err := object(m.data)
			if err != nil {
				if m.data[0] != '{' {
					continue // not an object: noise too
				}
				s.fail() // a repeated key: which id or result is meant is not known
				return rpcReply{}, ErrProtocol
			}
			var method string
			if field(env, "method", &method) != nil {
				continue
			}
			if method != "" {
				if reqID := env["id"]; len(reqID) > 0 {
					// A request from the server (for example sampling). The client does not
					// serve it; it answers "method not found" so the server is not left waiting.
					reply := `{"jsonrpc":"2.0","id":` + string(reqID) + `,"error":{"code":-32601,"message":"method not found"}}`
					if err := s.write(ctx, []byte(reply)); err != nil {
						s.fail()
						return rpcReply{}, err
					}
				}
				continue
			}
			if string(env["id"]) != want {
				continue
			}
			reply, err := replyOf(env)
			if err != nil {
				s.fail()
				return rpcReply{}, err
			}
			return reply, nil
		}
	}
}

// notify sends a notification; the server sends nothing back for one.
func (s *stdioTransport) notify(ctx context.Context, body []byte, version string) error {
	if err := s.start(ctx); err != nil {
		return err
	}
	if err := s.write(ctx, body); err != nil {
		s.fail()
		return err
	}
	return nil
}

func (s *stdioTransport) dead() bool { return s.isDead }

func (s *stdioTransport) close() { s.fail() }

// fail stops the process once. Kill must make the reader end; the reader then sees the output close.
func (s *stdioTransport) fail() {
	s.isDead = true
	if !s.started || s.proc.Kill == nil {
		return
	}
	s.once.Do(func() {
		if s.done != nil {
			close(s.done)
		}
		s.proc.Kill()
	})
}
