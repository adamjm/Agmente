package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/store"
)

type simRandom struct{ state uint64 }

func (r *simRandom) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(r.next() >> 32)
	}
	return len(p), nil
}

func (r *simRandom) next() uint64 {
	r.state = r.state*6364136223846793005 + 1442695040888963407
	return r.state
}

type simWorld struct {
	t       *testing.T
	s       *Server
	db      *store.Store
	runner  *simRunner
	project store.Project
	audit   *syncBuffer
	phones  []*simPhone
}

func newSimWorld(t *testing.T, seed uint64) *simWorld {
	t.Helper()
	dir, err := os.MkdirTemp("", "acpcode-sim-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "root")
	projectPath := filepath.Join(root, "project")
	if err := os.MkdirAll(projectPath, 0o755); err != nil {
		t.Fatal(err)
	}
	raw := fmt.Sprintf(`{
		"listen": {"host": "127.0.0.1", "port": 0},
		"tokens": [{"id": "phone", "identity": "owner", "sha256": %q}],
		"runners": {"bob": {"command": ["/bin/false"]}},
		"defaultRunner": "bob",
		"projects": {"roots": [%q]},
		"stateDir": %q,
		"limits": {"maxAgentsTotal": 4, "maxAgentsPerIdentity": 4, "idleSeconds": 2, "approvalTimeoutSeconds": 1, "stallSeconds": 1},
		"runner": {"kind": "host", "allowHost": true}
	}`, fmt.Sprintf("%064d", 1), root, filepath.Join(dir, "state"))
	v, err := jsonv.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Validate(v)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := t.Context()
	project := store.Project{ID: "p1", Name: "p", Path: projectPath, Created: time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), Runner: "bob"}
	if err := db.CreateProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordSession(ctx, "s1", project.ID); err != nil {
		t.Fatal(err)
	}
	buf := &syncBuffer{}
	s := New(cfg, audit.New(buf), db)
	runner := newSimRunner()
	s.runner = runner
	s.rand = &simRandom{state: seed}
	t.Cleanup(s.Shutdown)
	return &simWorld{t: t, s: s, db: db, runner: runner, project: project, audit: buf}
}

type simEnsureResult struct {
	proc *agentProcess
	rerr *rpcError
}

func (w *simWorld) startAgent(t *testing.T) *agentProcess {
	t.Helper()
	a := w.s.agent(w.project.ID)
	result := make(chan simEnsureResult, 1)
	ctx := t.Context()
	go func() {
		proc, rerr := a.ensure(ctx)
		result <- simEnsureResult{proc: proc, rerr: rerr}
	}()
	agent := <-w.runner.ready
	line := <-agent.inbox
	req, err := jsonv.Parse(line)
	if err != nil {
		t.Fatal(err)
	}
	response := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"agentCapabilities":{}}}`, req.Get("id").Marshal()) + "\n"
	agent.outbox <- []byte(response)
	res := <-result
	if res.rerr != nil {
		t.Fatalf("ensure failed: %+v", res.rerr)
	}
	synctest.Wait()
	return res.proc
}

func TestSimAgentLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSimWorld(t, 1)
		proc := w.startAgent(t)
		a := w.s.agent(w.project.ID)
		a.mu.Lock()
		state := a.state
		a.mu.Unlock()
		if state != agentRunning {
			t.Fatalf("state after initialize = %v; want agentRunning", state)
		}
		a.stop(proc)
		synctest.Wait()
		a.mu.Lock()
		state = a.state
		a.mu.Unlock()
		if state != agentStopped {
			t.Fatalf("state after stop = %v; want agentStopped", state)
		}
	})
}

type simPhone struct {
	id     int
	conn   *simConn
	client *client
	done   chan struct{}
}

func (w *simWorld) connectPhone(t *testing.T) *simPhone {
	t.Helper()
	conn := newSimConn()
	done := make(chan struct{})
	entry := w.s.cfg.Tokens[0]
	go func() {
		w.s.handleConnection(conn, &entry, "sim", true)
		close(done)
	}()
	for {
		w.s.mu.Lock()
		var found *client
		for c := range w.s.clients {
			if c.ws == conn {
				found = c
				break
			}
		}
		w.s.mu.Unlock()
		if found != nil {
			synctest.Wait()
			p := &simPhone{id: len(w.phones), conn: conn, client: found, done: done}
			w.phones = append(w.phones, p)
			return p
		}
		synctest.Wait()
	}
}

func (p *simPhone) send(t *testing.T, msg string) {
	t.Helper()
	p.conn.inbound <- simFrame{typ: websocket.MessageText, data: []byte(msg)}
	synctest.Wait()
}

func (p *simPhone) disconnect(t *testing.T) {
	t.Helper()
	_ = p.conn.CloseNow()
	<-p.done
	synctest.Wait()
}

func hasSimEvent(frames []simFrame, seq int) bool {
	for _, f := range frames {
		if strings.Contains(string(f.data), `"method":"_acpcode/event"`) && strings.Contains(string(f.data), fmt.Sprintf(`"seq":%d`, seq)) {
			return true
		}
	}
	return false
}

func TestSimSubscribeReplayAfterReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSimWorld(t, 2)
		w.startAgent(t)
		phone := w.connectPhone(t)
		phone.send(t, `{"jsonrpc":"2.0","id":1,"method":"_acpcode/sessions/subscribe","params":{"sessionId":"s1","afterSeq":0}}`)
		agent := w.runner.agent(w.project.ID)
		agent.outbox <- []byte(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","content":"hello"}}}}` + "\n")
		synctest.Wait()
		if !hasSimEvent(phone.conn.sentFrames(), 1) {
			t.Fatal("subscribed phone did not receive seq 1")
		}
		w.check(t)
		phone.disconnect(t)
		reconnected := w.connectPhone(t)
		reconnected.send(t, `{"jsonrpc":"2.0","id":2,"method":"_acpcode/sessions/subscribe","params":{"sessionId":"s1","afterSeq":0}}`)
		if !hasSimEvent(reconnected.conn.sentFrames(), 1) {
			t.Fatal("reconnected phone did not replay seq 1")
		}
		w.check(t)
	})
}
