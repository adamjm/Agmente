package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpcode/gateway/internal/prodsetup"
)

func testProdEnv(home string) prodsetup.Env {
	return prodsetup.Env{
		LookPath: func(name string) (string, error) { return filepath.Join(home, "bin", name), nil },
		Getenv:   func(string) string { return "" },
		Localtime: func() (string, error) {
			return "/var/db/timezone/zoneinfo/Europe/London", nil
		},
		InterfaceAddrs: func() ([]net.Addr, error) { return nil, nil },
		HTTP:           &http.Client{},
		PortFree:       func(int) bool { return true },
		Version:        func(context.Context, string) ([]byte, error) { return []byte("omp/19.8.11\n"), nil },
	}
}

// writeFixture writes a config with one host-runner agent and the folders the setup needs.
func writeFixture(t *testing.T) (home, cfgPath string) {
	t.Helper()
	base := t.TempDir()
	home = filepath.Join(base, "home")
	root := filepath.Join(base, "root")
	state := filepath.Join(base, "state")
	for _, d := range []string{filepath.Join(home, "bin"), root, state} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"omp", "srt"} {
		if err := os.WriteFile(filepath.Join(home, "bin", name), []byte("#!/usr/bin/env perl\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := `{"listen":{"host":"127.0.0.1","port":8788},"tokens":[{"id":"phone","identity":"owner","sha256":"` +
		strings.Repeat("a", 64) + `"}],"agent":{"command":["/bin/cat"],"envPassthrough":["PATH"]},` +
		`"projects":{"roots":["` + root + `"]},"stateDir":"` + state + `","runner":{"kind":"host","allowHost":true},` +
		`"limits":{"idleSeconds":1800}}`
	cfgPath = filepath.Join(base, "config.json")
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	return home, cfgPath
}

func TestSetupRefusesWithoutYesWhenNotATerminal(t *testing.T) {
	home, cfg := writeFixture(t)
	before, _ := os.ReadFile(cfg)
	var out, errOut bytes.Buffer
	code := runProductivity(testProdEnv(home), cfg, []string{"setup", "--no-model"}, strings.NewReader(""), &out, &errOut, false)
	if code != 1 {
		t.Fatalf("exit %d, want 1; stderr %q", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "--yes is needed") {
		t.Fatalf("stderr %q", errOut.String())
	}
	after, _ := os.ReadFile(cfg)
	if !bytes.Equal(before, after) {
		t.Fatal("config changed without --yes")
	}
}

func TestSetupDeclinedInTerminalChangesNothing(t *testing.T) {
	home, cfg := writeFixture(t)
	before, _ := os.ReadFile(cfg)
	var out, errOut bytes.Buffer
	code := runProductivity(testProdEnv(home), cfg, []string{"setup", "--no-model"}, strings.NewReader("n\n"), &out, &errOut, true)
	if code != 1 {
		t.Fatalf("exit %d; stderr %q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "Write these changes?") {
		t.Fatalf("no question asked: %q", out.String())
	}
	after, _ := os.ReadFile(cfg)
	if !bytes.Equal(before, after) {
		t.Fatal("config changed after a no")
	}
}

func TestSetupEndOfInputMeansNo(t *testing.T) {
	home, cfg := writeFixture(t)
	var out, errOut bytes.Buffer
	code := runProductivity(testProdEnv(home), cfg, []string{"setup", "--no-model"}, strings.NewReader(""), &out, &errOut, true)
	if code != 1 {
		t.Fatalf("exit %d", code)
	}
}

func TestSetupYesWritesAndSecondRunIsAlreadyOn(t *testing.T) {
	home, cfg := writeFixture(t)
	env := testProdEnv(home)
	var out, errOut bytes.Buffer
	if code := runProductivity(env, cfg, []string{"setup", "--no-model", "--yes"}, io.Reader(strings.NewReader("")), &out, &errOut, false); code != 0 {
		t.Fatalf("first run exit %d: %s %s", code, out.String(), errOut.String())
	}
	out.Reset()
	if code := runProductivity(env, cfg, []string{"setup", "--no-model"}, strings.NewReader(""), &out, &errOut, false); code != 0 {
		t.Fatalf("second run exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "already on") {
		t.Fatalf("second run output %q", out.String())
	}
}

func TestBadUsageExitsTwo(t *testing.T) {
	home, cfg := writeFixture(t)
	env := testProdEnv(home)
	cases := [][]string{
		{"setup", "--bogus"},
		{"setup", "--no-model", "--model-url", "http://x.example"},
		{"setup", "--model-key-env", "lower"},
		{"setup", "--working-hours", "17:00-09:00"},
		{"nothing"},
	}
	for _, args := range cases {
		var out, errOut bytes.Buffer
		if code := runProductivity(env, cfg, args, strings.NewReader(""), &out, &errOut, false); code != 2 {
			t.Errorf("%v: exit %d, want 2 (%s)", args, code, errOut.String())
		}
	}
}

func TestStatusOffExitsOne(t *testing.T) {
	home, cfg := writeFixture(t)
	var out, errOut bytes.Buffer
	code := runProductivity(testProdEnv(home), cfg, []string{"status"}, strings.NewReader(""), &out, &errOut, false)
	if code != 1 || !strings.Contains(out.String(), "productivity block: off") {
		t.Fatalf("exit %d, out %q, err %q", code, out.String(), errOut.String())
	}
}

func TestModelKeyNeverPrinted(t *testing.T) {
	home, cfg := writeFixture(t)
	const canary = "CANARY-KEY-7f3a9c"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+canary {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"model-one"}]}`))
	}))
	defer srv.Close()
	env := testProdEnv(home)
	env.Getenv = func(k string) string {
		if k == "MODEL_KEY" {
			return canary
		}
		return ""
	}
	var out, errOut bytes.Buffer
	code := runProductivity(env, cfg, []string{"setup", "--model-url", srv.URL + "/v1", "--model-key-env", "MODEL_KEY", "--dry-run"}, strings.NewReader(""), &out, &errOut, false)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if strings.Contains(out.String()+errOut.String(), canary) {
		t.Fatal("the key value appeared in the output")
	}
	if data, _ := os.ReadFile(cfg); strings.Contains(string(data), canary) {
		t.Fatal("the key value appeared in the config")
	}
}

func TestHelpGoesToStdoutWithEveryFlag(t *testing.T) {
	home, cfg := writeFixture(t)
	env := testProdEnv(home)
	for _, args := range [][]string{{}, {"-h"}, {"setup", "--help"}, {"setup", "-h"}} {
		var out, errOut bytes.Buffer
		if code := runProductivity(env, cfg, args, strings.NewReader(""), &out, &errOut, false); code != 0 {
			t.Fatalf("%v: exit %d", args, code)
		}
		if errOut.Len() != 0 {
			t.Fatalf("%v: help on stderr: %q", args, errOut.String())
		}
	}
	var out bytes.Buffer
	runProductivity(env, cfg, []string{"setup", "--help"}, strings.NewReader(""), &out, io.Discard, false)
	for _, flag := range []string{"--model-url", "--model-key-env", "--secrets-file", "--no-model", "--workspace", "--allow-read", "--proxy-port", "--dry-run", "--yes"} {
		if !strings.Contains(out.String(), flag) {
			t.Errorf("help does not list %s", flag)
		}
	}
	if !strings.Contains(out.String(), "(default 09:00-17:00)") && !strings.Contains(out.String(), "working-hours") {
		t.Error("help does not show the working hours")
	}
}

func TestMistakeNamesTheBadFlag(t *testing.T) {
	home, cfg := writeFixture(t)
	var out, errOut bytes.Buffer
	code := runProductivity(testProdEnv(home), cfg, []string{"setup", "--bogus-flag"}, strings.NewReader(""), &out, &errOut, false)
	if code != 2 || !strings.Contains(errOut.String(), "bogus-flag") {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	if out.Len() != 0 {
		t.Fatalf("mistake printed to stdout: %q", out.String())
	}
}

func TestAStrayArgumentIsNotEchoed(t *testing.T) {
	home, cfg := writeFixture(t)
	var out, errOut bytes.Buffer
	code := runProductivity(testProdEnv(home), cfg, []string{"setup", "--model-key-env", "K", "canary-key"}, strings.NewReader(""), &out, &errOut, false)
	if code != 2 || strings.Contains(out.String()+errOut.String(), "canary-key") {
		t.Fatalf("exit %d, %s", code, errOut.String())
	}
}
