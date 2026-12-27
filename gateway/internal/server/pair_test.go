package server

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/devices"
	"acpcode/gateway/internal/pairing"
	"acpcode/gateway/internal/store"
)

// fakeCtl is the command's end of the control socket: it records what the gateway writes to it.
type fakeCtl struct {
	net.Conn // nil: only Write and SetWriteDeadline are used
	mu       sync.Mutex
	written  bytes.Buffer
}

func (f *fakeCtl) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.written.Write(p)
}

func (f *fakeCtl) SetWriteDeadline(time.Time) error { return nil }

func (f *fakeCtl) text() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.written.String()
}

func pairTestServer(t *testing.T) (*Server, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	return &Server{cfg: &config.Config{StateDir: t.TempDir()}, audit: audit.New(&buf)}, &buf
}

// TestPairWindowEndsAfterFiveMinutes runs the window on a fake clock: the secret opens it until the
// five minutes are up, then the command is told it expired and the secret is refused.
func TestPairWindowEndsAfterFiveMinutes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := pairTestServer(t)
		fc := &fakeCtl{}
		secret, err := s.pairOpen(newCtlConn(fc))
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(pairing.WindowLength - time.Second)
		synctest.Wait()
		if _, err := s.pairAccept(secret); err != nil {
			t.Fatalf("the secret was refused a second before the end: %v", err)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if _, err := s.pairAccept(secret); !errors.Is(err, pairing.ErrNoWindow) {
			t.Fatalf("the secret was accepted after five minutes: %v", err)
		}
		if !strings.Contains(fc.text(), `"outcome":"expired"`) {
			t.Fatalf("the command was not told it expired: %q", fc.text())
		}
	})
}

// TestHeldOfferIsDecidedByTheTimeout: an offer that holds the window when it ends is decided as expired,
// so its own socket refuses it and reports the result. The command is not told twice.
func TestHeldOfferIsDecidedByTheTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := pairTestServer(t)
		fc := &fakeCtl{}
		if _, err := s.pairOpen(newCtlConn(fc)); err != nil {
			t.Fatal(err)
		}
		s.pair.mu.Lock()
		pw := s.pair.cur
		off := &pairOffer{name: "Phone", decide: make(chan pairDecision, 1)}
		if err := pw.win.Claim(time.Now()); err != nil {
			t.Fatal(err)
		}
		pw.offer = off
		s.pair.mu.Unlock()

		time.Sleep(pairing.WindowLength)
		synctest.Wait()
		select {
		case d := <-off.decide:
			if d != decideExpired {
				t.Fatalf("decision %v, want expired", d)
			}
		default:
			t.Fatal("the held offer was not decided at the end of the window")
		}
		if strings.Contains(fc.text(), "result") {
			t.Fatalf("the command was told by the window as well as by the offer: %q", fc.text())
		}
	})
}

// TestCommandLeavingEndsItsWindow: a command that goes away takes its window with it.
func TestCommandLeavingEndsItsWindow(t *testing.T) {
	s, _ := pairTestServer(t)
	ctl := newCtlConn(&fakeCtl{})
	secret, err := s.pairOpen(ctl)
	if err != nil {
		t.Fatal(err)
	}
	s.pairCtlGone(ctl)
	if _, err := s.pairAccept(secret); !errors.Is(err, pairing.ErrNoWindow) {
		t.Fatalf("the secret opened a window after its command left: %v", err)
	}
}

// TestSecondCommandReplacesTheFirst: the old command is told it was replaced, and its secret stops working.
func TestSecondCommandReplacesTheFirst(t *testing.T) {
	s, _ := pairTestServer(t)
	first := &fakeCtl{}
	oldSecret, err := s.pairOpen(newCtlConn(first))
	if err != nil {
		t.Fatal(err)
	}
	newSecret, err := s.pairOpen(newCtlConn(&fakeCtl{}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(first.text(), `"outcome":"replaced"`) {
		t.Fatalf("the first command was not told: %q", first.text())
	}
	if _, err := s.pairAccept(oldSecret); err == nil {
		t.Fatal("the replaced secret still opens a window")
	}
	if _, err := s.pairAccept(newSecret); err != nil {
		t.Fatalf("the new secret was refused: %v", err)
	}
}

// TestAnswerNeedsAnOffer: an answer with no offer waiting is refused, and changes nothing.
func TestAnswerNeedsAnOffer(t *testing.T) {
	s, _ := pairTestServer(t)
	ctl := newCtlConn(&fakeCtl{})
	if _, err := s.pairOpen(ctl); err != nil {
		t.Fatal(err)
	}
	if err := s.pairAnswer(ctl, true); !errors.Is(err, errNoOffer) {
		t.Fatalf("answer with no offer: %v", err)
	}
}

// TestPairIdentity: a new phone gets the identity every full device shares, else "owner".
func TestPairIdentity(t *testing.T) {
	s, _ := pairTestServer(t)
	if got := s.pairIdentity(); got != "owner" {
		t.Fatalf("no devices: %q", got)
	}
	s.tokens = []config.Token{{ID: "a", Identity: "alice", Scope: config.ScopeFull}, {ID: "b", Identity: "alice"}}
	if got := s.pairIdentity(); got != "alice" {
		t.Fatalf("one identity: %q", got)
	}
	s.tokens = append(s.tokens, config.Token{ID: "c", Identity: "bob", Scope: config.ScopeFull})
	if got := s.pairIdentity(); got != "owner" {
		t.Fatalf("two identities: %q", got)
	}
	s.tokens = []config.Token{{ID: "x", Identity: "alice", Scope: config.ScopeIntent}}
	if got := s.pairIdentity(); got != "owner" {
		t.Fatalf("an intent token counted: %q", got)
	}
}

// TestParsePairOffer: only one offer of this version, with nothing after it, is read.
func TestParsePairOffer(t *testing.T) {
	good := `{"type":"offer","version":1,"name":"Phone","publicKey":"-----BEGIN PUBLIC KEY-----"}`
	if f, reason := parsePairOffer([]byte(good)); reason != "" || f.name != "Phone" {
		t.Fatalf("good offer: %q %q", f, reason)
	}
	for _, bad := range []string{
		``,
		`{"type":"offer","version":2,"name":"x","publicKey":"k"}`,
		`{"type":"offer","version":1,"name":"x"}`,
		`{"type":"offer","version":1,"name":"x","publicKey":"k","extra":1}`,
		`{"type":"offer","version":1,"name":"x","publicKey":"k"} trailing`,
		`{"type":"paired","version":1,"name":"x","publicKey":"k"}`,
		`{"type":"offer","version":1,"name":"x","publicKey":"k","name":"y"}`,
		`{"Type":"offer","Version":1,"NAME":"x","publickey":"k"}`,
		`[{"type":"offer","version":1,"name":"x","publicKey":"k"}]`,
		`{"type":"offer","version":"1","name":"x","publicKey":"k"}`,
		`{"type":"offer","version":1,"name":null,"publicKey":"k"}`,
	} {
		if _, reason := parsePairOffer([]byte(bad)); reason != "bad_offer" {
			t.Errorf("%q: reason %q, want bad_offer", bad, reason)
		}
	}
	if _, reason := parsePairOffer(nil); reason != "bad_offer" {
		t.Errorf("nil: %q", reason)
	}
}

// held opens a window for ctl and puts an offer on it, as a phone's socket does.
func held(t *testing.T, s *Server, fc *fakeCtl) (*ctlConn, *pairWindow, *pairOffer) {
	t.Helper()
	ctl := newCtlConn(fc)
	if _, err := s.pairOpen(ctl); err != nil {
		t.Fatal(err)
	}
	s.pair.mu.Lock()
	defer s.pair.mu.Unlock()
	pw := s.pair.cur
	if err := pw.win.Claim(time.Now()); err != nil {
		t.Fatal(err)
	}
	off := &pairOffer{name: "Phone", decide: make(chan pairDecision, 1)}
	pw.offer = off
	return ctl, pw, off
}

// Once the person has answered, the answer's own path says what happened. The window running out, or
// a second `pair`, at that moment must not tell the command "nothing was saved" while the phone is
// being stored.
func TestAnsweredOfferIsNotAlsoReportedByTheWindow(t *testing.T) {
	ends := map[string]func(s *Server, pw *pairWindow){
		"timeout": func(s *Server, pw *pairWindow) { s.pairTimeout(pw) },
		"a second pair": func(s *Server, _ *pairWindow) {
			if _, err := s.pairOpen(newCtlConn(&fakeCtl{})); err != nil {
				panic(err)
			}
		},
		"shutdown": func(s *Server, _ *pairWindow) { s.endPairing() },
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			s, logs := pairTestServer(t)
			fc := &fakeCtl{}
			ctl, pw, off := held(t, s, fc)
			if err := s.pairAnswer(ctl, true); err != nil {
				t.Fatal(err)
			}
			end(s, pw)
			if d := <-off.decide; d != decideYes {
				t.Fatalf("decision %v, want yes", d)
			}
			if strings.Contains(fc.text(), "result") {
				t.Fatalf("the window reported a result for an answered offer: %s", fc.text())
			}
			if strings.Contains(logs.String(), "pair_refused") {
				t.Fatalf("an answered offer was logged as refused: %s", logs.String())
			}
		})
	}
}

// The command always gets a result, also when the phone leaves just as the offer is decided.
func TestPhoneLeavingAfterADecisionStillEndsTheCommand(t *testing.T) {
	s, _ := pairTestServer(t)
	fc := &fakeCtl{}
	ctl, pw, off := held(t, s, fc)
	if err := s.pairAnswer(ctl, true); err != nil {
		t.Fatal(err)
	}
	s.pairPhoneLeft(pw, off, &pairPhone{})
	if !strings.Contains(fc.text(), `"event":"result"`) {
		t.Fatalf("the command waits for ever: %q", fc.text())
	}
}

// A SIGHUP (from revoke-token or `devices remove`) that reads the device list while a phone is being
// paired must not put the older list back, which would drop the new phone and revoke its key.
func TestReloadWhilePairingKeepsTheNewPhone(t *testing.T) {
	s, _, _ := scopeTestServer(t)
	ctx := context.Background()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_ = s.reloadDevices()
				}
			}
		}()
	}
	var ids []string
	for i := range 60 {
		id := "phone-" + strconv.Itoa(i)
		addPaired(t, s, pairedDevice(id, "reload-race-token-"+strconv.Itoa(i)))
		if err := s.store.EnrolDeviceKey(ctx, id, []byte("spki-"+id), "2026-12-27T00:00:00.000Z"); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	close(stop)
	wg.Wait()
	for _, id := range ids {
		if !s.deviceListed("owner", id) {
			t.Errorf("%s is no longer listed", id)
		}
		if _, err := s.store.ActiveDeviceKey(ctx, id); err != nil {
			t.Errorf("%s has no key: %v", id, err)
		}
	}
}

// A phone and its key are stored together or not at all, whichever step fails.
func TestDeviceAndKeyAreStoredTogetherOrNotAtAll(t *testing.T) {
	ctx := context.Background()
	t.Run("the key was paired before", func(t *testing.T) {
		s, _, _ := scopeTestServer(t)
		if err := s.AddDevice(pairedDevice("first", "first-token-abcdefghijkl"), []byte("one-key")); err != nil {
			t.Fatal(err)
		}
		err := s.AddDevice(pairedDevice("second", "second-token-abcdefghijk"), []byte("one-key"))
		if !errors.Is(err, store.ErrDeviceKeyUsed) {
			t.Fatalf("err = %v, want ErrDeviceKeyUsed", err)
		}
		if s.deviceListed("owner", "second") || !s.deviceListed("owner", "first") {
			t.Fatal("the device list is wrong")
		}
		devs, err := devices.Read(s.cfg.StateDir)
		if err != nil || len(devs) != 1 || devs[0].ID != "first" {
			t.Fatalf("stored devices: %+v %v", devs, err)
		}
	})
	t.Run("the device list cannot be written", func(t *testing.T) {
		s, _, _ := scopeTestServer(t)
		// A folder where the lock file goes: adding fails after the key is stored.
		if err := os.Mkdir(filepath.Join(s.cfg.StateDir, "devices.lock"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := s.AddDevice(pairedDevice("tablet", deviceTestToken), []byte("tablet-key")); err == nil {
			t.Fatal("added")
		}
		if s.deviceListed("owner", "tablet") {
			t.Fatal("the device is listed")
		}
		if _, err := s.store.ActiveDeviceKey(ctx, "tablet"); err == nil {
			t.Fatal("a key was kept for a device that was not stored")
		}
	})
}

// A stop lets a pairing that is being stored finish, and opens nothing new.
func TestStopWaitsForAPairingAndTakesNoNewOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := pairTestServer(t)
		s.pair.serving.Add(1) // a /pair socket in the middle of its work
		stopped := make(chan struct{})
		go func() {
			s.endPairing()
			close(stopped)
		}()
		synctest.Wait()
		select {
		case <-stopped:
			t.Fatal("the stop did not wait for the pairing")
		default:
		}
		s.pair.serving.Done()
		<-stopped
		if _, err := s.pairOpen(newCtlConn(&fakeCtl{})); err == nil {
			t.Fatal("a window was opened while stopping")
		}
	})
}

// Ids are never shared. A second device under a paired phone's id is refused, and the refusal leaves
// the first phone's key as it was.
func TestAddingUnderAPairedIDKeepsThatPhonesKey(t *testing.T) {
	s, _, _ := scopeTestServer(t)
	if err := s.AddDevice(pairedDevice("tablet", deviceTestToken), []byte("first-key")); err != nil {
		t.Fatal(err)
	}
	if err := s.AddDevice(pairedDevice("tablet", "another-token-abcdefghij"), []byte("second-key")); err == nil {
		t.Fatal("added a second device under one id")
	}
	key, err := s.store.ActiveDeviceKey(context.Background(), "tablet")
	if err != nil || string(key.SPKI) != "first-key" {
		t.Fatalf("the paired phone's key is gone: %q %v", key.SPKI, err)
	}
}
