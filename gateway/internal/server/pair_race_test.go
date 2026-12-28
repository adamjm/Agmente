package server

// Everything that can end a pairing, at the same moment as the yes, over the real control socket and
// real WebSockets: the phone dropping, the command dying, a second `pair`, the window's end, SIGHUP
// and another device being removed. After every round: one device or none, never a device without its
// key or a key without its device, a token only for a stored device, and one result for a command
// that stayed. Run with -race.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	mathrand "math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"acpcode/gateway/internal/control"
	"acpcode/gateway/internal/devices"
)

func phoneKeyPEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

func TestPairingRacesLeaveOneDeviceOrNone(t *testing.T) {
	s, _, _ := scopeTestServer(t)
	if err := os.Chmod(s.cfg.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	s.openControl()
	if s.ctlLn == nil {
		t.Fatal("no control socket")
	}
	t.Cleanup(s.closeControl)
	go s.serveControl(s.ctlLn)
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	ctx := context.Background()
	rounds := 150
	if testing.Short() {
		rounds = 30
	}
	pairedRounds := 0
	for round := range rounds {
		before, err := devices.Read(s.cfg.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := control.Dial(s.cfg.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		lines := control.NewScanner(conn)
		read := func() map[string]any {
			if !lines.Scan() {
				return nil
			}
			var m map[string]any
			_ = json.Unmarshal(lines.Bytes(), &m)
			return m
		}
		_, _ = conn.Write([]byte(`{"op":"open"}` + "\n"))
		opened := read()
		secret, _ := opened["secret"].(string)
		if secret == "" {
			t.Fatalf("round %d: no secret: %v", round, opened)
		}

		dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		ws, _, err := websocket.Dial(dctx, "ws"+strings.TrimPrefix(ts.URL, "http")+pairPath,
			&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + secret}}})
		if err != nil {
			t.Fatalf("round %d: dial: %v", round, err)
		}
		offer, _ := json.Marshal(map[string]any{"type": "offer", "version": 1, "name": "Racer", "publicKey": phoneKeyPEM(t)})
		if err := ws.Write(dctx, websocket.MessageText, offer); err != nil {
			t.Fatal(err)
		}
		// What the phone receives, to the end of its socket.
		got := make(chan map[string]any, 8)
		phoneDone := make(chan struct{})
		go func() {
			defer close(phoneDone)
			for {
				_, data, err := ws.Read(context.Background())
				if err != nil {
					return
				}
				var m map[string]any
				_ = json.Unmarshal(data, &m)
				got <- m
			}
		}()
		if ev := read(); ev["event"] != "offer" {
			t.Fatalf("round %d: want an offer, got %v", round, ev)
		}

		// The answer, and one or two things that happen with it.
		var wg sync.WaitGroup
		later := func(f func()) {
			wg.Add(1)
			delay := time.Duration(mathrand.IntN(4000)) * time.Microsecond
			go func() {
				defer wg.Done()
				time.Sleep(delay)
				f()
			}()
		}
		yes := mathrand.IntN(5) > 0
		later(func() {
			b, _ := json.Marshal(map[string]any{"op": "answer", "yes": yes})
			_, _ = conn.Write(append(b, '\n'))
		})
		commandLeft := false
		var second []func()
		var secondMu sync.Mutex
		for range 1 + mathrand.IntN(2) {
			switch mathrand.IntN(7) {
			case 0:
				later(func() { _ = ws.CloseNow() })
			case 1:
				commandLeft = true
				later(func() { _ = conn.Close() })
			case 2:
				later(func() {
					other := newCtlConn(&fakeCtl{})
					if _, err := s.pairOpen(other); err == nil {
						secondMu.Lock()
						second = append(second, func() { s.pairCtlGone(other) })
						secondMu.Unlock()
					}
				})
			case 3:
				later(func() {
					s.pair.mu.Lock()
					pw := s.pair.cur
					s.pair.mu.Unlock()
					if pw != nil {
						s.pairTimeout(pw)
					}
				})
			case 4:
				later(func() { _ = s.reloadDevices() })
			case 5:
				later(func() {
					if len(before) > 0 {
						_, _ = s.RemoveDevice(before[0].ID)
					}
				})
			}
		}

		results := []map[string]any{}
		if !commandLeft {
			// A command that stays hears exactly one result.
			_ = conn.SetReadDeadline(time.Now().Add(8 * time.Second))
			for {
				ev := read()
				if ev == nil {
					t.Fatalf("round %d: the command heard no result (yes=%t): %v", round, yes, lines.Err())
				}
				if ev["event"] == "result" {
					results = append(results, ev)
					break
				}
			}
			_ = conn.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
			for ev := read(); ev != nil; ev = read() {
				if ev["event"] == "result" {
					results = append(results, ev)
				}
			}
			_ = conn.Close()
		}
		wg.Wait()
		for _, leave := range second {
			leave()
		}
		select {
		case <-phoneDone:
		case <-time.After(10 * time.Second):
			t.Fatalf("round %d: the phone's socket stayed open", round)
		}
		cancel()
		_ = ws.CloseNow()
		// The gateway's side of the socket is done too.
		for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(time.Millisecond) {
			s.pair.mu.Lock()
			open := s.pair.socks
			s.pair.mu.Unlock()
			if open == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("round %d: a /pair socket is still served", round)
			}
		}

		var token, device string
		for len(got) > 0 {
			if m := <-got; m["type"] == "paired" {
				token, _ = m["token"].(string)
				device, _ = m["device"].(string)
			}
		}
		after, err := devices.Read(s.cfg.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		had := map[string]bool{}
		for _, d := range before {
			had[d.ID] = true
		}
		added := 0
		for _, d := range after {
			if !had[d.ID] {
				added++
			}
			if _, err := s.store.ActiveDeviceKey(ctx, d.ID); err != nil {
				t.Fatalf("round %d: device %s has no key: %v", round, d.ID, err)
			}
			if !s.deviceListed(d.Identity, d.ID) {
				t.Fatalf("round %d: device %s is stored but cannot connect", round, d.ID)
			}
		}
		if added > 1 || (added == 1 && !yes) {
			t.Fatalf("round %d: %d devices added, yes=%t", round, added, yes)
		}
		if token != "" {
			pairedRounds++
			if entry := s.lookupToken("Bearer " + token); entry == nil || entry.ID != device {
				t.Fatalf("round %d: the phone got a token for %s that does not connect", round, device)
			}
		}
		for _, r := range results {
			if (r["outcome"] == outcomePaired) != (added == 1) {
				t.Fatalf("round %d: the command was told %v and %d devices were added", round, r, added)
			}
		}
		if len(results) > 1 {
			t.Fatalf("round %d: %d results: %v", round, len(results), results)
		}
		keys, err := s.store.DeviceKeys(ctx)
		if err != nil {
			t.Fatal(err)
		}
		active := 0
		for _, k := range keys {
			if k.Revoked == "" {
				active++
			}
		}
		if active != len(after) {
			t.Fatalf("round %d: %d active keys for %d devices", round, active, len(after))
		}
	}
	t.Logf("%d of %d rounds paired a phone", pairedRounds, rounds)
}

// The person's own command is not made to wait for a phone that does not finish closing its socket.
func TestASilentPhoneDoesNotDelayTheCommand(t *testing.T) {
	s, _, _ := scopeTestServer(t)
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	fc := &fakeCtl{}
	ctl := newCtlConn(fc)
	secret, err := s.pairOpen(ctl)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+pairPath,
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + secret}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if _, _, err := ws.Read(ctx); err != nil { // hello; the commitment comes before the offer
		t.Fatal(err)
	}
	offer, _ := json.Marshal(map[string]any{"type": "offer", "version": 1, "name": "Mute", "publicKey": phoneKeyPEM(t)})
	if err := ws.Write(ctx, websocket.MessageText, offer); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.Read(ctx); err != nil { // check; after this the phone reads nothing more
		t.Fatal(err)
	}
	waitText(t, fc, `"event":"offer"`)
	start := time.Now()
	if err := s.pairAnswer(ctl, false); err != nil {
		t.Fatal(err)
	}
	waitText(t, fc, `"outcome":"declined"`)
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("the command waited %v for the phone", took)
	}
}

func waitText(t *testing.T, fc *fakeCtl, want string) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if strings.Contains(fc.text(), want) {
			return
		}
	}
	t.Fatalf("no %s in %q", want, fc.text())
}
