package main

// `acpcode-gateway pair [--name <text>] [--force]` (simplify-build-plan 3, D-177). It asks the running
// gateway to open a pairing window over the control socket, shows the code (a QR code and its text),
// and waits. The phone's name and six digits come back; the person types yes if the phone shows the
// same digits. The gateway then stores the phone and its key in one step, and the phone gets its token.
// The command never sees the token, and it never prints one. Only the line "yes", typed after the
// question is on the screen, connects a phone.

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/control"
	"acpcode/gateway/internal/qr"
	"acpcode/gateway/internal/setup"
)

const pairUsage = "Usage: acpcode-gateway pair [--name <text>] [--force] [--config <file>]"

// pairCodePrefix starts the code the phone scans or pastes: version 2, the address, the secret, the name.
const pairCodePrefix = "acpcode-pair:2"

// pairOpenWait bounds the wait for the gateway to open a window.
const pairOpenWait = 10 * time.Second

// pairCommand reads the config for the address and the state folder, then runs the exchange.
func pairCommand(cfgPath string, args []string, stdin io.Reader, stdout, stderr io.Writer, terminal bool) int {
	fs := flag.NewFlagSet("pair", flag.ContinueOnError)
	name := fs.String("name", "", "the name the code carries (1 to 64 bytes)")
	force := fs.Bool("force", false, "for scripts: run even when the input or the output is not a terminal")
	configPath := fs.String("config", cfgPath, "the config file (default ~/.acpcode/config.json)")
	if code, ok := parse(fs, args, 0, pairUsage, stdout, stderr); !ok {
		return code
	}
	hasName := *name != ""
	if hasName {
		if err := checkPairName(*name); err != nil {
			fmt.Fprintf(stderr, "%v\n", err)
			return 2
		}
	}
	path := orDefault(*configPath)
	if missing := setup.MissingConfig(path, os.Getenv("HOME")); missing != "" {
		fmt.Fprintln(stderr, missing)
		return 1
	}
	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	if cfg.Address == "" {
		fmt.Fprintln(stderr, "This config has no address for phones, so a code cannot be made. Run acpcode-gateway setup to add the address, then pair again.")
		return 1
	}
	return runPair(cfg.StateDir, cfg.Address, *name, hasName, *force, stdin, stdout, stderr, terminal)
}

// runPair is the exchange with the running gateway. address is the host the phone connects to.
func runPair(stateDir, address, name string, hasName, force bool, stdin io.Reader, stdout, stderr io.Writer, terminal bool) int {
	if !terminal && !force { // before a window is opened: a secret must not reach a pipe or a log by accident
		fmt.Fprintln(stderr, "The output is not a terminal, so no code was made. Run pair in a terminal, or add --force.")
		return 1
	}
	tty, _ := stdin.(*os.File)
	if tty != nil && !isTerminal(tty) {
		if !force { // a piped yes was written before the question
			fmt.Fprintln(stderr, "The input is not a terminal, so nobody could type yes and no code was made. Run pair in a terminal, or add --force.")
			return 1
		}
		tty = nil
	}
	conn, err := control.Dial(stateDir)
	if errors.Is(err, control.ErrPeer) {
		fmt.Fprintln(stderr, "The pairing socket belongs to another user, so nothing was sent to it and no code was made.")
		return 1
	}
	if err != nil {
		fmt.Fprintln(stderr, control.Diagnose(stateDir))
		return 1
	}
	defer conn.Close() // ends the window, if it is still open

	// Ctrl-C ends the window: closing the connection is how the gateway knows the command has gone.
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(interrupt)

	noAnswer := func() int {
		fmt.Fprintln(stderr, "The gateway did not answer, so no code was made. Run pair again.")
		return 1
	}
	_ = conn.SetDeadline(time.Now().Add(pairOpenWait))
	if _, err := conn.Write([]byte("{\"op\":\"open\"}\n")); err != nil {
		return noAnswer()
	}
	lines := control.NewScanner(conn)
	if !lines.Scan() {
		return noAnswer()
	}
	_ = conn.SetDeadline(time.Time{})
	var opened struct {
		OK      bool   `json:"ok"`
		Secret  string `json:"secret"`
		Seconds int    `json:"seconds"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(lines.Bytes(), &opened); err != nil || !opened.OK || opened.Secret == "" {
		if opened.Error == "" {
			return noAnswer()
		}
		fmt.Fprintf(stderr, "No code was made: %s. Run pair again.\n", opened.Error)
		return 1
	}

	code := pairingCode(address, opened.Secret, name, hasName)
	fmt.Fprintln(stdout, "Scan this code with the phone, or copy the line into ACP Code on it.")
	if qrCode, err := qr.Encode([]byte(code)); err == nil {
		fmt.Fprint(stdout, qr.Terminal(qrCode, terminal))
	}
	fmt.Fprintln(stdout, code)
	fmt.Fprintf(stdout, "The code works once, for %d minutes. Waiting for the phone...\n", opened.Seconds/60)

	// Every line from the gateway is read here, so a result or an offer is never missed.
	events := make(chan map[string]any)
	closed := make(chan struct{})
	go func() {
		defer close(events)
		for lines.Scan() {
			var ev map[string]any
			if err := json.Unmarshal(lines.Bytes(), &ev); err != nil {
				continue
			}
			select {
			case events <- ev:
			case <-closed:
				return
			}
		}
	}()
	defer close(closed)

	var answers chan typedAnswer // one line from stdin, read only after the offer
	asked, saidYes := false, false
	// endLine moves off the question's line when nothing the person typed did.
	endLine := func() {
		if asked {
			fmt.Fprintln(stdout)
			asked = false
		}
	}
	// stopped is the last sentence when the gateway's result will not come.
	stopped := func(what, before string) int {
		endLine()
		if saidYes {
			fmt.Fprintf(stderr, "%s after you typed yes. Run acpcode-gateway devices to see whether the phone was saved.\n", what)
		} else {
			fmt.Fprintf(stderr, "%s%s. Nothing was saved.\n", what, before)
		}
		return 1
	}
	for {
		select {
		case <-interrupt:
			return stopped("Pairing was cancelled", "")
		case answer := <-answers:
			answers = nil
			// The terminal showed the person's Enter only if both ends are that terminal.
			if asked = !(answer.entered && tty != nil && terminal); asked {
				endLine()
			}
			saidYes = answer.yes
			if _, err := fmt.Fprintf(conn, "{\"op\":\"answer\",\"yes\":%t}\n", answer.yes); err != nil {
				saidYes = false
				return stopped("The gateway went away", " before the answer was sent")
			}
		case ev, ok := <-events:
			if !ok {
				return stopped("The gateway stopped", " before pairing finished")
			}
			switch ev["event"] {
			case "offer":
				digits, _ := ev["digits"].(string)
				phoneName, _ := ev["name"].(string)
				if len(digits) != 6 {
					fmt.Fprintln(stderr, "The gateway sent digits this command does not understand. Nothing was saved.")
					return 1
				}
				// The name is the phone's own claim: quoted, so it cannot pass for the command's words.
				fmt.Fprintf(stdout, "Phone name: %q\n", phoneName)
				if tty != nil {
					flushInput(tty) // what was typed before the question does not answer it
				}
				fmt.Fprintf(stdout, "Does the phone show %s %s? Type yes to connect it: ", digits[:3], digits[3:])
				asked = true
				answers = make(chan typedAnswer, 1)
				go readAnswer(stdin, answers)
			case "result":
				endLine()
				outcome, _ := ev["outcome"].(string)
				fmt.Fprintln(stdout, pairOutcomeSentence(outcome, ev))
				if outcome == outcomePaired {
					return 0
				}
				return 1
			}
		}
	}
}

// typedAnswer is the line the person typed: yes only for the word itself, and entered when the line
// was ended with Enter rather than by the end of the input.
type typedAnswer struct{ yes, entered bool }

func readAnswer(stdin io.Reader, out chan<- typedAnswer) {
	line, err := bufio.NewReader(stdin).ReadString('\n')
	out <- typedAnswer{yes: err == nil && strings.TrimSpace(line) == "yes", entered: err == nil}
}

// outcomePaired is the gateway's word for a pairing that stored the phone.
const outcomePaired = "paired"

// pairOutcomeSentence is the one sentence the person reads at the end.
func pairOutcomeSentence(outcome string, ev map[string]any) string {
	name, _ := ev["name"].(string)
	switch outcome {
	case outcomePaired:
		return fmt.Sprintf("Paired %s. It can connect now and approve changes.", name)
	case "declined":
		return "Not paired: the answer was not yes. Run pair again to make a new code."
	case "expired":
		return "The code ran out after 5 minutes, so nothing was paired. Run pair again."
	case "phone_left":
		return "The phone went away before pairing finished, so nothing was saved. Run pair again."
	case "replaced":
		return "Another pair took over, so this code no longer works. Nothing was saved."
	default:
		return "The gateway could not save the phone, so nothing was saved. Check the audit log, then run pair again."
	}
}

// pairingCode is acpcode-pair:2 with the address, the secret and the optional name, percent-encoded.
// The address is sent as wss://<address>; the phone opens /pair on it.
func pairingCode(address, secret, name string, hasName bool) string {
	code := pairCodePrefix + "?u=" + pairEscape("wss://"+address) + "&s=" + pairEscape(secret)
	if hasName {
		code += "&n=" + pairEscape(name)
	}
	return code
}

// checkPairName allows a name of 1 to 64 bytes of text with no control characters.
func checkPairName(name string) error {
	if name == "" || len(name) > 64 || !utf8.ValidString(name) {
		return fmt.Errorf("--name must be 1 to 64 bytes of text")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return fmt.Errorf("--name must not hold control characters")
		}
	}
	return nil
}

func pairEscape(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// isTerminal reports whether f is a character device, such as a terminal.
func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
