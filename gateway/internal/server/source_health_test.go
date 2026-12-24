package server

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/store"
)

// fakeHealthConn records the calls a health check makes and answers with the errors it was given.
type fakeHealthConn struct {
	mu      sync.Mutex
	calls   []string
	initErr error
	listErr error
	tools   []mcpclient.Tool
}

func (c *fakeHealthConn) Initialize(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, "initialize")
	return c.initErr
}

func (c *fakeHealthConn) ListTools(context.Context) ([]mcpclient.Tool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, "tools/list")
	return c.tools, c.listErr
}

func (c *fakeHealthConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, "close")
	return nil
}

func (c *fakeHealthConn) got() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.calls...)
}

// newTestHealth makes a checker over a fresh store with one server. The dial function returns conn.
func newTestHealth(t *testing.T, conn *fakeHealthConn, dialErr error) (*healthChecker, *store.Store, mcpservers.Full) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := mcpservers.Full{Entry: mcpservers.Entry{ID: "0123456789abcdef0123456789abcdef", Name: "mail", Transport: "http", URL: "http://127.0.0.1:1/mcp"}}
	h := newHealthChecker(st, func() ([]mcpservers.Full, error) { return []mcpservers.Full{f}, nil },
		func(context.Context, mcpservers.Full) (healthConn, error) {
			if dialErr != nil {
				return nil, dialErr
			}
			return conn, nil
		})
	return h, st, f
}

// TestHealthCodes: each failure gives a fixed word; success gives none. The error text never appears.
func TestHealthCodes(t *testing.T) {
	cases := []struct {
		name     string
		dialErr  error
		initErr  error
		listErr  error
		reach    bool
		wantCode string
	}{
		{name: "answers", reach: true},
		{name: "cannot start", dialErr: errors.New("secret text"), wantCode: "start_failed"},
		{name: "initialize times out", initErr: mcpclient.ErrTimeout, wantCode: "timeout"},
		{name: "transport down", initErr: mcpclient.ErrTransport, wantCode: "unreachable"},
		{name: "bad reply", initErr: mcpclient.ErrProtocol, wantCode: "bad_reply"},
		{name: "tools/list refused", listErr: mcpclient.ErrServer, wantCode: "bad_reply"},
		{name: "tools/list times out", listErr: mcpclient.ErrTimeout, wantCode: "timeout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := &fakeHealthConn{initErr: tc.initErr, listErr: tc.listErr}
			h, _, f := newTestHealth(t, conn, tc.dialErr)
			reach, code := h.checkOne(context.Background(), f)
			if reach != tc.reach || code != tc.wantCode {
				t.Fatalf("got (%v, %q), want (%v, %q)", reach, code, tc.reach, tc.wantCode)
			}
		})
	}
}

// TestHealthOnlyInitializesAndLists: the check has no way to call a tool. Its calls are initialize,
// tools/list and close, in that order.
func TestHealthOnlyInitializesAndLists(t *testing.T) {
	conn := &fakeHealthConn{tools: []mcpclient.Tool{{Name: "read_mail"}}}
	h, _, f := newTestHealth(t, conn, nil)
	if reach, _ := h.checkOne(context.Background(), f); !reach {
		t.Fatal("expected reachable")
	}
	want := []string{"initialize", "tools/list", "close"}
	got := conn.got()
	if len(got) != len(want) {
		t.Fatalf("calls %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("calls %v, want %v", got, want)
		}
	}
}

// TestHealthRecordsSinceOnChange: since moves only when the state changes, not on every check.
func TestHealthRecordsSinceOnChange(t *testing.T) {
	conn := &fakeHealthConn{}
	h, st, f := newTestHealth(t, conn, nil)
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return now }
	ctx := context.Background()
	h.runDue(ctx)
	state, since, err := st.SourceState(ctx, f.Entry.ID)
	if err != nil || state != "ok" || since == "" {
		t.Fatalf("first check: %q %q %v", state, since, err)
	}
	now = now.Add(time.Hour)
	h.runDue(ctx) // still reachable, so the state did not change
	_, since2, _ := st.SourceState(ctx, f.Entry.ID)
	if since2 != since {
		t.Fatalf("since moved with no change: %q -> %q", since, since2)
	}
	now = now.Add(time.Hour)
	conn.initErr = mcpclient.ErrTransport
	h.runDue(ctx)
	state, since3, _ := st.SourceState(ctx, f.Entry.ID)
	if state != "offline" || since3 == since {
		t.Fatalf("after a failure: state %q since %q (was %q)", state, since3, since)
	}
}

// TestHealthPeriodic: the loop checks at start and then again at each interval.
func TestHealthPeriodic(t *testing.T) {
	conn := &fakeHealthConn{}
	h, _, _ := newTestHealth(t, conn, nil)
	h.every = 10 * time.Millisecond
	h.start()
	defer h.stop()
	waitFor(t, func() bool { return countInit(conn) >= 3 }, "three periodic checks")
}

// TestHealthWakeChecksNewServer: a server added after start is checked when the loop is woken, and
// the other server, checked recently, is not checked again.
func TestHealthWakeChecksNewServer(t *testing.T) {
	var mu sync.Mutex
	list := []mcpservers.Full{{Entry: mcpservers.Entry{ID: "11111111111111111111111111111111", Transport: "http", URL: "http://127.0.0.1:1/mcp"}}}
	dialed := map[string]int{}
	st, err := store.Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := newHealthChecker(st,
		func() ([]mcpservers.Full, error) {
			mu.Lock()
			defer mu.Unlock()
			return append([]mcpservers.Full(nil), list...), nil
		},
		func(_ context.Context, f mcpservers.Full) (healthConn, error) {
			mu.Lock()
			dialed[f.Entry.ID]++
			mu.Unlock()
			return &fakeHealthConn{}, nil
		})
	h.start()
	defer h.stop()
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return dialed["11111111111111111111111111111111"] == 1 }, "the first check")
	mu.Lock()
	list = append(list, mcpservers.Full{Entry: mcpservers.Entry{ID: "22222222222222222222222222222222", Transport: "http", URL: "http://127.0.0.1:1/mcp"}})
	mu.Unlock()
	h.wake()
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return dialed["22222222222222222222222222222222"] == 1 }, "a check of the new server")
	mu.Lock()
	defer mu.Unlock()
	if dialed["11111111111111111111111111111111"] != 1 {
		t.Fatalf("a recently checked server was checked again: %d", dialed["11111111111111111111111111111111"])
	}
}

func countInit(c *fakeHealthConn) int {
	n := 0
	for _, call := range c.got() {
		if call == "initialize" {
			n++
		}
	}
	return n
}

func waitFor(t *testing.T, ok func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
