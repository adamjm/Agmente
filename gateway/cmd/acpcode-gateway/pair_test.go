package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"acpcode/gateway/internal/control"
)

// TestPairingCodeShape checks the code the phone scans: version 2, wss://<address>, the secret, and the
// name only when one was given.
func TestPairingCodeShape(t *testing.T) {
	code := pairingCode("gateway.example.com:8443", "Ab3_-secret", "Adam's Mac", true)
	if !strings.HasPrefix(code, "acpcode-pair:2?") {
		t.Fatalf("code %q has the wrong prefix", code)
	}
	query := strings.TrimPrefix(code, "acpcode-pair:2?")
	values, err := url.ParseQuery(query)
	if err != nil {
		t.Fatal(err)
	}
	if values.Get("u") != "wss://gateway.example.com:8443" || values.Get("s") != "Ab3_-secret" || values.Get("n") != "Adam's Mac" {
		t.Fatalf("code values: %v", values)
	}
	if strings.Contains(pairingCode("gateway.example.com", "x", "", false), "&n=") {
		t.Fatal("a code with no name carries n")
	}
}

func TestPairNameRules(t *testing.T) {
	for _, bad := range []string{"", "tab\there", strings.Repeat("a", 65), "\xff"} {
		if checkPairName(bad) == nil {
			t.Errorf("name %q was accepted", bad)
		}
	}
	if err := checkPairName("Adam's iPhone"); err != nil {
		t.Errorf("a plain name was refused: %v", err)
	}
}

func TestPairOutcomeSentences(t *testing.T) {
	if got := pairOutcomeSentence("paired", map[string]any{"name": "Phone"}); !strings.HasPrefix(got, "Paired Phone.") {
		t.Errorf("paired sentence: %q", got)
	}
	for _, outcome := range []string{"declined", "expired", "phone_left", "replaced", "failed"} {
		if got := pairOutcomeSentence(outcome, nil); strings.Contains(got, "\n") || got == "" {
			t.Errorf("%s: sentence %q", outcome, got)
		}
	}
}

// fakeGateway answers the control socket the way the gateway does, for one exchange.
func fakeGateway(t *testing.T, stateDir string, offerNames []string, answer func(yes bool) string) {
	t.Helper()
	ln, cleanup, err := control.Listen(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		sc := control.NewScanner(conn)
		sc.Scan() // open
		_, _ = conn.Write([]byte(`{"ok":true,"secret":"SECRET-TEXT-43-CHARACTERS-FOR-THE-TEST","seconds":300}` + "\n"))
		_, _ = conn.Write([]byte(`{"event":"offer","name":"Test phone","digits":"451904"}` + "\n"))
		for sc.Scan() {
			var req struct {
				Yes bool `json:"yes"`
			}
			_ = json.Unmarshal(sc.Bytes(), &req)
			_, _ = conn.Write([]byte(answer(req.Yes) + "\n"))
			return
		}
	}()
}

// TestRunPairPaired drives the exchange against a fake gateway: the code shows, the digits show, a yes
// is sent, and the result is one sentence with exit 0. The secret and the digits split are printed.
func TestRunPairPaired(t *testing.T) {
	dir, err := os.MkdirTemp("", "pr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fakeGateway(t, dir, nil, func(yes bool) string {
		if !yes {
			t.Error("the typed yes was not sent as yes")
		}
		return `{"event":"result","outcome":"paired","name":"Test phone","device":"test-phone-1a2b"}`
	})
	var out, errOut bytes.Buffer
	code := runPair(dir, "gateway.test:8443", "", false, true, strings.NewReader("yes\n"), &out, &errOut, false)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	text := out.String()
	for _, want := range []string{"acpcode-pair:2?u=wss%3A%2F%2Fgateway.test%3A8443", "Does the phone show 451 904?", "Paired Test phone."} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}
}

// TestRunPairNoYesGivesNothing: an empty answer (end of input) is no, and nothing is paired.
func TestRunPairNoYesGivesNothing(t *testing.T) {
	dir, err := os.MkdirTemp("", "pr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fakeGateway(t, dir, nil, func(yes bool) string {
		if yes {
			t.Error("end of input was sent as yes")
		}
		return `{"event":"result","outcome":"declined"}`
	})
	var out, errOut bytes.Buffer
	if code := runPair(dir, "gateway.test:8443", "", false, true, strings.NewReader(""), &out, &errOut, false); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
}

func TestRunPairRefusesWithoutTerminalOrForce(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := runPair(t.TempDir(), "gateway.test:8443", "", false, false, strings.NewReader(""), &out, &errOut, false); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if out.Len() != 0 {
		t.Fatal("a code was printed to a pipe without --force")
	}
}

// shortStateDir is an owner-only folder with a path short enough for a socket.
func shortStateDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "pr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// syncBuffer is output that one goroutine writes and another reads.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncBuffer) waitFor(t *testing.T, text string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if strings.Contains(b.String(), text) {
			return
		}
	}
	t.Fatalf("no %q in %q", text, b.String())
}

// Only the line "yes" connects a phone.
func TestOnlyTheWordYesConnects(t *testing.T) {
	for typed, want := range map[string]bool{
		"yes\n": true, "yes\r\n": true,
		"Yes\n": false, "YES\n": false, "y\n": false, "yes please\n": false, "\n": false,
		"yes": false, // the input ended before the line did
	} {
		dir := shortStateDir(t)
		answered := make(chan bool, 1)
		fakeGateway(t, dir, nil, func(yes bool) string {
			answered <- yes
			return `{"event":"result","outcome":"declined"}`
		})
		var out, errOut bytes.Buffer
		runPair(dir, "gateway.test:8443", "", false, true, strings.NewReader(typed), &out, &errOut, false)
		if got := <-answered; got != want {
			t.Errorf("typed %q: sent yes = %t, want %t", typed, got, want)
		}
		if !strings.Contains(out.String(), "connect it: \nNot paired") {
			t.Errorf("typed %q: the result does not start its own line:\n%s", typed, out.String())
		}
	}
}

// scripted answers the control socket with the given lines, then does what then says.
func scripted(t *testing.T, stateDir string, lines []string, then func(conn net.Conn, sc *bufio.Scanner)) {
	t.Helper()
	ln, cleanup, err := control.Listen(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		sc := control.NewScanner(conn)
		sc.Scan() // open
		for _, line := range lines {
			_, _ = conn.Write([]byte(line + "\n"))
		}
		then(conn, sc)
	}()
}

const (
	openedLine = `{"ok":true,"secret":"SECRET-TEXT-43-CHARACTERS-FOR-THE-TEST","seconds":300}`
	offerLine  = `{"event":"offer","name":"Test phone","digits":"451904"}`
)

// A result that comes while the question waits starts its own line.
func TestResultWhileAskedStartsItsOwnLine(t *testing.T) {
	dir := shortStateDir(t)
	scripted(t, dir, []string{openedLine, offerLine, `{"event":"result","outcome":"phone_left"}`}, func(_ net.Conn, sc *bufio.Scanner) { sc.Scan() })
	never, w := io.Pipe()
	t.Cleanup(func() { _ = w.Close() })
	var out, errOut bytes.Buffer
	if code := runPair(dir, "gateway.test:8443", "", false, true, never, &out, &errOut, false); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out.String(), "connect it: \nThe phone went away") {
		t.Fatalf("output:\n%s", out.String())
	}
}

// After a yes the command does not know what was saved, so it must not say that nothing was.
func TestGatewayGoneAfterYesDoesNotClaimNothingWasSaved(t *testing.T) {
	dir := shortStateDir(t)
	scripted(t, dir, []string{openedLine, offerLine}, func(_ net.Conn, sc *bufio.Scanner) { sc.Scan() })
	var out, errOut bytes.Buffer
	if code := runPair(dir, "gateway.test:8443", "", false, true, strings.NewReader("yes\n"), &out, &errOut, false); code != 1 {
		t.Fatalf("exit %d", code)
	}
	text := errOut.String()
	if strings.Contains(text, "Nothing was saved") || !strings.Contains(text, "acpcode-gateway devices") {
		t.Fatalf("stderr: %q", text)
	}
}

// A yes that was piped in was written before the question, so it needs --force, like any script.
func TestPipedAnswerIsRefusedWithoutForce(t *testing.T) {
	dir := shortStateDir(t)
	ln, cleanup, err := control.Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	var connected atomic.Bool
	go func() {
		if conn, err := ln.Accept(); err == nil {
			connected.Store(true)
			_ = conn.Close()
		}
	}()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = read.Close(); _ = write.Close() })
	_, _ = write.WriteString("yes\n")
	var out, errOut bytes.Buffer
	if code := runPair(dir, "gateway.test:8443", "", false, false, read, &out, &errOut, true); code != 1 {
		t.Fatalf("exit %d", code)
	}
	time.Sleep(50 * time.Millisecond)
	if connected.Load() || out.Len() != 0 || !strings.Contains(errOut.String(), "not a terminal") {
		t.Fatalf("connected %t, out %q, err %q", connected.Load(), out.String(), errOut.String())
	}
}
