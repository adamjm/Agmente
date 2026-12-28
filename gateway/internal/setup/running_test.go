package setup

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpcode/gateway/internal/devices"
)

// The other tests stand in for a gateway with this test process and a pid file they date themselves,
// so its real start time says nothing there. The tests below use the real one.
func init() { processStart = func(int) (time.Time, bool) { return time.Time{}, false } }

func realStart(t *testing.T) {
	t.Helper()
	old := processStart
	processStart = psStart
	t.Cleanup(func() { processStart = old })
}

// A gateway that crashed leaves its pid file, and the pid may belong to another program by now. That
// program is not the gateway: it is never signalled, and the phone's key is dropped here instead.
func TestAReusedPidIsNotSignalled(t *testing.T) {
	realStart(t)
	f := newFx(t)
	code, out, errOut := f.run(f.newOpts(), "")
	must(t, code, out, errOut)
	if err := devices.Add(f.state, devices.Device{ID: "phone-1", Identity: "owner", SHA256: strings.Repeat("2", 64), Name: "Phone"}); err != nil {
		t.Fatal(err)
	}
	other := exec.Command("/bin/sleep", "60")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- other.Wait() }()
	t.Cleanup(func() { _ = other.Process.Kill() })
	pid := filepath.Join(f.state, pidFileName)
	writeFile(t, pid, itoa(other.Process.Pid)+"\n", 0o600)
	early := time.Now().Add(-time.Hour)
	if err := os.Chtimes(pid, early, early); err != nil {
		t.Fatal(err)
	}
	if _, running := RunningGateway(f.state); running {
		t.Error("a program that took the pid later is taken for the gateway")
	}
	var o, e strings.Builder
	if code := DevicesRemove(f.cfg, f.home, "phone-1", true, strings.NewReader(""), &o, &e); code != 0 {
		t.Fatalf("exit %d: %s", code, e.String())
	}
	if !strings.Contains(o.String(), "No gateway is running") {
		t.Errorf("got %q", o.String())
	}
	select {
	case err := <-ended:
		t.Fatalf("the other program was stopped: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
}

// The process that wrote the file is the gateway.
func TestThePidOfItsWriterIsARunningGateway(t *testing.T) {
	realStart(t)
	f := newFx(t)
	writeFile(t, filepath.Join(f.state, pidFileName), itoa(os.Getpid())+"\n", 0o600)
	if _, running := RunningGateway(f.state); !running {
		t.Fatal("the running gateway is not found")
	}
}

func TestElapsed(t *testing.T) {
	for text, want := range map[string]time.Duration{
		"00:05": 5 * time.Second, "02:03": 123 * time.Second, "01:00:00": time.Hour, " 2-01:00:01\n": 49*time.Hour + time.Second,
	} {
		if got, ok := elapsed(text); !ok || got != want {
			t.Errorf("elapsed(%q) = %v, %v", text, got, ok)
		}
	}
	for _, text := range []string{"", "x", "1:2:3:4", "-1:00"} {
		if got, ok := elapsed(text); ok {
			t.Errorf("elapsed(%q) = %v", text, got)
		}
	}
}
