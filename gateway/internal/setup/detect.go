package setup

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
)

// agentChoice is one agent setup can offer: where its program is, or why it cannot be used.
type agentChoice struct {
	id, name string
	path     string // the program, or where it runs; "" when the agent cannot be used
	why      string // what to do when path is ""
}

// locate is a program's full path: the one on file while it is still there, else the one PATH finds.
// So a changed PATH does not pick another program on a later run.
func locate(env Env, stored map[string]config.Program, name string) (string, error) {
	if p, ok := stored[name]; ok && executable(p.Path) {
		return p.Path, nil
	}
	return findProgram(env, name)
}

// detectAgents looks for each agent once, and adds the agents of the file that setup does not know.
// The assistant needs oh-my-pi version 19 (D-146). An agent that runs in a container has its program
// in the image.
func detectAgents(env Env, stored map[string]config.Program, doc *jsonv.Value) []agentChoice {
	was := doc.Get("agents")
	out := make([]agentChoice, 0, len(agentOrder))
	for _, id := range agentOrder {
		c := agentChoice{id: id, name: agentNames[id]}
		program := map[string]string{"bob": "bob", "claude": "claude-agent-acp", "assistant": "omp"}[id]
		if !was.Get(id).Get("isolation").IsNull() {
			c.path = "in its container, as the file says"
		} else if path, err := locate(env, stored, program); err != nil {
			c.why = installHint[program]
		} else if id != "assistant" {
			c.path = path
		} else {
			// The one on file may be an old version by now: then the one on PATH counts.
			_, verr := ompVersion(env, path)
			if found, ferr := findProgram(env, program); verr != nil && ferr == nil && found != path {
				path = found
				_, verr = ompVersion(env, path)
			}
			if verr != nil {
				c.why = errorText(verr)
			} else {
				c.path = path
			}
		}
		out = append(out, c)
	}
	if was != nil {
		for _, id := range was.Keys {
			if agentNames[id] == "" {
				out = append(out, agentChoice{id: id, name: "your own agent", path: "kept as the file says"})
			}
		}
	}
	return out
}

// errorText is the words of a refusal, joined, or the error's own text.
func errorText(err error) string {
	var re *refusal
	if errors.As(err, &re) {
		return strings.Join(re.lines, " ")
	}
	return err.Error()
}

// fileVersionOf is the version a config declares: 1 when it does not say (the old form).
func fileVersionOf(raw *jsonv.Value) int64 {
	v := raw.Get("version")
	if v.IsNull() {
		return 1
	}
	n, _ := v.Int()
	return n
}

// pidFileName is the running gateway's process id, in its state folder (written at start).
const pidFileName = "gateway.pid"

// RunningGateway reports the pid of a gateway that is running from this state folder. A gateway that
// crashed leaves its file, and another program may have its pid by now: a process that started after
// the file was written did not write it, so it is not the gateway and must never be signalled.
func RunningGateway(stateDir string) (int, bool) {
	path := filepath.Join(stateDir, pidFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 1 {
		return 0, false
	}
	if err := syscall.Kill(pid, 0); err != nil && !errors.Is(err, syscall.EPERM) {
		return pid, false
	}
	if started, ok := processStart(pid); ok {
		// ps counts whole seconds, so the two times may differ by a little.
		if info, err := os.Stat(path); err != nil || started.After(info.ModTime().Add(3*time.Second)) {
			return pid, false
		}
	}
	return pid, true
}

// processStart is when a process started, false when that cannot be told. Tests replace it.
var processStart = psStart

// psStart asks ps how long the process has run. etime is the one POSIX form that needs no locale.
func psStart(pid int) (time.Time, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/ps", "-o", "etime=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return time.Time{}, false
	}
	ran, ok := elapsed(string(out))
	return time.Now().Add(-ran), ok
}

// elapsed reads ps's [[dd-]hh:]mm:ss.
func elapsed(text string) (time.Duration, bool) {
	text = strings.TrimSpace(text)
	days := "0"
	if d, rest, ok := strings.Cut(text, "-"); ok {
		days, text = d, rest
	}
	parts := strings.Split(text, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	var total time.Duration
	for _, p := range append([]string{days}, parts...) {
		if _, err := strconv.ParseUint(p, 10, 31); err != nil {
			return 0, false
		}
	}
	units := []time.Duration{time.Second, time.Minute, time.Hour}
	for i := range parts {
		n, _ := strconv.Atoi(parts[len(parts)-1-i])
		total += time.Duration(n) * units[i]
	}
	d, _ := strconv.Atoi(days)
	return total + time.Duration(d)*24*time.Hour, true
}
