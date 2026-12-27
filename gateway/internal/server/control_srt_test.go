package server

// The control socket opens pairing windows and takes the "yes", so nothing in the sandbox may open it
// (K1, K8, D-177): not an agent, and not git, which can run a program the repository names. This runs
// the real srt in every network mode a sandboxed process can have, with the socket in the state folder
// and in the temp folder that a long path moves it to. A third place is inside the project, which the
// process can read and write: there only srt's network rule keeps it out.

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"acpcode/gateway/internal/control"
)

func TestLiveSRTCannotOpenTheControlSocket(t *testing.T) {
	bin := os.Getenv("ACPCODE_TEST_SRT")
	if bin == "" {
		t.Skip("set ACPCODE_TEST_SRT to the srt command to run the live sandbox tests")
	}
	long := strings.Repeat("s", 100)
	agent := srtSpec{agent: true, localhost: true}
	modes := []struct {
		name string
		spec srtSpec
		set  func(f *srtFixture)
	}{
		{"agent", agent, func(*srtFixture) {}},
		{"agent with every loopback port (Bob, Claude Code)", agent, func(f *srtFixture) { f.cfg.Runner.AllowLocalBinding = true }},
		{"agent with named ports only", agent, func(f *srtFixture) { f.cfg.MCPProxyPort, f.cfg.Runners[0].PortsOnly = 18999, true }},
		{"git", srtSpec{}, func(*srtFixture) {}},
		{"git push", srtSpec{domains: []string{"example.com"}, gitConfig: true}, func(*srtFixture) {}},
	}
	for _, m := range modes {
		for _, place := range []string{"state folder", "temp folder", "project folder"} {
			t.Run(m.name+"/"+place, func(t *testing.T) {
				f := newSRTFixture(t, bin)
				m.set(&f)
				base, err := os.MkdirTemp("/private/tmp", "ctl")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.RemoveAll(base) })
				state := filepath.Join(base, "state")
				switch place {
				case "temp folder":
					state = filepath.Join(base, long)
				case "project folder":
					state = filepath.Join(f.project.Path, "s")
					if len(filepath.Join(state, control.SocketName)) > 100 {
						state = filepath.Join(base, "p")
						f.project.Path = base
					}
				}
				if err := os.MkdirAll(state, 0o700); err != nil {
					t.Fatal(err)
				}
				if place != "project folder" {
					f.cfg.StateDir = state
					f.home = filepath.Join(state, "homes", f.project.ID)
				}
				ln, cleanup, err := control.Listen(state)
				if err != nil {
					t.Fatal(err)
				}
				defer cleanup()
				path, err := control.Path(state)
				if err != nil {
					t.Fatal(err)
				}
				if inState := strings.HasPrefix(path, state); inState != (place != "temp folder") {
					t.Fatalf("the socket is at %s, not in the %s", path, place)
				}
				var accepted atomic.Int32
				go func() {
					for {
						c, err := ln.Accept()
						if err != nil {
							return
						}
						accepted.Add(1)
						_ = c.Close()
					}
				}()
				// The probe itself works from outside the sandbox.
				c, err := net.Dial("unix", path)
				if err != nil {
					t.Fatal(err)
				}
				_ = c.Close()
				for deadline := time.Now().Add(time.Second); accepted.Load() == 0 && time.Now().Before(deadline); {
					time.Sleep(10 * time.Millisecond)
				}
				before := accepted.Load()

				ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer cancel()
				// perl says which call failed and why: the refusal has to be the sandbox's, not a
				// missing file or a tool that did not run.
				script := `echo ran; /usr/bin/perl -MSocket -e 'socket(S, PF_UNIX, SOCK_STREAM, 0) or do { print "REFUSED socket: $!\n"; exit }; connect(S, sockaddr_un($ARGV[0])) or do { print "REFUSED connect: $!\n"; exit }; print "OPENED\n"' '` + path + `'; ls '` + filepath.Dir(path) + `' 2>&1; echo done`
				cmd, _, err := f.runner.command(f.project, f.home, "live-ctl", m.spec, []string{"sh", "-c", script}, []string{"PATH=" + os.Getenv("PATH")})
				if err != nil {
					t.Fatal(err)
				}
				res, _ := runCapped(ctx, cmd, nil)
				out := string(res.Out)
				if !strings.Contains(out, "ran") || !strings.Contains(out, "REFUSED connect: Operation not permitted") || strings.Contains(out, "OPENED") {
					t.Errorf("the sandboxed process was not refused:\n%s", out)
				}
				time.Sleep(200 * time.Millisecond)
				if accepted.Load() != before || before == 0 {
					t.Errorf("connections: %d from the test, %d after the sandbox ran", before, accepted.Load())
				}
				t.Logf("socket %s\n%s", path, out)
			})
		}
	}
}
