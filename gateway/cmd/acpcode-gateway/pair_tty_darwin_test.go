package main

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// openTerminal makes a pseudo-terminal: what is written to keyboard is typed on tty.
func openTerminal(t *testing.T) (keyboard, tty *os.File) {
	t.Helper()
	keyboard, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal here: %v", err)
	}
	t.Cleanup(func() { _ = keyboard.Close() })
	var name [128]byte
	for _, call := range []struct {
		op  uintptr
		arg uintptr
	}{{syscall.TIOCPTYGRANT, 0}, {syscall.TIOCPTYUNLK, 0}, {syscall.TIOCPTYGNAME, uintptr(unsafe.Pointer(&name[0]))}} {
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, keyboard.Fd(), call.op, call.arg); errno != 0 {
			t.Skipf("no pseudo-terminal here: %v", errno)
		}
	}
	path, _, _ := strings.Cut(string(name[:]), "\x00")
	tty, err = os.OpenFile(path, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tty.Close() })
	return keyboard, tty
}

// Whatever was typed before the question was on the screen does not answer it: not a whole line, and
// not the start of one.
func TestTypingAheadDoesNotAnswerTheQuestion(t *testing.T) {
	for name, c := range map[string]struct{ early, late string }{
		"a whole line":        {early: "yes\n", late: "no\n"},
		"the start of a line": {early: "ye", late: "s\n"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := shortStateDir(t)
			answered := make(chan bool, 1)
			fakeGateway(t, dir, nil, func(yes bool) string {
				answered <- yes
				return `{"event":"result","outcome":"declined"}`
			})
			keyboard, tty := openTerminal(t)
			if _, err := keyboard.WriteString(c.early); err != nil {
				t.Fatal(err)
			}
			out, errOut := &syncBuffer{}, &syncBuffer{}
			done := make(chan int, 1)
			go func() { done <- runPair(dir, "gateway.test:8443", "", false, true, tty, out, errOut, false) }()
			out.waitFor(t, "Type yes to connect it")
			time.Sleep(50 * time.Millisecond)
			if _, err := keyboard.WriteString(c.late); err != nil {
				t.Fatal(err)
			}
			select {
			case yes := <-answered:
				if yes {
					t.Fatal("what was typed before the question answered it")
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("no answer was sent; output %q %q", out.String(), errOut.String())
			}
			<-done
		})
	}
}
