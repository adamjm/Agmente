package server

// Paired devices on the server (simplify-build-plan 2.2, K1): removing one closes its sockets,
// revokes its signing key and stops its pushes, and no order of events leaves it connected.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/devices"
	"acpcode/gateway/internal/push"
	"acpcode/gateway/internal/store"
)

const deviceTestToken = "device-test-token-abcdefgh"

func pairedDevice(id, token string) devices.Device {
	return devices.Device{ID: id, Identity: "owner", SHA256: HashToken(token), Scope: config.ScopeFull, Name: id, Created: "2026-12-27T00:00:00Z"}
}

func addPaired(t *testing.T, s *Server, d devices.Device) {
	t.Helper()
	if err := s.AddDevice(d, nil); err != nil {
		t.Fatalf("add device: %v", err)
	}
}

func expectClosed(t *testing.T, conn *websocket.Conn, code websocket.StatusCode) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err := conn.Read(ctx)
	if err == nil {
		t.Fatal("the socket still delivers messages")
	}
	if got := websocket.CloseStatus(err); got != code {
		t.Fatalf("close status = %d (%v), want %d", got, err, code)
	}
}

func mustDial(t *testing.T, ts *httptest.Server, token string) *websocket.Conn {
	t.Helper()
	conn, _, err := dialAs(t, ts, token)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	// The initialize reply shows the socket is registered before the test goes on.
	callOver(t, conn, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	return conn
}

func expectRefused(t *testing.T, ts *httptest.Server, token string) {
	t.Helper()
	if conn, resp, err := dialAs(t, ts, token); err == nil {
		_ = conn.CloseNow()
		t.Fatal("a token with no device opened a socket")
	} else if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("want 401, got %v (%v)", resp, err)
	}
}

func TestRemovingADeviceClosesItsSocketAndRevokesItsKey(t *testing.T) {
	s, _, _ := scopeTestServer(t)
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	addPaired(t, s, pairedDevice("tablet", deviceTestToken))
	ctx := context.Background()
	if err := s.store.EnrolDeviceKey(ctx, "tablet", []byte("spki-tablet"), "2026-12-27T00:00:00.000Z"); err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetPushToken(ctx, store.PushToken{Identity: "owner", Device: "tablet", Token: "ab12", Environment: "sandbox", Updated: "2026-12-27T00:00:00.000Z"}); err != nil {
		t.Fatal(err)
	}
	conn := mustDial(t, ts, deviceTestToken)

	removed, err := s.RemoveDevice("tablet")
	if err != nil || !removed {
		t.Fatalf("remove = %v, %v", removed, err)
	}
	expectClosed(t, conn, deviceClosedCode)
	expectRefused(t, ts, deviceTestToken)
	if _, err := s.store.ActiveDeviceKey(ctx, "tablet"); !errors.Is(err, store.ErrDeviceKeyRevoked) {
		t.Fatalf("the signing key was not revoked: %v", err)
	}
	tokens, err := s.store.AllPushTokens(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range tokens {
		if p.Device == "tablet" {
			t.Fatal("the removed device still has a push token")
		}
	}
}

// The device is refused even when its key cannot be revoked (the database is gone).
func TestRemovedDeviceIsRefusedWhenTheKeyCannotBeRevoked(t *testing.T) {
	s, _, _ := scopeTestServer(t)
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	addPaired(t, s, pairedDevice("tablet", deviceTestToken))
	conn := mustDial(t, ts, deviceTestToken)
	if err := s.store.Close(); err != nil {
		t.Fatal(err)
	}
	if removed, err := s.RemoveDevice("tablet"); !removed || err == nil {
		t.Fatalf("want removed with an error for the key, got %v %v", removed, err)
	}
	expectClosed(t, conn, deviceClosedCode)
	expectRefused(t, ts, deviceTestToken)
}

// A device removed by another process (the devices command) and then SIGHUP: sockets close and the
// key is revoked too.
func TestReloadRevokesTheKeysOfDevicesThatLeft(t *testing.T) {
	s, _, _ := scopeTestServer(t)
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	addPaired(t, s, pairedDevice("tablet", deviceTestToken))
	ctx := context.Background()
	if err := s.store.EnrolDeviceKey(ctx, "tablet", []byte("spki-tablet"), "2026-12-27T00:00:00.000Z"); err != nil {
		t.Fatal(err)
	}
	conn := mustDial(t, ts, deviceTestToken)
	if _, err := devices.Remove(s.cfg.StateDir, "tablet"); err != nil {
		t.Fatal(err)
	}
	if err := s.reloadDevices(); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, conn, deviceClosedCode)
	if _, err := s.store.ActiveDeviceKey(ctx, "tablet"); !errors.Is(err, store.ErrDeviceKeyRevoked) {
		t.Fatalf("the signing key was not revoked: %v", err)
	}
}

// The same id with a new token is another phone: the old socket closes, and the old phone's
// signing key does not carry over.
func TestReusedIDClosesTheOldSocketAndKey(t *testing.T) {
	s, _, _ := scopeTestServer(t)
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	ctx := context.Background()
	addPaired(t, s, pairedDevice("tablet", deviceTestToken))
	if err := s.store.EnrolDeviceKey(ctx, "tablet", []byte("spki-old"), "2026-12-27T00:00:00.000Z"); err != nil {
		t.Fatal(err)
	}
	conn := mustDial(t, ts, deviceTestToken)
	if _, err := devices.Remove(s.cfg.StateDir, "tablet"); err != nil {
		t.Fatal(err)
	}
	// Added back by the gateway (a new pairing) before any reload saw the removal.
	addPaired(t, s, pairedDevice("tablet", "another-device-token-123456"))
	expectClosed(t, conn, deviceClosedCode)
	expectRefused(t, ts, deviceTestToken)
	if _, err := s.store.ActiveDeviceKey(ctx, "tablet"); !errors.Is(err, store.ErrDeviceKeyRevoked) {
		t.Fatalf("the old phone's key still signs for the new device: %v", err)
	}
}

// A socket whose token is removed between the upgrade check and its registration must not survive.
func TestSocketAdmittedBeforeARemovalIsClosed(t *testing.T) {
	s, _, _ := scopeTestServer(t)
	addPaired(t, s, pairedDevice("tablet", deviceTestToken))
	entry := s.lookupToken("Bearer " + deviceTestToken)
	if entry == nil {
		t.Fatal("no entry")
	}
	stale := *entry
	if _, err := s.RemoveDevice("tablet"); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		s.handleConnection(ws, &stale, "test", true)
	}))
	t.Cleanup(ts.Close)
	conn, _, err := dialAs(t, ts, deviceTestToken)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	expectClosed(t, conn, deviceClosedCode)
}

// A push goes only to the phones on the device list: a token that stayed in the database after
// its device left gets nothing (simplify 2.2).
func TestPushTargetsOnlyListedDevices(t *testing.T) {
	s, _, _ := scopeTestServer(t)
	var mu sync.Mutex
	var sent []string
	apns := httptest.NewUnstartedServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, path.Base(r.URL.Path))
	}))
	apns.EnableHTTP2 = true
	apns.StartTLS()
	defer apns.Close()
	dir := t.TempDir()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyFile, caFile := filepath.Join(dir, "key"), filepath.Join(dir, "ca")
	for file, block := range map[string]*pem.Block{
		keyFile: {Type: "PRIVATE KEY", Bytes: der},
		caFile:  {Type: "CERTIFICATE", Bytes: apns.Certificate().Raw},
	} {
		if err := os.WriteFile(file, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	client, err := push.NewClient(push.Options{KeyFile: keyFile, KeyID: "ABCDE12345", TeamID: "ABCDE12345",
		Topic: "com.example.app", CAFile: caFile, SandboxURL: apns.URL, ProductionURL: apns.URL})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range [][2]string{{"phone", "aa"}, {"gone", "bb"}} {
		if err := s.store.SetPushToken(context.Background(), store.PushToken{Identity: "owner", Device: d[0], Token: d[1], Environment: "sandbox"}); err != nil {
			t.Fatal(err)
		}
	}
	s.deliverPush(context.Background(), &pushDelivery{client: client}, pushJob{event: push.TurnEnded, sessionID: "s1"})
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(sent, []string{"aa"}) {
		t.Fatalf("pushed to %v, want the listed phone only", sent)
	}
}

func TestAddDeviceRefusesWhatWouldStopTheNextStart(t *testing.T) {
	cases := map[string]devices.Device{
		"the config token's id":   pairedDevice("phone", deviceTestToken),
		"the config token's hash": pairedDevice("tablet", scopeTestToken),
		"an unknown scope":        {ID: "tablet", Identity: "owner", SHA256: HashToken(deviceTestToken), Scope: "admin"},
		"a bad id":                {ID: "bad id", Identity: "owner", SHA256: HashToken(deviceTestToken)},
		"a bad hash":              {ID: "tablet", Identity: "owner", SHA256: "zz"},
	}
	for name, d := range cases {
		t.Run(name, func(t *testing.T) {
			s, _, _ := scopeTestServer(t)
			if err := s.AddDevice(d, nil); err == nil {
				t.Fatal("added")
			}
			if _, err := os.Stat(devices.Path(s.cfg.StateDir)); !os.IsNotExist(err) {
				t.Fatalf("devices.json was written: %v", err)
			}
		})
	}
}

// An id that revoke-token refused would be refused again after pairing, so pairing under it says so
// at once instead of making a phone that never connects.
func TestAddDeviceRefusesARevokedID(t *testing.T) {
	s, _, _ := scopeTestServer(t)
	s.setRevoked([]string{"old-phone"})
	err := s.AddDevice(pairedDevice("old-phone", deviceTestToken), nil)
	if err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("want a refusal naming the revocation, got %v", err)
	}
	if _, err := os.Stat(devices.Path(s.cfg.StateDir)); !os.IsNotExist(err) {
		t.Fatalf("devices.json was written: %v", err)
	}
}
