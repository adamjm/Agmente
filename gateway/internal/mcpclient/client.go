package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"
)

const (
	// ProtocolVersion is the version the client asks for. The server must answer with one of the
	// versions in supportedVersions, or the client refuses it.
	ProtocolVersion = "2025-11-25"
	// MaxTools is the most tools a server may list in total.
	MaxTools = 500
	// DefaultMaxMessageBytes caps one reply (HTTP body, SSE stream, or stdio line).
	DefaultMaxMessageBytes = 1 << 20
	defaultCallTimeout     = 30 * time.Second
	maxPages               = 100
	// maxListFactor times MaxMessageBytes bounds all pages of one tool list together.
	maxListFactor = 4
)

var supportedVersions = map[string]bool{"2025-11-25": true, "2025-06-18": true, "2025-03-26": true}

// Options bound one client. Zero values take the defaults.
type Options struct {
	CallTimeout     time.Duration // per request; default 30 s
	MaxMessageBytes int           // per reply; default 1 MiB
}

// Header is one HTTP header to send on every request (a secret goes here, never in the URL).
type Header struct {
	Name  string
	Value string
}

// Stdio is a started server: its standard input, its standard output and a way to stop it.
// Kill must end the process and make Out return an error.
type Stdio struct {
	In   io.WriteCloser
	Out  io.Reader
	Kill func()
}

// Launcher starts a stdio server. The context is for the start only: the process must not be bound
// to it, because a call may be cancelled while the server should keep running. The caller decides
// the command, arguments, environment and sandbox.
type Launcher func(ctx context.Context) (Stdio, error)

// Tool is one tool a server lists. InputSchema is the schema as the server sent it.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

// transport is one way to talk to a server. It is used by one call at a time (Client holds a lock).
type transport interface {
	roundTrip(ctx context.Context, body []byte, id int64, version string) (rpcReply, error)
	notify(ctx context.Context, body []byte, version string) error
	// dead reports whether the transport can no longer be used (a stdio server was killed).
	dead() bool
	close()
}

// rpcReply is the result or the error of one request.
type rpcReply struct {
	Result json.RawMessage
	Error  *rpcErr
}

// rpcErr's message is read and then dropped: it is the server's own text.
type rpcErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// Client talks to one MCP server. It is not safe to use from several goroutines at once; calls are
// serialised by a lock. A client is used for one session: after a timeout on stdio it is closed.
type Client struct {
	mu          sync.Mutex
	t           transport
	opts        Options
	nextID      int64
	initialized bool
	version     string
	closed      bool
}

func withDefaults(o Options) Options {
	if o.CallTimeout <= 0 {
		o.CallTimeout = defaultCallTimeout
	}
	if o.MaxMessageBytes <= 0 {
		o.MaxMessageBytes = DefaultMaxMessageBytes
	}
	return o
}

// NewHTTP returns a client for a streamable HTTP server. The endpoint must be https, or http to a
// loopback host. Redirects are not followed. Nothing is sent until the first call.
func NewHTTP(endpoint string, headers []Header, opts Options) *Client {
	o := withDefaults(opts)
	return &Client{t: newHTTPTransport(endpoint, headers, o.MaxMessageBytes), opts: o}
}

// NewStdio returns a client for a stdio server. The launcher runs on the first call, once.
func NewStdio(launch Launcher, opts Options) *Client {
	o := withDefaults(opts)
	return &Client{t: newStdioTransport(launch, o.MaxMessageBytes), opts: o}
}

// Initialize runs the handshake: initialize, then notifications/initialized. It is done once; later
// calls return at once. Calls do it themselves when it has not run.
func (c *Client) Initialize(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	return c.ensureLocked(ctx)
}

// ListTools returns every tool the server lists, following its pages. More than MaxTools is refused.
func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, ErrClosed
	}
	if err := c.ensureLocked(ctx); err != nil {
		return nil, err
	}
	// The call timeout also bounds the whole listing, so a server cannot page for hours.
	ctx, cancel := context.WithTimeout(ctx, c.opts.CallTimeout)
	defer cancel()
	var tools []Tool
	cursor := ""
	seen := map[string]bool{}
	names := map[string]Tool{}
	total, listed := 0, 0
	for page := 0; ; page++ {
		if page >= maxPages {
			return nil, ErrProtocol
		}
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.requestLocked(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		if total += len(raw); total > maxListFactor*c.opts.MaxMessageBytes {
			return nil, ErrTooLarge
		}
		page, next, err := decodeTools(raw)
		if err != nil {
			return nil, err
		}
		for _, t := range page {
			if listed++; listed > MaxTools {
				return nil, ErrTooManyTools
			}
			if first, ok := names[t.Name]; ok {
				// One name with two definitions: a rule reviewed for one could run the other.
				if first.Description != t.Description || !bytes.Equal(first.InputSchema, t.InputSchema) {
					return nil, ErrProtocol
				}
				continue // an exact repeat is listed once
			}
			names[t.Name] = t
			tools = append(tools, t)
		}
		if next == "" {
			return tools, nil
		}
		if seen[next] || next == cursor {
			return nil, ErrProtocol
		}
		seen[next] = true
		cursor = next
	}
}

// decodeTools reads one tools/list result. Keys are matched exactly, and the result is refused as a
// whole when any part of it is ambiguous (see strictJSON).
func decodeTools(raw json.RawMessage) ([]Tool, string, error) {
	if err := strictJSON(raw); err != nil {
		return nil, "", err
	}
	res, err := object(raw)
	if err != nil {
		return nil, "", err
	}
	var list []json.RawMessage
	var next string
	if field(res, "tools", &list) != nil || field(res, "nextCursor", &next) != nil {
		return nil, "", ErrProtocol
	}
	tools := make([]Tool, 0, len(list))
	for _, r := range list {
		obj, err := object(r)
		if err != nil {
			return nil, "", err
		}
		t := Tool{InputSchema: obj["inputSchema"]}
		if field(obj, "name", &t.Name) != nil || field(obj, "description", &t.Description) != nil || t.Name == "" {
			return nil, "", ErrProtocol
		}
		if len(t.InputSchema) > 0 && t.InputSchema[0] != '{' {
			return nil, "", ErrProtocol
		}
		tools = append(tools, t)
	}
	return tools, next, nil
}

// Call runs one tool and returns the server's result object (content and isError), as sent.
// The arguments must be a JSON object with no repeated key and no lone surrogate, so the server
// cannot read them differently from the person who approved them; nil means {}.
func (c *Client) Call(ctx context.Context, name string, arguments json.RawMessage) (json.RawMessage, error) {
	if name == "" {
		return nil, ErrProtocol
	}
	args := arguments
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	if strictJSON(args) != nil || args[0] != '{' {
		return nil, ErrProtocol
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, ErrClosed
	}
	if err := c.ensureLocked(ctx); err != nil {
		return nil, err
	}
	raw, err := c.requestLocked(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || raw[0] != '{' {
		return nil, ErrProtocol
	}
	return raw, nil
}

// Close ends the session: it stops a stdio server, and it ends an HTTP session with DELETE when the
// server gave one. Close is safe to call more than once.
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	c.t.close()
	return nil
}

func (c *Client) ensureLocked(ctx context.Context) error {
	if c.initialized {
		return nil
	}
	raw, err := c.requestLocked(ctx, "initialize", map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": "acpcode-gateway", "version": "dev"},
	})
	if err != nil {
		return err
	}
	var res struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(raw, &res); err != nil || !supportedVersions[res.ProtocolVersion] {
		return c.fail(ErrProtocol)
	}
	c.version = res.ProtocolVersion
	cctx, cancel := context.WithTimeout(ctx, c.opts.CallTimeout)
	defer cancel()
	body, _ := json.Marshal(map[string]string{"jsonrpc": "2.0", "method": "notifications/initialized"})
	if err := c.t.notify(cctx, body, c.version); err != nil {
		return c.mapErr(ctx, cctx, err)
	}
	c.initialized = true
	return nil
}

// requestLocked sends one request with the call timeout and waits for its reply.
func (c *Client) requestLocked(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.nextID++
	body, err := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: c.nextID, Method: method, Params: params})
	if err != nil {
		return nil, ErrProtocol
	}
	cctx, cancel := context.WithTimeout(ctx, c.opts.CallTimeout)
	defer cancel()
	reply, err := c.t.roundTrip(cctx, body, c.nextID, c.version)
	if err != nil {
		return nil, c.mapErr(ctx, cctx, err)
	}
	if reply.Error != nil {
		return nil, &Error{Kind: KindServer, Code: reply.Error.Code}
	}
	return reply.Result, nil
}

// mapErr turns a transport error into one of the fixed kinds. A dead transport closes the client.
func (c *Client) mapErr(ctx, cctx context.Context, err error) error {
	var e *Error
	if !errors.As(err, &e) {
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			e = ErrTimeout
		case ctx.Err() != nil:
			e = ErrCanceled
		case errors.Is(cctx.Err(), context.DeadlineExceeded):
			e = ErrTimeout
		default:
			e = ErrTransport
		}
	}
	return c.fail(e)
}

// fail records a fatal error: a dead stdio server cannot be used again.
func (c *Client) fail(err error) error {
	if c.t.dead() {
		c.closed = true
	}
	return err
}
