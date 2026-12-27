// Package setup is the host side of the gateway: `setup` writes a short config file for a new
// machine or converts an old one, `pair` and `devices` manage phones, and `doctor` checks the
// result (simplify-build-plan 2.4). It runs only on the gateway machine. Nothing in it is reachable
// from a socket, and it never prints, stores or takes as an argument a key or token: a key is named
// by its environment variable only.
//
// Every outside dependency is injected through Env, so the tests run with fake programs, fake
// folders and a fake model server.
package setup

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"time"
)

// Env is what the command reads from the machine.
type Env struct {
	LookPath       func(name string) (string, error)
	Getenv         func(key string) string
	InterfaceAddrs func() ([]net.Addr, error)
	HTTP           *http.Client // used for the model list; its redirects are never followed
	Now            func() time.Time
	Version        func(ctx context.Context, path string) ([]byte, error) // runs `path --version`
	// Run runs a program with arguments and returns its output. doctor uses it for the sandbox check.
	Run        func(ctx context.Context, name string, args ...string) ([]byte, error)
	LookupHost func(ctx context.Context, host string) ([]string, error)
	Hostname   func() (string, error)
	// Executable is this program, the one a login item starts.
	Executable func() (string, error)
}

// DefaultEnv reads the real machine.
func DefaultEnv() Env {
	return Env{
		LookPath:       exec.LookPath,
		Getenv:         os.Getenv,
		InterfaceAddrs: net.InterfaceAddrs,
		HTTP:           &http.Client{Timeout: modelTimeout},
		Now:            time.Now,
		Version: func(ctx context.Context, path string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, path, "--version")
			cmd.Dir = "/" // bun reads a bunfig.toml from its working directory
			cmd.WaitDelay = time.Second
			return cmd.Output()
		},
		Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.WaitDelay = time.Second
			return cmd.CombinedOutput()
		},
		LookupHost: net.DefaultResolver.LookupHost,
		Hostname:   os.Hostname,
		Executable: os.Executable,
	}
}

// refusal is a refusal with the reasons, one line each. Nothing was changed when it is returned.
type refusal struct{ lines []string }

func (r *refusal) Error() string { return fmt.Sprint(r.lines) }

func refuse(format string, args ...any) error {
	return &refusal{[]string{fmt.Sprintf(format, args...)}}
}

// usageError is a bad flag or argument (exit 2).
type usageError struct{ msg string }

func (u *usageError) Error() string { return u.msg }

func usage(format string, args ...any) error {
	return &usageError{fmt.Sprintf(format, args...)}
}
