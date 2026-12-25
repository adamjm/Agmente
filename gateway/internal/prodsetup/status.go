package prodsetup

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/ompmodel"
	"acpcode/gateway/internal/store"
)

// pidFile is the running gateway's process id, in the state folder (cmd/acpcode-gateway).
const pidFile = "gateway.pid"

// status is `productivity status` (section 3.3). It opens no socket and migrates nothing.
func status(env Env, cfgPath string, out, errOut io.Writer) int {
	target, data, _, err := readConfig(cfgPath)
	if err != nil {
		return reportErr(errOut, err)
	}
	raw, err := jsonv.Parse(data)
	if err != nil {
		fmt.Fprintf(errOut, "%s is not valid JSON: %v\n", target, err)
		return 1
	}
	cfg, err := config.Validate(raw)
	if err != nil {
		return reportErr(errOut, refusalOf(err))
	}
	ok := true
	line := func(good bool, format string, args ...any) {
		mark := "ok  "
		if !good {
			mark = "todo"
			ok = false
		}
		fmt.Fprintf(out, "%s %s\n", mark, fmt.Sprintf(format, args...))
	}
	info := func(format string, args ...any) { fmt.Fprintf(out, "     %s\n", fmt.Sprintf(format, args...)) }

	prod := cfg.Productivity
	if prod == nil {
		line(false, "productivity block: off. Run productivity setup to turn it on")
		return finish(out, ok)
	}
	line(true, "productivity block: on")
	wsOK := isDir(prod.Workspace)
	line(wsOK, "workspace folder %s", describeFolder(prod.Workspace, wsOK))
	checked := map[string]bool{}
	for _, id := range []string{prod.Runner, prod.ShellRunner} {
		r, found := cfg.Agent(id)
		if !found {
			line(false, "runner %s is not in the config", id)
			continue
		}
		omp := len(r.Command) > 0 && runnable(env, r.Command[0])
		if omp && !strings.Contains(r.Command[0], "/") {
			line(true, "runner %s: omp %s (from PATH)", id, r.Command[0])
		} else {
			line(omp, "runner %s: omp %s", id, pathOrMissing(r.Command, omp))
		}
		if omp && !checked[r.Command[0]] {
			checked[r.Command[0]] = true
			if _, err := ompVersion(env, programPath(env, r.Command[0])); err != nil {
				line(false, "%v", err)
			}
		}
		if r.Runner.SRT != "" {
			srtOK := runnable(env, r.Runner.SRT)
			line(srtOK, "runner %s: srt %s", id, pathOrMissing([]string{r.Runner.SRT}, srtOK))
		}
	}
	modelStatus(cfg, line)
	if keys := keyVariables(cfg, prod.Runner); len(keys) > 0 {
		info("key variable: %v (set where the gateway starts; this command does not read its value)", keys)
	} else {
		info("key variable: none named for runner %s", prod.Runner)
	}
	if !gatewayStatus(env, cfg.StateDir, target, out) {
		ok = false
	}
	return finish(out, ok)
}

// modelStatus says whether the assistant can use its model: the settings are saved, both runners may
// reach the server and get the key variable, and nothing in the agent's home stops the settings from
// being put in place at a start.
func modelStatus(cfg *config.Config, line func(bool, string, ...any)) {
	home, stored := workspaceHome(cfg)
	saved, ok, err := ompmodel.Load(cfg.StateDir)
	switch {
	case err != nil:
		line(false, "model settings cannot be read: %v. Run productivity setup --model-url <address> to save them again", err)
	case ok:
		line(true, "model: %s, model %s", saved.BaseURL, saved.Default)
		for _, id := range []string{cfg.Productivity.Runner, cfg.Productivity.ShellRunner} {
			r, found := cfg.Agent(id)
			if !found {
				continue
			}
			if !reaches(r.AllowedDomains, saved.BaseURL) {
				line(false, "runner %s may not reach the model server. Run productivity setup --model-url %s", id, saved.BaseURL)
			}
			if saved.KeyEnv != "" && !slices.Contains(r.EnvPassthrough, saved.KeyEnv) {
				line(false, "runner %s does not get the key variable %s. Run productivity setup --model-url %s --model-key-env %s", id, saved.KeyEnv, saved.BaseURL, saved.KeyEnv)
			}
		}
	case stored && regularFile(filepath.Join(home, ".omp", "agent", ompmodel.ModelsFile)):
		line(true, "model: your own settings, in %s", filepath.Join(home, ".omp", "agent"))
	default:
		line(false, "no model server is set. Run productivity setup --model-url <address>")
	}
	if stored {
		if err := ompmodel.CheckHome(home); err != nil {
			line(false, "%v, so the assistant cannot start. Remove it; the agent can write there, so look at what it did", err)
		}
	}
}

// workspaceHome is the agents' home of the stored workspace, and false before the gateway made one.
func workspaceHome(cfg *config.Config) (string, bool) {
	projects, err := store.PeekProjects(filepath.Join(cfg.StateDir, "gateway.db"))
	if err != nil {
		return "", false
	}
	for _, p := range projects {
		if p.Kind == store.KindProductivity {
			return filepath.Join(cfg.StateDir, "homes", p.ID), true
		}
	}
	return "", false
}

// reaches reports whether an allowedDomains list opens the model server: the host with any port or
// with the server's own, or a *. pattern over it.
func reaches(domains []string, base string) bool {
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	for _, d := range domains {
		host, p, hasPort := strings.Cut(d, ":")
		if hasPort && p != port {
			continue
		}
		if rest, wild := strings.CutPrefix(host, "*."); host == u.Hostname() || (wild && strings.HasSuffix(u.Hostname(), "."+rest)) {
			return true
		}
	}
	return false
}

// regularFile reports whether a path is a regular file, not following a link.
func regularFile(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode().IsRegular()
}

// runnable finds a program as the gateway does: a bare name on PATH, else the path itself.
func runnable(env Env, name string) bool { return executable(programPath(env, name)) }

// programPath is the path of a bare name on PATH, or the path itself. "" when PATH does not have it.
func programPath(env Env, name string) string {
	if strings.Contains(name, "/") {
		return name
	}
	found, err := env.LookPath(name)
	if err != nil {
		return ""
	}
	return found
}

// keyVariables are the names the workspace runner passes that are not the usual environment.
func keyVariables(cfg *config.Config, id string) []string {
	r, found := cfg.Agent(id)
	if !found {
		return nil
	}
	var out []string
	for _, n := range r.EnvPassthrough {
		if !slices.Contains([]string{"PATH", "LANG", "HOME"}, n) {
			out = append(out, n)
		}
	}
	return out
}

func finish(out io.Writer, ok bool) int {
	if ok {
		fmt.Fprintln(out, "Productivity is ready.")
		return 0
	}
	fmt.Fprintln(out, "Something is left to do (see the lines marked todo).")
	return 1
}

func reportErr(errOut io.Writer, err error) int {
	if r, ok := err.(*refusal); ok {
		for _, l := range r.lines {
			fmt.Fprintln(errOut, l)
		}
		return 1
	}
	fmt.Fprintln(errOut, err.Error())
	return 1
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func describeFolder(path string, ok bool) string {
	if ok {
		return path
	}
	return path + " is missing"
}

func pathOrMissing(command []string, ok bool) string {
	if len(command) == 0 {
		return "missing"
	}
	if ok {
		return command[0]
	}
	return command[0] + " is missing or not executable"
}

// gatewayStatus reports the running gateway from its pid file: a recorded process that is not
// running is not running (signal 0 gives no such process), and a gateway that started before the
// config last changed must be restarted. It prints nothing itself and returns whether it is ok.
func gatewayStatus(env Env, stateDir, target string, out io.Writer) bool {
	mark := func(good bool, text string) bool {
		m := "ok  "
		if !good {
			m = "todo"
		}
		fmt.Fprintf(out, "%s %s\n", m, text)
		return good
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, pidFile))
	if err != nil {
		return mark(false, "the gateway is not running: start it (no pid is recorded in "+stateDir+")")
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return mark(false, "the gateway is not running: start it (the pid file is unreadable)")
	}
	if env.ProcessAlive == nil || !env.ProcessAlive(pid) {
		return mark(false, fmt.Sprintf("the gateway recorded as pid %d is not running: start it", pid))
	}
	pidInfo, err1 := os.Stat(filepath.Join(stateDir, pidFile))
	cfgInfo, err2 := os.Stat(target)
	if err1 == nil && err2 == nil && pidInfo.ModTime().Before(cfgInfo.ModTime()) {
		return mark(false, "the running gateway started before the config last changed: restart it")
	}
	return mark(true, "the gateway is running and started after the config last changed")
}
