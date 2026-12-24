package server

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A forked child of the gateway holds a duplicate of the lock's descriptor until it execs. A restart
// in that moment must wait for it, not report the project as already running.
func TestHomeLockWaitsForAShortLivedDuplicate(t *testing.T) {
	home := t.TempDir()
	f, err := lockHome(home, "")
	if err != nil {
		t.Fatal(err)
	}
	dup, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	go func() {
		time.Sleep(200 * time.Millisecond)
		_ = syscall.Close(dup)
	}()
	g, err := lockHome(home, "")
	if err != nil {
		t.Fatalf("lock while a duplicate was about to close: %v", err)
	}
	_ = g.Close()
}

// A child of the agent that inherited the lock and outlives it still uses the task store, so the
// lock must stay taken after the gateway has seen the agent exit (D-025, F-21).
func TestHomeLockKeptByASurvivingChildAfterTheAgentExits(t *testing.T) {
	rig := newAgentsRig(t, 4)
	home := t.TempDir()
	lock, err := lockHome(home, "")
	if err != nil {
		t.Fatal(err)
	}
	pidFile := home + "/child.pid"
	// The "agent" leaves a child behind, which keeps fd 3, and exits.
	proc, err := startProcess(exec.Command("/bin/sh", "-c", `/bin/sleep 30 >/dev/null 2>&1 & echo $! > "$0"`, pidFile), []*os.File{lock})
	if err != nil {
		t.Fatal(err)
	}
	proc.lock = lock
	<-proc.exited
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Kill(child, syscall.SIGKILL)

	rig.s.agentFor("p1", "").watchExit(proc)
	if _, err := lockHome(home, ""); !errors.Is(err, errProjectLocked) {
		t.Fatalf("lock while the agent's child runs: %v", err)
	}
	_ = syscall.Kill(child, syscall.SIGKILL)
	again, err := lockHome(home, "")
	if err != nil {
		t.Fatalf("lock after the child ended: %v", err)
	}
	_ = again.Close()
}
