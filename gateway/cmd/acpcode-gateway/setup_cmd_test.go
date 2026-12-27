package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// output runs the command line and returns its exit code and everything it printed.
func output(t *testing.T, args ...string) (int, string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = w, w
	got := make(chan string)
	go func() {
		var b bytes.Buffer
		_, _ = io.Copy(&b, r)
		got <- b.String()
	}()
	code := dispatch(args, w, w)
	os.Stdout, os.Stderr = stdout, stderr
	w.Close()
	return code, <-got
}

// Without --config every command reads ~/.acpcode/config.json, as help says.
func TestEveryCommandReadsTheDefaultConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	def := filepath.Join(home, ".acpcode", "config.json")
	for _, args := range [][]string{{"revoke-token", "x"}, {"device-key", "list"}, {"enrol-device", "x"}, {"devices"}, {"doctor"}} {
		if _, got := output(t, args...); !strings.Contains(got, def) {
			t.Errorf("%v does not read the default config: %q", args, got)
		}
	}
}

func TestDevicesListTakesTheConfigFlag(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	other := filepath.Join(home, "other.json")
	for _, args := range [][]string{{"devices", "list", "--config", other}, {"devices", "--config", other}} {
		if _, got := output(t, args...); !strings.Contains(got, other) {
			t.Errorf("%v does not read %s: %q", args, other, got)
		}
	}
}

// help says a command run with -h shows its flags.
func TestDashHShowsTheFlags(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for args, flag := range map[string]string{
		"setup -h": "model-url", "doctor -h": "config", "devices -h": "remove", "devices remove -h": "yes",
	} {
		code, got := output(t, strings.Fields(args)...)
		if code != 0 || !strings.Contains(got, flag) {
			t.Errorf("%s: exit %d, %q", args, code, got)
		}
	}
}

func TestAnUnknownCommandDoesNotStartTheGateway(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	code, got := output(t, "stauts")
	if code != 2 || !strings.Contains(got, `"stauts" is not a command`) || !strings.Contains(got, "doctor") {
		t.Fatalf("exit %d: %q", code, got)
	}
}

// `devices remove <id> --yes` is the form help and the usage line give.
func TestDevicesRemoveTakesTheFlagsAfterTheID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	other := filepath.Join(home, "other.json")
	for _, args := range []string{"devices remove phone --yes --config " + other, "devices remove --yes --config " + other + " phone"} {
		if code, got := output(t, strings.Fields(args)...); code != 1 || !strings.Contains(got, other) {
			t.Errorf("%s: exit %d, %q", args, code, got)
		}
	}
}

// A mistyped flag is named. A word too many is not repeated: it may be a key that was pasted.
func TestAMistakeNamesTheFlagAndRepeatsNoStrayWord(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if code, got := output(t, "setup", "--projcts", "/x"); code != 2 || !strings.Contains(got, "projcts") {
		t.Fatalf("exit %d: %q", code, got)
	}
	if code, got := output(t, "setup", "sk-test-not-a-real-key"); code != 2 || strings.Contains(got, "sk-test") {
		t.Fatalf("exit %d: %q", code, got)
	}
}
