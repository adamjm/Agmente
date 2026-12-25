// Package prodsetup is the host command that turns the productivity workspace on (D-172, phase 28):
// `productivity setup` and `productivity status`. It runs only on the gateway machine. Nothing in it
// is reachable from a socket, and it never prints, stores or takes a key value: a key is named by
// its environment variable only.
//
// Every outside dependency is injected through Env, so the tests run with fake programs, fake
// folders and a fake model server.
package prodsetup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

// Env is what the command reads from the machine.
type Env struct {
	LookPath       func(name string) (string, error)
	Getenv         func(key string) string
	Localtime      func() (string, error) // the target of /etc/localtime
	InterfaceAddrs func() ([]net.Addr, error)
	HTTP           *http.Client // used for the model list; its redirects are never followed
	Now            func() time.Time
	PortFree       func(port int) bool
	Version        func(ctx context.Context, path string) ([]byte, error) // runs `path --version`
	LookupHost     func(ctx context.Context, host string) ([]string, error)
	Hostname       func() (string, error)
	// ProcessAlive reports whether a process id names a running process (signal 0).
	ProcessAlive func(pid int) bool
}

// DefaultEnv reads the real machine.
func DefaultEnv() Env {
	return Env{
		LookPath:       exec.LookPath,
		Getenv:         os.Getenv,
		Localtime:      func() (string, error) { return os.Readlink("/etc/localtime") },
		InterfaceAddrs: net.InterfaceAddrs,
		HTTP:           &http.Client{Timeout: modelTimeout},
		Now:            time.Now,
		PortFree: func(port int) bool {
			l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
			if err != nil {
				return false
			}
			_ = l.Close()
			return true
		},
		Version: func(ctx context.Context, path string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, path, "--version")
			cmd.Dir = "/" // bun reads a bunfig.toml from its working directory
			cmd.WaitDelay = time.Second
			return cmd.Output()
		},
		LookupHost: net.DefaultResolver.LookupHost,
		Hostname:   os.Hostname,
		ProcessAlive: func(pid int) bool {
			err := syscall.Kill(pid, 0)
			return err == nil || errors.Is(err, syscall.EPERM)
		},
	}
}

// Options are the flags of `productivity setup`. Zero values mean "not given".
type Options struct {
	ModelURL, Model, ModelKeyEnv, SecretsFile string
	NoModel                                   bool
	Workspace                                 string
	OMP, SRT                                  string
	AllowRead                                 []string
	Timezone                                  string
	WorkingHours                              string // HH:MM-HH:MM
	EarlyBefore                               string // HH:MM
	ProxyPort                                 int    // 0 picks the first free port of 8790 to 8799
	DryRun, Yes                               bool
	// Confirm asks the person a yes-or-no question and returns the answer. Nil when there is no
	// terminal to ask on; then --yes is needed.
	Confirm func(question string) bool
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

// Run executes `productivity <sub>` for the config at cfgPath and returns the exit code: 0 done or
// already on, 1 refused or declined, 2 bad usage.
func Run(env Env, cfgPath, sub string, opts Options, out, errOut io.Writer) int {
	var err error
	switch sub {
	case "setup":
		err = setup(env, cfgPath, opts, out)
	case "status":
		return status(env, cfgPath, out, errOut)
	default:
		err = usage("productivity takes setup or status, not %q", sub)
	}
	if err == nil {
		return 0
	}
	switch e := err.(type) {
	case *usageError:
		fmt.Fprintf(errOut, "%s\n", e.msg)
		return 2
	case *refusal:
		for _, line := range e.lines {
			fmt.Fprintln(errOut, line)
		}
		return 1
	default:
		fmt.Fprintln(errOut, err.Error())
		return 1
	}
}
