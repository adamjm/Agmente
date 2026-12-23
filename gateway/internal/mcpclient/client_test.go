package mcpclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// answerFunc gives the result or the error object for one request. An empty errJSON means success.
type answerFunc func(method string, params json.RawMessage) (out, errJSON string)

const secretText = "SECRET-TEXT-7731"

func defaultAnswer(method string, params json.RawMessage) (string, string) {
	switch method {
	case "initialize":
		return `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"fake","version":"1"}}`, ""
	case "tools/list":
		return `{"tools":[{"name":"echo","description":"Echo","inputSchema":{"type":"object"}}]}`, ""
	case "tools/call":
		return `{"content":[{"type":"text","text":"pong"}],"isError":false}`, ""
	}
	return "", `{"code":-32601,"message":"no such method"}`
}

type request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func replyBody(id json.RawMessage, out, errJSON string) string {
	if errJSON != "" {
		return `{"jsonrpc":"2.0","id":` + string(id) + `,"error":` + errJSON + `}`
	}
	return `{"jsonrpc":"2.0","id":` + string(id) + `,"result":` + out + `}`
}

// httpFake serves one endpoint; a notification (no id) gets 202 and no body.
func httpFake(t *testing.T, answer answerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(req.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		out, errJSON := answer(req.Method, req.Params)
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "initialize" {
			w.Header().Set("Mcp-Session-Id", "sess-1")
		}
		_, _ = io.WriteString(w, replyBody(req.ID, out, errJSON))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// stdioFake runs a fake server in this process over pipes. It answers requests in order and
// ignores notifications. Kill closes both pipes, as a real process exit would.
func stdioFake(t *testing.T, answer answerFunc, launches *atomic.Int32, killed *atomic.Int32) Launcher {
	t.Helper()
	return func(ctx context.Context) (Stdio, error) {
		launches.Add(1)
		serverReads, clientWrites := io.Pipe()
		clientReads, serverWrites := io.Pipe()
		go func() {
			defer serverWrites.Close()
			sc := bufio.NewScanner(serverReads)
			sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
			for sc.Scan() {
				var req request
				if err := json.Unmarshal(sc.Bytes(), &req); err != nil || len(req.ID) == 0 {
					continue
				}
				out, errJSON := answer(req.Method, req.Params)
				if out == "" && errJSON == "" {
					continue // a server that never answers
				}
				if _, err := io.WriteString(serverWrites, replyBody(req.ID, out, errJSON)+"\n"); err != nil {
					return
				}
			}
		}()
		return Stdio{In: clientWrites, Out: clientReads, Kill: func() {
			killed.Add(1)
			_ = clientWrites.Close()
			_ = clientReads.Close()
		}}, nil
	}
}

func opts() Options { return Options{CallTimeout: 5 * time.Second} }

func TestClientListCallOverHTTP(t *testing.T) {
	var seenHeader atomic.Value
	var seenVersion atomic.Value
	var seenSession atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHeader.Store(r.Header.Get("X-Api-Key"))
		seenVersion.Store(r.Header.Get("MCP-Protocol-Version"))
		seenSession.Store(r.Header.Get("Mcp-Session-Id"))
		var req request
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		out, errJSON := defaultAnswer(req.Method, req.Params)
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "initialize" {
			w.Header().Set("Mcp-Session-Id", "sess-1")
		}
		_, _ = io.WriteString(w, replyBody(req.ID, out, errJSON))
	}))
	defer srv.Close()

	c := NewHTTP(srv.URL+"/mcp", []Header{{Name: "X-Api-Key", Value: secretText}}, opts())
	defer c.Close()
	tools, err := c.ListTools(context.Background())
	if err != nil || len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("tools = %+v, %v", tools, err)
	}
	res, err := c.Call(context.Background(), "echo", json.RawMessage(`{"text":"hi"}`))
	if err != nil || !strings.Contains(string(res), "pong") {
		t.Fatalf("call = %s, %v", res, err)
	}
	if seenHeader.Load() != secretText {
		t.Fatal("the configured header was not sent")
	}
	if seenVersion.Load() != "2025-11-25" || seenSession.Load() != "sess-1" {
		t.Fatalf("version %v, session %v on a later request", seenVersion.Load(), seenSession.Load())
	}
}

func TestClientListCallOverStdio(t *testing.T) {
	var launches, killed atomic.Int32
	c := NewStdio(stdioFake(t, defaultAnswer, &launches, &killed), opts())
	defer c.Close()
	tools, err := c.ListTools(context.Background())
	if err != nil || len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("tools = %+v, %v", tools, err)
	}
	res, err := c.Call(context.Background(), "echo", nil)
	if err != nil || !strings.Contains(string(res), "pong") {
		t.Fatalf("call = %s, %v", res, err)
	}
}

// The launcher is called on first use, once, and never by NewStdio.
func TestLauncherCalledOnceAndOnlyOnUse(t *testing.T) {
	var launches, killed atomic.Int32
	c := NewStdio(stdioFake(t, defaultAnswer, &launches, &killed), opts())
	if launches.Load() != 0 {
		t.Fatal("NewStdio started the server")
	}
	for i := 0; i < 3; i++ {
		if _, err := c.Call(context.Background(), "echo", nil); err != nil {
			t.Fatal(err)
		}
	}
	if launches.Load() != 1 {
		t.Fatalf("launches = %d, want 1", launches.Load())
	}
	_ = c.Close()
	if killed.Load() != 1 {
		t.Fatalf("kills = %d, want 1", killed.Load())
	}
}

func TestOversizeHTTPReplyFails(t *testing.T) {
	big := `{"tools":[{"name":"x","description":"` + strings.Repeat("a", 2<<20) + `"}]}`
	srv := httpFake(t, func(method string, _ json.RawMessage) (string, string) {
		if method == "tools/list" {
			return big, ""
		}
		return defaultAnswer(method, nil)
	})
	c := NewHTTP(srv.URL, nil, opts())
	defer c.Close()
	if _, err := c.ListTools(context.Background()); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

func TestOversizeStdioLineFailsAndKills(t *testing.T) {
	var launches, killed atomic.Int32
	answer := func(method string, p json.RawMessage) (string, string) {
		if method == "tools/call" {
			return `"` + strings.Repeat("a", 2<<20) + `"`, ""
		}
		return defaultAnswer(method, p)
	}
	c := NewStdio(stdioFake(t, answer, &launches, &killed), opts())
	defer c.Close()
	if _, err := c.Call(context.Background(), "echo", nil); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
	if killed.Load() != 1 {
		t.Fatalf("the oversize server was not killed (kills = %d)", killed.Load())
	}
}

func TestHungHTTPServerTimesOut(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "tools/list" {
			select {
			case <-r.Context().Done():
			case <-release:
			}
			return
		}
		out, errJSON := defaultAnswer(req.Method, req.Params)
		_, _ = io.WriteString(w, replyBody(req.ID, out, errJSON))
	}))
	defer srv.Close()
	defer close(release)
	c := NewHTTP(srv.URL, nil, Options{CallTimeout: 200 * time.Millisecond})
	defer c.Close()
	start := time.Now()
	_, err := c.ListTools(context.Background())
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("the timeout took %v", time.Since(start))
	}
}

func TestHungStdioServerTimesOutKillsAndStaysClosed(t *testing.T) {
	var launches, killed atomic.Int32
	answer := func(method string, p json.RawMessage) (string, string) {
		if method == "tools/list" {
			return "", "" // never answers
		}
		return defaultAnswer(method, p)
	}
	c := NewStdio(stdioFake(t, answer, &launches, &killed), Options{CallTimeout: 200 * time.Millisecond})
	defer c.Close()
	if _, err := c.ListTools(context.Background()); !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
	if killed.Load() != 1 {
		t.Fatalf("kills = %d, want 1", killed.Load())
	}
	if _, err := c.Call(context.Background(), "echo", nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("after a timeout the client is %v, want ErrClosed", err)
	}
}

func TestCallerCancelIsNotATimeout(t *testing.T) {
	srv := httpFake(t, func(method string, p json.RawMessage) (string, string) {
		if method == "tools/list" {
			time.Sleep(300 * time.Millisecond)
		}
		return defaultAnswer(method, p)
	})
	c := NewHTTP(srv.URL, nil, opts())
	defer c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	_, err := c.ListTools(ctx)
	if !errors.Is(err, ErrCanceled) {
		t.Fatalf("err = %v, want ErrCanceled", err)
	}
}

// A server error is reported with its code; its text, which may hold anything, is never kept.
func TestServerErrorKeepsCodeNotText(t *testing.T) {
	srv := httpFake(t, func(method string, p json.RawMessage) (string, string) {
		if method == "tools/call" {
			return "", `{"code":-32000,"message":"` + secretText + `"}`
		}
		return defaultAnswer(method, p)
	})
	c := NewHTTP(srv.URL, nil, opts())
	defer c.Close()
	_, err := c.Call(context.Background(), "echo", nil)
	if !errors.Is(err, ErrServer) {
		t.Fatalf("err = %v, want ErrServer", err)
	}
	var e *Error
	if !errors.As(err, &e) || e.Code != -32000 {
		t.Fatalf("code not kept: %#v", err)
	}
	if strings.Contains(err.Error(), secretText) {
		t.Fatalf("the server text reached the error: %v", err)
	}
}

func TestTooManyToolsIsRefused(t *testing.T) {
	build := func(n int) string {
		var b strings.Builder
		b.WriteString(`{"tools":[`)
		for i := 0; i < n; i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(`{"name":"t` + strings.Repeat("x", i%3) + `","inputSchema":{"type":"object"}}`)
		}
		b.WriteString(`]}`)
		return b.String()
	}
	for _, tc := range []struct {
		n       int
		wantErr bool
	}{{MaxTools, false}, {MaxTools + 1, true}} {
		body := build(tc.n)
		srv := httpFake(t, func(method string, p json.RawMessage) (string, string) {
			if method == "tools/list" {
				return body, ""
			}
			return defaultAnswer(method, p)
		})
		c := NewHTTP(srv.URL, nil, opts())
		_, err := c.ListTools(context.Background())
		c.Close()
		if tc.wantErr && !errors.Is(err, ErrTooManyTools) {
			t.Fatalf("%d tools: err = %v, want ErrTooManyTools", tc.n, err)
		}
		if !tc.wantErr && err != nil {
			t.Fatalf("%d tools: %v", tc.n, err)
		}
	}
}

func TestToolsPagedByCursor(t *testing.T) {
	var cursors []string
	var mu sync.Mutex
	srv := httpFake(t, func(method string, p json.RawMessage) (string, string) {
		if method != "tools/list" {
			return defaultAnswer(method, p)
		}
		var got struct {
			Cursor string `json:"cursor"`
		}
		_ = json.Unmarshal(p, &got)
		mu.Lock()
		cursors = append(cursors, got.Cursor)
		mu.Unlock()
		if got.Cursor == "" {
			return `{"tools":[{"name":"a"}],"nextCursor":"p2"}`, ""
		}
		return `{"tools":[{"name":"b"}]}`, ""
	})
	c := NewHTTP(srv.URL, nil, opts())
	defer c.Close()
	tools, err := c.ListTools(context.Background())
	if err != nil || len(tools) != 2 || tools[1].Name != "b" {
		t.Fatalf("tools = %+v, %v", tools, err)
	}
	if len(cursors) != 2 || cursors[1] != "p2" {
		t.Fatalf("cursors = %v", cursors)
	}
}

// A cursor that repeats is a protocol error, so a server cannot loop the client forever.
func TestRepeatedCursorIsProtocolError(t *testing.T) {
	srv := httpFake(t, func(method string, p json.RawMessage) (string, string) {
		if method == "tools/list" {
			return `{"tools":[{"name":"a"}],"nextCursor":"same"}`, ""
		}
		return defaultAnswer(method, p)
	})
	c := NewHTTP(srv.URL, nil, opts())
	defer c.Close()
	if _, err := c.ListTools(context.Background()); !errors.Is(err, ErrProtocol) {
		t.Fatalf("err = %v, want ErrProtocol", err)
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	var hits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	c := NewHTTP(srv.URL, nil, opts())
	defer c.Close()
	if _, err := c.ListTools(context.Background()); err == nil {
		t.Fatal("a redirect was accepted")
	}
	if hits.Load() != 0 {
		t.Fatal("the redirect target was contacted")
	}
}

func TestProtocolVersionMustBeKnown(t *testing.T) {
	srv := httpFake(t, func(method string, p json.RawMessage) (string, string) {
		if method == "initialize" {
			return `{"protocolVersion":"1999-01-01","capabilities":{}}`, ""
		}
		return defaultAnswer(method, p)
	})
	c := NewHTTP(srv.URL, nil, opts())
	defer c.Close()
	if err := c.Initialize(context.Background()); !errors.Is(err, ErrProtocol) {
		t.Fatalf("err = %v, want ErrProtocol", err)
	}
}

// An SSE reply: a notification comes first, then the response with the matching id.
func TestSSEReplyIsRead(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req request
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		out, errJSON := defaultAnswer(req.Method, req.Params)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\n")
		_, _ = io.WriteString(w, "data: "+replyBody(req.ID, out, errJSON)+"\n\n")
	}))
	defer srv.Close()
	c := NewHTTP(srv.URL, nil, opts())
	defer c.Close()
	tools, err := c.ListTools(context.Background())
	if err != nil || len(tools) != 1 {
		t.Fatalf("tools = %+v, %v", tools, err)
	}
}

func TestCloseSendsSessionDelete(t *testing.T) {
	var deletes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deletes.Add(1)
			w.WriteHeader(http.StatusOK)
			return
		}
		var req request
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		out, errJSON := defaultAnswer(req.Method, req.Params)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", "sess-9")
		_, _ = io.WriteString(w, replyBody(req.ID, out, errJSON))
	}))
	defer srv.Close()
	c := NewHTTP(srv.URL, nil, opts())
	if err := c.Initialize(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	if deletes.Load() != 1 {
		t.Fatalf("session deletes = %d, want 1", deletes.Load())
	}
}

func TestCallsAfterCloseAreRefused(t *testing.T) {
	srv := httpFake(t, defaultAnswer)
	c := NewHTTP(srv.URL, nil, opts())
	_ = c.Close()
	if _, err := c.ListTools(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("err = %v, want ErrClosed", err)
	}
}

func TestBadEndpointIsRefused(t *testing.T) {
	for _, raw := range []string{"http://mcp.example.test/mcp", "ftp://x/y", "::bad"} {
		c := NewHTTP(raw, nil, opts())
		if _, err := c.ListTools(context.Background()); !errors.Is(err, ErrTransport) {
			t.Errorf("%s: err = %v, want ErrTransport", raw, err)
		}
		_ = c.Close()
	}
}

// A server request over stdio gets "method not found" back, so the server is not left waiting.
func TestStdioServerRequestGetsMethodNotFound(t *testing.T) {
	serverReads, clientWrites := io.Pipe()
	clientReads, serverWrites := io.Pipe()
	replies := make(chan string, 4)
	go func() {
		_, _ = io.WriteString(serverWrites, `{"jsonrpc":"2.0","id":"s1","method":"sampling/createMessage"}`+"\n")
		sc := bufio.NewScanner(serverReads)
		for sc.Scan() {
			var msg struct {
				ID    json.RawMessage `json:"id"`
				Error *struct {
					Code int `json:"code"`
				} `json:"error"`
			}
			if json.Unmarshal(sc.Bytes(), &msg) == nil && string(msg.ID) == `"s1"` && msg.Error != nil && msg.Error.Code == -32601 {
				replies <- "method not found"
			}
			var req request
			if json.Unmarshal(sc.Bytes(), &req) == nil && req.Method != "" && len(req.ID) > 0 {
				// The client's own request: answer it so the call can finish.
				out, errJSON := defaultAnswer(req.Method, req.Params)
				_, _ = io.WriteString(serverWrites, replyBody(req.ID, out, errJSON)+"\n")
			}
		}
	}()
	launch := func(ctx context.Context) (Stdio, error) {
		return Stdio{In: clientWrites, Out: clientReads, Kill: func() { _ = clientWrites.Close(); _ = clientReads.Close() }}, nil
	}
	c := NewStdio(launch, opts())
	defer c.Close()
	if _, err := c.ListTools(context.Background()); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	select {
	case <-replies:
	case <-time.After(3 * time.Second):
		t.Fatal("the client never answered the server's request")
	}
}
