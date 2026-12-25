package main

import (
	"bytes"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"acpcode/gateway/internal/server"
)

// pairingText finds the acpcode-pair text in the output; the test never prints it.
var pairingText = regexp.MustCompile(`acpcode-pair:1\?[^\s]+`)

// Off a terminal and without --force, pair refuses before it makes a token: stdout stays empty.
func TestPairOffTerminalRefuses(t *testing.T) {
	var out, errOut bytes.Buffer
	code := pairCommand([]string{"phone", "owner", "--url", "wss://gateway.example:8443"}, &out, &errOut, false)
	if code == 0 || out.Len() != 0 {
		t.Fatalf("exit %d with %d bytes on stdout, want a refusal and nothing printed", code, out.Len())
	}
	if !strings.Contains(errOut.String(), "--force") {
		t.Fatalf("stderr does not say how to get the pairing code: %q", errOut.String())
	}
}

// With --force off a terminal, the pairing text is printed and it holds the token whose hash is the entry.
func TestPairForceWritesPairingTextMatchingEntry(t *testing.T) {
	var out, errOut bytes.Buffer
	code := pairCommand([]string{"phone", "owner", "--url", "wss://gateway.example:8443", "--name", "Adam's iPhone", "--force"}, &out, &errOut, false)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	entry := configEntry(t, out.String())
	if entry.ID != "phone" || entry.Identity != "owner" || len(entry.SHA256) != 64 {
		t.Fatalf("entry %+v", entry)
	}
	text := pairingText.FindString(out.String())
	if text == "" {
		t.Fatal("no pairing text")
	}
	vals := map[string]string{}
	for _, p := range strings.Split(strings.TrimPrefix(text, "acpcode-pair:1?"), "&") {
		k, v, _ := strings.Cut(p, "=")
		dec, err := url.QueryUnescape(v)
		if err != nil {
			t.Fatal(err)
		}
		vals[k] = dec
	}
	if vals["u"] != "wss://gateway.example:8443" {
		t.Fatalf("url %q", vals["u"])
	}
	if vals["n"] != "Adam's iPhone" {
		t.Fatalf("name %q", vals["n"])
	}
	if server.HashToken(vals["t"]) != entry.SHA256 {
		t.Fatal("the token in the pairing text does not match the config hash")
	}
	if n := strings.Count(out.String(), vals["t"]); n != 1 {
		t.Fatalf("the token appears %d times in the output, want once", n)
	}
}

// On a terminal the QR code is drawn with explicit colours, and the entry is the same.
func TestPairTerminalDrawsColouredQR(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := pairCommand([]string{"phone", "owner", "--url", "wss://gateway.example"}, &out, &errOut, true); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "\x1b[30;47m") {
		t.Fatal("no explicit black and white colours on a terminal")
	}
	if !strings.ContainsAny(out.String(), "█▀▄") {
		t.Fatal("no QR code on a terminal")
	}
	configEntry(t, out.String())
}

// The URL must be wss with a host and nothing else but an optional port and a root path.
func TestPairRefusesBadURL(t *testing.T) {
	for _, raw := range []string{
		"ws://gateway.example",
		"https://gateway.example",
		"wss://",
		"wss://gateway.example/mcp",
		"wss://gateway.example?x=1",
		"wss://gateway.example#f",
		"wss://user@gateway.example",
		"wss://gateway.example:",
		"wss://gateway.example:0",
		"wss://gateway.example:70000",
		"gateway.example",
	} {
		var out, errOut bytes.Buffer
		code := pairCommand([]string{"phone", "owner", "--url", raw, "--force"}, &out, &errOut, false)
		if code != 2 || out.Len() != 0 {
			t.Fatalf("%q: exit %d, stdout %q; want exit 2 and no output", raw, code, out.String())
		}
	}
	for raw, want := range map[string]string{
		"wss://gateway.example":      "wss://gateway.example",
		"wss://gateway.example/":     "wss://gateway.example",
		"wss://gateway.example:8443": "wss://gateway.example:8443",
	} {
		if got, err := pairURL(raw); err != nil || got != want {
			t.Fatalf("%q: got %q, %v; want %q", raw, got, err, want)
		}
	}
}

// The name is optional, is at most 64 bytes, and has no control characters.
func TestPairRefusesBadName(t *testing.T) {
	for _, name := range []string{"", strings.Repeat("n", 65), "tab\there", "new\nline"} {
		var out, errOut bytes.Buffer
		args := []string{"phone", "owner", "--url", "wss://gateway.example", "--force", "--name", name}
		if code := pairCommand(args, &out, &errOut, false); code != 2 || out.Len() != 0 {
			t.Fatalf("name %q: exit %d, stdout %q", name, code, out.String())
		}
	}
}

// The usage names the two positional arguments and --url, and an unknown flag is a usage error.
func TestPairUsage(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := pairCommand([]string{"phone", "owner"}, &out, &errOut, false); code != 2 {
		t.Fatalf("no --url: exit %d", code)
	}
	if code := pairCommand([]string{"phone", "owner", "--url", "wss://gateway.example", "--bogus"}, &out, &errOut, false); code != 2 {
		t.Fatalf("unknown flag: exit %d", code)
	}
}

type pairedEntry struct {
	ID       string `json:"id"`
	Identity string `json:"identity"`
	SHA256   string `json:"sha256"`
}

// configEntry reads the "config entry:" line of the output.
func configEntry(t *testing.T, output string) pairedEntry {
	t.Helper()
	for _, line := range strings.Split(output, "\n") {
		if rest, ok := strings.CutPrefix(line, "config entry: "); ok {
			var e pairedEntry
			if err := json.Unmarshal([]byte(rest), &e); err != nil {
				t.Fatalf("entry: %v", err)
			}
			return e
		}
	}
	t.Fatal("no config entry line")
	return pairedEntry{}
}
