package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"acpcode/gateway/internal/qr"
	"acpcode/gateway/internal/server"
)

const pairUsageLine = "Usage: acpcode-gateway pair <device-id> <identity> --url wss://host[:port] [--name <text>] [--force]\n"

var errPairURL = errors.New("--url must be wss://host or wss://host:port, with no path, query, fragment or user")

// pairCommand makes a token, as new-token does, and prints the config entry (id, identity and the
// hash) and a pairing code for the phone: acpcode-pair:1?u=<url>&t=<token>&n=<name>. The pairing code
// is the token itself, so it is printed only on a terminal, or with --force. Off a terminal and without
// --force, no token is printed. The phone's scan or paste is the only use of the code (D-041).
func pairCommand(args []string, stdout, stderr io.Writer, terminal bool) int {
	var positional []string
	var rawURL, name string
	hasName, force := false, false
	for i := 0; i < len(args); i++ {
		a := args[i]
		value := func(flag string) (string, bool) {
			if strings.HasPrefix(a, flag+"=") {
				return strings.TrimPrefix(a, flag+"="), true
			}
			if a == flag && i+1 < len(args) {
				i++
				return args[i], true
			}
			return "", false
		}
		switch {
		case a == "--force":
			force = true
		case strings.HasPrefix(a, "--url"):
			v, ok := value("--url")
			if !ok {
				fmt.Fprint(stderr, pairUsageLine)
				return 2
			}
			rawURL = v
		case strings.HasPrefix(a, "--name"):
			v, ok := value("--name")
			if !ok {
				fmt.Fprint(stderr, pairUsageLine)
				return 2
			}
			name, hasName = v, true
		case strings.HasPrefix(a, "-"):
			fmt.Fprint(stderr, pairUsageLine)
			return 2
		default:
			positional = append(positional, a)
		}
	}
	if len(positional) != 2 || positional[0] == "" || positional[1] == "" || rawURL == "" {
		fmt.Fprint(stderr, pairUsageLine)
		return 2
	}
	base, err := pairURL(rawURL)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 2
	}
	if hasName {
		if err := checkPairName(name); err != nil {
			fmt.Fprintf(stderr, "%v\n", err)
			return 2
		}
	}
	if !terminal && !force { // before a token is made: it must not end up in a log or a pipe by accident
		fmt.Fprintln(stderr, "stdout is not a terminal, so no pairing code was made. Run pair in a terminal, or add --force.")
		return 1
	}
	token, err := newTokenValue()
	if err != nil {
		fmt.Fprintf(stderr, "cannot read random bytes: %v\n", err)
		return 1
	}
	entry, _ := json.Marshal(struct {
		ID       string `json:"id"`
		Identity string `json:"identity"`
		SHA256   string `json:"sha256"`
	}{positional[0], positional[1], server.HashToken(token)})
	fmt.Fprintf(stdout, "config entry: %s\n", entry)

	code := pairingCode(base, token, name, hasName)
	fmt.Fprintf(stdout, "pairing code: %s\n", code)
	qrCode, err := qr.Encode([]byte(code))
	if err != nil {
		fmt.Fprintf(stderr, "cannot draw the pairing code: %v\n", err)
		return 1
	}
	fmt.Fprint(stdout, qr.Terminal(qrCode, terminal))
	fmt.Fprintln(stderr, "Shown once. Add the config entry to the gateway config and restart the gateway.")
	return 0
}

// pairURL checks the gateway address the phone will connect to and returns it in its canonical form.
func pairURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "wss" || u.Opaque != "" || u.User != nil || u.Hostname() == "" {
		return "", errPairURL
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.HasSuffix(u.Host, ":") {
		return "", errPairURL
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return "", errPairURL
		}
	}
	return "wss://" + u.Host, nil
}

// checkPairName allows a name of 1 to 64 bytes of text with no control characters.
func checkPairName(name string) error {
	if name == "" || len(name) > 64 || !utf8.ValidString(name) {
		return errors.New("--name must be 1 to 64 bytes of text")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return errors.New("--name must not hold control characters")
		}
	}
	return nil
}

// pairingCode is acpcode-pair:1 with the url, the token and the optional name, percent-encoded.
func pairingCode(base, token, name string, hasName bool) string {
	code := "acpcode-pair:1?u=" + pairEscape(base) + "&t=" + pairEscape(token)
	if hasName {
		code += "&n=" + pairEscape(name)
	}
	return code
}

func pairEscape(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// isTerminal reports whether f is a character device, such as a terminal.
func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
