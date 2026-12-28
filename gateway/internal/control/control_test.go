package control

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// stateDir is a state folder under a short temp path, so the socket path fits (unless long).
func stateDir(t *testing.T, long bool) string {
	t.Helper()
	base, err := os.MkdirTemp("", "cs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	dir := filepath.Join(base, "state")
	if long {
		dir = filepath.Join(base, strings.Repeat("x", 90), "state")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(fallbackPath(dir)) })
	return dir
}

func TestListenModesAndPeer(t *testing.T) {
	dir := stateDir(t, false)
	ln, cleanup, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	path, _ := Path(dir)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode: %v %v", info, err)
	}
	done := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		done <- CheckPeer(c)
	}()
	c, err := Dial(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := <-done; err != nil {
		t.Fatalf("same user refused: %v", err)
	}
}

func TestLiveSocketIsNotReplaced(t *testing.T) {
	dir := stateDir(t, false)
	ln, cleanup, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if _, _, err := Listen(dir); err != ErrRunning {
		t.Fatalf("second listen: %v, want ErrRunning", err)
	}
	_ = ln
}

func TestStaleSocketIsReplaced(t *testing.T) {
	dir := stateDir(t, false)
	path := filepath.Join(dir, SocketName)
	// A socket file with nobody listening: what a crashed gateway leaves.
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = ln.Close()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("stale socket not left behind: %v", err)
	}
	ln2, cleanup, err := Listen(dir)
	if err != nil {
		t.Fatalf("stale socket was not replaced: %v", err)
	}
	cleanup()
	_ = ln2
}

func TestRegularFileIsNotRemoved(t *testing.T) {
	dir := stateDir(t, false)
	path := filepath.Join(dir, SocketName)
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Listen(dir); err == nil {
		t.Fatal("a regular file at the socket path was accepted")
	}
	if data, _ := os.ReadFile(path); string(data) != "keep" {
		t.Fatal("the regular file was changed")
	}
}

func TestLongPathUsesTempFolder(t *testing.T) {
	dir := stateDir(t, true)
	ln, cleanup, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	path, err := Path(dir)
	if err != nil {
		t.Fatal(err)
	}
	if path == filepath.Join(dir, SocketName) || len(path) > maxSunPath {
		t.Fatalf("path %q: want the temp folder", path)
	}
	if _, err := os.Stat(filepath.Join(dir, PathFile)); err != nil {
		t.Fatalf("control.path missing: %v", err)
	}
	cleanup()
	if _, err := os.Stat(filepath.Join(dir, PathFile)); !os.IsNotExist(err) {
		t.Fatal("control.path not removed at cleanup")
	}
	_ = ln
}

func TestStateDirMustBeOwnerOnly(t *testing.T) {
	dir := stateDir(t, false)
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Listen(dir); err == nil {
		t.Fatal("a group-readable state folder was accepted")
	}
}

// fallbackPath is the temp folder a long-path socket of this state folder would use.
func fallbackPath(stateDir string) string {
	d, err := fallbackDir(stateDir)
	if err != nil {
		return stateDir
	}
	return d
}

// TestSecondListenWithLongPathFindsTheSocket checks that the temp folder is the same for one state folder.
func TestSecondListenWithLongPathFindsTheSocket(t *testing.T) {
	dir := stateDir(t, true)
	_, cleanup, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if _, _, err := Listen(dir); err != ErrRunning {
		t.Fatalf("second listen with a long path: %v, want ErrRunning", err)
	}
}

// A second gateway must not take the first one's socket away: not by a long path, where the socket
// lives in the temp folder, and not by a short one.
func TestSecondListenLeavesTheLiveSocket(t *testing.T) {
	for name, long := range map[string]bool{"in the state folder": false, "in the temp folder": true} {
		t.Run(name, func(t *testing.T) {
			dir := stateDir(t, long)
			ln, cleanup, err := Listen(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			go func() {
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					_ = c.Close()
				}
			}()
			if _, again, err := Listen(dir); err != ErrRunning {
				t.Fatalf("second listen: %v, want ErrRunning", err)
			} else if again != nil {
				again()
			}
			c, err := Dial(dir)
			if err != nil {
				t.Fatalf("the first gateway's socket is gone after a second one tried: %v", err)
			}
			_ = c.Close()
		})
	}
}

// Gateways that start at the same moment over a socket a crash left behind: one gets the socket, and
// its socket answers.
func TestListenersStartingTogetherHaveOneWinner(t *testing.T) {
	for range 100 {
		dir := stateDir(t, false)
		old, err := net.Listen("unix", filepath.Join(dir, SocketName))
		if err != nil {
			t.Fatal(err)
		}
		old.(*net.UnixListener).SetUnlinkOnClose(false)
		_ = old.Close()
		var mu sync.Mutex
		var won []net.Listener
		var cleanups []func()
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				ln, cleanup, err := Listen(dir)
				mu.Lock()
				defer mu.Unlock()
				if err == nil {
					won = append(won, ln)
					cleanups = append(cleanups, cleanup)
				}
			}()
		}
		close(start)
		wg.Wait()
		if len(won) != 1 {
			t.Fatalf("%d listeners won", len(won))
		}
		c, err := Dial(dir)
		if err != nil {
			t.Fatalf("the winner's socket does not answer: %v", err)
		}
		_ = c.Close()
		for _, cleanup := range cleanups {
			cleanup()
		}
	}
}

// A link where the socket should be is left alone, and so is what it points at.
func TestLinkInPlaceOfTheSocketIsRefused(t *testing.T) {
	dir := stateDir(t, false)
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, SocketName)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Listen(dir); err == nil {
		t.Fatal("a link at the socket path was accepted")
	}
	if data, _ := os.ReadFile(target); string(data) != "keep" {
		t.Fatal("the link's target was changed")
	}
}

// Diagnose tells the three cases apart that leave `pair` with no socket.
func TestDiagnoseSaysWhatIsWrong(t *testing.T) {
	dir := stateDir(t, false)
	if got := Diagnose(dir); !strings.Contains(got, "No gateway is running") {
		t.Errorf("no gateway: %q", got)
	}
	// A gateway that runs but could not make its socket keeps the lock.
	if err := os.WriteFile(filepath.Join(dir, SocketName), []byte("in the way"), 0o600); err != nil {
		t.Fatal(err)
	}
	ln, cleanup, err := Listen(dir)
	if err == nil || ln != nil || cleanup == nil {
		t.Fatalf("listen over a file: ln %v cleanup set %t err %v", ln, cleanup != nil, err)
	}
	if got := Diagnose(dir); !strings.Contains(got, "control_unavailable") {
		t.Errorf("gateway with no socket: %q", got)
	}
	cleanup()
	if got := Diagnose(dir); !strings.Contains(got, "No gateway is running") {
		t.Errorf("after it stopped: %q", got)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := Diagnose(dir); !strings.Contains(got, "chmod 700") {
		t.Errorf("open state folder: %q", got)
	}
}
