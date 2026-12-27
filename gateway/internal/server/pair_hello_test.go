package server

// The commitment on /pair (simplify-build-plan 3). The first message the Mac sends on an accepted /pair
// socket is `hello` with the commitment; the nonce comes later, in `check`, and must be the one the
// commitment was made over. Real WebSockets, real messages.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"acpcode/gateway/internal/pairing"
)

var (
	hex64 = regexp.MustCompile(`^[0-9a-f]{64}$`)
	hex32 = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// readPairMessage reads one text message from a /pair socket and decodes it.
func readPairMessage(t *testing.T, ctx context.Context, ws *websocket.Conn) map[string]any {
	t.Helper()
	_, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("not JSON: %q", data)
	}
	return m
}

// TestPairSocketSendsACommitmentBeforeAnyKey: the first message is hello with a 64-hex commitment, sent
// before the phone has offered anything. After the offer, check reveals a 32-hex nonce and the gateway id,
// and the commitment is the one those two make.
func TestPairSocketSendsACommitmentBeforeAnyKey(t *testing.T) {
	s, _, _ := scopeTestServer(t)
	ctl := newCtlConn(&fakeCtl{})
	secret, err := s.pairOpen(ctl)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+pairPath,
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + secret}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()

	hello := readPairMessage(t, ctx, ws)
	commit, _ := hello["commit"].(string)
	if hello["type"] != "hello" || len(hello) != 2 || !hex64.MatchString(commit) {
		t.Fatalf("first message is not hello with a commitment: %v", hello)
	}
	offer, _ := json.Marshal(map[string]any{"type": "offer", "version": 1, "name": "Commit", "publicKey": phoneKeyPEM(t)})
	if err := ws.Write(ctx, websocket.MessageText, offer); err != nil {
		t.Fatal(err)
	}
	check := readPairMessage(t, ctx, ws)
	nonce, _ := check["nonce"].(string)
	gatewayID, _ := check["gatewayId"].(string)
	if check["type"] != "check" || !hex32.MatchString(nonce) || !hex32.MatchString(gatewayID) {
		t.Fatalf("check has the wrong shape: %v", check)
	}
	if got := pairing.Commit(gatewayID, nonce); got != commit {
		t.Fatalf("check's nonce and gateway id do not make the commitment: %s != %s", got, commit)
	}
	if err := s.pairAnswer(ctl, false); err != nil {
		t.Fatal(err)
	}
}

// TestPairSocketsGetFreshNonces: each accepted socket makes its own commitment, so two sockets for two
// windows never share one. The second window is opened after the first ends.
func TestPairSocketsGetFreshNonces(t *testing.T) {
	s, _, _ := scopeTestServer(t)
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	seen := map[string]bool{}
	for range 3 {
		ctl := newCtlConn(&fakeCtl{})
		secret, err := s.pairOpen(ctl)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+pairPath,
			&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + secret}}})
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		hello := readPairMessage(t, ctx, ws)
		commit, _ := hello["commit"].(string)
		if seen[commit] {
			t.Fatalf("two sockets made the same commitment: %s", commit)
		}
		seen[commit] = true
		ws.CloseNow()
		cancel()
		s.pairCtlGone(ctl)
	}
}

// TestSocketsOfOneWindowGetDifferentNonces: the nonce is made for each socket, not for each window. One whose
// offer is refused takes its nonce with it, so the next socket of the same window starts from a new one.
// Neither a nonce nor a commitment reaches the audit log.
func TestSocketsOfOneWindowGetDifferentNonces(t *testing.T) {
	s, logs, _ := scopeTestServer(t)
	ctl := newCtlConn(&fakeCtl{})
	secret, err := s.pairOpen(ctl)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dial := func() (*websocket.Conn, string) {
		t.Helper()
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+pairPath,
			&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + secret}}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ws.CloseNow() })
		commit, _ := readPairMessage(t, ctx, ws)["commit"].(string)
		return ws, commit
	}

	first, firstCommit := dial()
	if err := first.Write(ctx, websocket.MessageText, []byte(`{"type":"offer"}`)); err != nil {
		t.Fatal(err)
	}
	if refused := readPairMessage(t, ctx, first); refused["reason"] != "bad_offer" || refused["nonce"] != nil {
		t.Fatalf("a bad offer got %v", refused)
	}
	// Still open: the refused offer did not take the window.
	_, idleCommit := dial()
	second, secondCommit := dial()
	if firstCommit == idleCommit || firstCommit == secondCommit || idleCommit == secondCommit {
		t.Fatalf("sockets of one window share a commitment: %s %s %s", firstCommit, idleCommit, secondCommit)
	}
	offer, _ := json.Marshal(map[string]any{"type": "offer", "version": 1, "name": "Second", "publicKey": phoneKeyPEM(t)})
	if err := second.Write(ctx, websocket.MessageText, offer); err != nil {
		t.Fatal(err)
	}
	check := readPairMessage(t, ctx, second)
	nonce, _ := check["nonce"].(string)
	gatewayID, _ := check["gatewayId"].(string)
	if pairing.Commit(gatewayID, nonce) != secondCommit {
		t.Fatalf("check does not answer this socket's commitment: %v", check)
	}
	if err := s.pairAnswer(ctl, false); err != nil {
		t.Fatal(err)
	}
	if refused := readPairMessage(t, ctx, second); refused["reason"] != "declined" {
		t.Fatalf("after no, got %v", refused)
	}
	for _, private := range []string{nonce, firstCommit, idleCommit, secondCommit, secret} {
		if strings.Contains(logs.String(), private) {
			t.Fatalf("the audit log holds %s:\n%s", private, logs.String())
		}
	}
}
