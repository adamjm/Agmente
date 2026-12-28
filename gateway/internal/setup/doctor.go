package setup

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite" // the read-only database check in deviceKeyed

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/ompmodel"
	"acpcode/gateway/internal/store"
)

// checker prints one line per check. A line is ok, a note (a leftover, not a fault), or a fault:
// what is wrong and what to do. Nothing printed here is a secret, a hash or a stack trace.
type checker struct {
	out    io.Writer
	faults int
	run    string // what to type to run the gateway with this config
}

func (c *checker) ok(format string, args ...any) {
	fmt.Fprintf(c.out, "ok     %s\n", fmt.Sprintf(format, args...))
}

func (c *checker) note(format string, args ...any) {
	fmt.Fprintf(c.out, "note   %s\n", fmt.Sprintf(format, args...))
}

func (c *checker) fault(format string, args ...any) {
	c.faults++
	fmt.Fprintf(c.out, "FAULT  %s\n", fmt.Sprintf(format, args...))
}

// Doctor is `doctor` (simplify-build-plan 2.4). It changes nothing. It returns 0 when every check
// passes, 1 when one or more is a fault, and 2 for a bad argument.
func Doctor(env Env, cfgPath string, out io.Writer) int {
	c := &checker{out: out}
	home := env.Getenv("HOME")
	path, err := configPath(cfgPath, home)
	if err != nil {
		fmt.Fprintln(out, err.Error())
		return 2
	}
	c.run = command(path, home)
	target, data, _, existed, err := locateConfig(path)
	if err != nil {
		c.fault("%s", errorText(err))
		return finishDoctor(c)
	}
	if !existed {
		c.fault("There is no config file at %s. Run %s setup to make one.", path, c.run)
		return finishDoctor(c)
	}
	raw, err := jsonv.Parse(data)
	if err != nil {
		c.fault("%s is not valid JSON. Fix the file, or move it away and run %s setup to make a new one.", target, c.run)
		return finishDoctor(c)
	}
	if fileVersionOf(raw) == 1 {
		c.fault("The config is in the old format. Run %s setup: it converts the file and keeps a backup.", c.run)
	} else {
		c.ok("The config is in the short format")
	}
	cfg, err := config.Load(target)
	if err != nil {
		for _, line := range refusalLines(err) {
			c.fault("The config does not load: %s. Fix it, or run setup again.", line)
		}
		return finishDoctor(c)
	}
	c.ok("The config loads")
	if cfg.ShellDefaultNote != "" {
		c.note("%s", cfg.ShellDefaultNote)
	}
	if err := checkStored(cfg); err != nil {
		c.fault("The gateway will not start: %s", errorText(err))
	}
	checkPrograms(env, c, cfg)
	checkSandbox(env, c, cfg)
	checkSecretFiles(c, cfg)
	checkModel(env, c, cfg, raw)
	checkWorkspace(c, cfg)
	checkLogin(c, cfg, home)
	if open := openState(cfg.StateDir); open != "" {
		c.fault("%s and then restart the gateway.", open)
	}
	checkGateway(c, cfg, target)
	checkAddressReach(c, raw)
	checkPhones(c, cfg)
	checkLeftovers(c, target, cfg.StateDir)
	return finishDoctor(c)
}

// refusalLines is the config's own list of problems, one per entry.
func refusalLines(err error) []string {
	var re *refusal
	if errors.As(err, &re) {
		return re.lines
	}
	var ce *config.Error
	if errors.As(err, &ce) {
		return ce.Errors
	}
	return []string{err.Error()}
}

// finishDoctor prints the summary line and gives the exit code.
func finishDoctor(c *checker) int {
	if c.faults == 0 {
		fmt.Fprintln(c.out, "All checks passed.")
		return 0
	}
	if c.faults == 1 {
		fmt.Fprintln(c.out, "1 problem found. Fix it, then run doctor again.")
	} else {
		fmt.Fprintf(c.out, "%d problems found. Fix them, then run doctor again.\n", c.faults)
	}
	return 1
}

// people is the agents as a person knows them: the assistant's second runner is part of it.
func people(cfg *config.Config) []config.AgentRunner {
	_, assistant := cfg.Agent("assistant")
	return slices.DeleteFunc(slices.Clone(cfg.Runners), func(r config.AgentRunner) bool {
		return assistant && r.ID == "assistant-shell"
	})
}

// checkPrograms checks each agent's program: it exists, it runs (omp reports version 19), and it lies
// outside the projects, where the agent could change it. An agent in a container has its program in
// the image, not on this Mac.
func checkPrograms(env Env, c *checker, cfg *config.Config) {
	for _, r := range people(cfg) {
		if len(r.Command) == 0 {
			continue
		}
		if r.Runner.Kind == "podman" || r.Runner.Kind == "apple" {
			c.ok("Agent %s: it runs in a container", r.ID)
			continue
		}
		prog := r.Command[0]
		if !filepath.IsAbs(prog) {
			if found, err := env.LookPath(prog); err == nil {
				prog = found
			}
		}
		name := filepath.Base(prog)
		if !executable(prog) {
			c.fault("Agent %s: its program is missing at %s. To put it back, %s.", r.ID, prog, installFor(name))
			continue
		}
		if name == "omp" {
			if _, err := ompVersion(env, prog); err != nil {
				c.fault("Agent %s: %s", r.ID, errorText(err))
				continue
			}
		}
		inside := false
		for _, root := range cfg.Roots {
			if overlaps(root, prog) {
				inside = true
			}
		}
		if inside {
			c.fault("Agent %s: its program %s is inside the projects folder, so the agent could change it. Move it out of there.", r.ID, prog)
			continue
		}
		c.ok("Agent %s: its program is there and outside the projects", r.ID)
	}
}

// installFor is what to do about a missing program, by its file name.
func installFor(name string) string {
	if hint, ok := installHint[name]; ok {
		return hint
	}
	return "install it, then run setup again"
}

// checkSandbox runs a trivial command under srt, with no network and only a temporary folder open.
func checkSandbox(env Env, c *checker, cfg *config.Config) {
	srt := ""
	for _, r := range cfg.Runners {
		if r.Runner.SRT != "" {
			srt = r.Runner.SRT
			break
		}
	}
	if srt == "" {
		c.ok("No agent uses the sandbox")
		return
	}
	dir, err := os.MkdirTemp("", "acpcode-doctor-")
	if err != nil {
		c.fault("The sandbox check could not make a temporary folder: %v", err)
		return
	}
	defer os.RemoveAll(dir)
	settings := filepath.Join(dir, "srt.json")
	open := []string{dir}
	body, _ := json.Marshal(map[string]any{
		"network":    map[string]any{"allowedDomains": []string{}, "deniedDomains": []string{}},
		"filesystem": map[string]any{"denyRead": []string{}, "allowRead": open, "allowWrite": open, "denyWrite": []string{}},
	})
	if err := os.WriteFile(settings, body, 0o600); err != nil {
		c.fault("The sandbox check could not write its settings: %v", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := env.Run(ctx, srt, "-s", settings, "--", "/bin/echo", "sandbox-ok")
	if err != nil || !strings.Contains(string(out), "sandbox-ok") {
		c.fault("The sandbox (srt at %s) did not run a trivial command. Reinstall it with: npm install -g @anthropic-ai/sandbox-runtime, then run doctor again.", srt)
		return
	}
	c.ok("The sandbox (srt) runs a command")
}

// checkSecretFiles checks each agent's secrets file: a plain file that only its owner can read. The
// values are never read out.
func checkSecretFiles(c *checker, cfg *config.Config) {
	for _, r := range people(cfg) {
		if r.SecretsFile == "" {
			continue
		}
		info, err := os.Stat(r.SecretsFile)
		switch {
		case err != nil:
			c.fault("Agent %s: its secrets file is missing at %s. Put it back, or point the config at the right file.", r.ID, r.SecretsFile)
		case !info.Mode().IsRegular():
			c.fault("Agent %s: %s is not a plain file.", r.ID, r.SecretsFile)
		case info.Mode().Perm()&0o077 != 0:
			c.fault("Agent %s: its secrets file %s can be read by others. Make it private with: chmod 600 %s", r.ID, r.SecretsFile, r.SecretsFile)
		default:
			c.ok("Agent %s: its secrets file is private", r.ID)
		}
	}
}

// checkModel asks the assistant's model server for its list, and checks that the sandbox lets both
// of its runners reach that server and get its key. The key is read only to send it; its value is
// never printed. A converted file has no model saved by setup: the assistant then uses the settings
// in its own folder, and only the server named in the config is asked.
func checkModel(env Env, c *checker, cfg *config.Config, raw *jsonv.Value) {
	assistant, ok := cfg.Agent("assistant")
	if !ok || cfg.Productivity == nil {
		return
	}
	checkHomeSettings(c, cfg)
	s, saved, err := ompmodel.Load(cfg.StateDir)
	if err != nil {
		c.fault("The saved model settings cannot be read: %v. Run %s setup and give the model server address again.", err, c.run)
		return
	}
	named, _ := raw.Get("agents").Get("assistant").Get("model").StringValue()
	url, keyEnv := s.BaseURL, s.KeyEnv
	if !saved {
		if url = named; url == "" {
			c.note("the assistant uses the model settings in its own folder, which doctor does not check")
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), modelTimeout)
	defer cancel()
	addr, err := parseModelURL(env, url)
	if err != nil {
		c.fault("The model server address %s cannot be used: %s", url, errorText(err))
		return
	}
	if saved && named != "" {
		if want, err := parseModelURL(env, named); err != nil || want.base != addr.base {
			c.fault("The config names the model server %s, but the assistant calls %s. Run %s setup and give the right address.", named, s.BaseURL, c.run)
			return
		}
	}
	runners := []string{cfg.Productivity.Runner, cfg.Productivity.ShellRunner}
	for _, id := range runners {
		r, ok := cfg.Agent(id)
		if !ok {
			continue
		}
		if !reaches(r.AllowedDomains, addr.base) {
			c.fault("The sandbox of %s does not let it reach the model server %s. Run %s setup and give the address again.", id, addr.base, c.run)
			return
		}
		if keyEnv != "" && !slices.Contains(r.EnvPassthrough, keyEnv) {
			c.fault("%s does not get the key variable %s. Run %s setup again.", id, keyEnv, c.run)
			return
		}
	}
	key := ""
	if keyEnv != "" {
		if key = env.Getenv(keyEnv); key == "" {
			key = secretValue(assistant.SecretsFile, keyEnv)
		}
	}
	ids, ferr := fetchModels(ctx, env, addr.fetch, key)
	switch {
	case errors.Is(ferr, errNoServer):
		c.fault("The model server at %s does not answer. Start the server, then run doctor again.", addr.base)
	case ferr != nil && !saved:
		c.note("the model server at %s answers, but not with a model list to a request without a key (%v)", addr.base, ferr)
	case ferr != nil && keyEnv != "" && key == "":
		c.fault("The model server at %s gave no model list (%v). It may need the key: %s is not set in this shell and the assistant has no secrets file with it.", addr.base, ferr, keyEnv)
	case ferr != nil:
		c.fault("The model server at %s gave no model list (%v). Check the address and the key.", addr.base, ferr)
	case !saved:
		c.ok("The model server at %s answers; the assistant uses the model settings in its own folder", addr.base)
	case !slices.Contains(ids, s.Default):
		c.fault("The model server does not list the model %s. Run %s setup and choose one it lists.", s.Default, c.run)
	default:
		c.ok("The model server answers and lists %s", s.Default)
	}
	if keyEnv != "" && secretValue(assistant.SecretsFile, keyEnv) == "" {
		c.note("the model key is not in a secrets file: %s must be set in the shell that starts the gateway", keyEnv)
	}
}

// checkHomeSettings names something the assistant put in its own folder that stops the gateway from
// installing its model settings, and so from starting it.
func checkHomeSettings(c *checker, cfg *config.Config) {
	projects, err := store.PeekProjects(filepath.Join(cfg.StateDir, "gateway.db"))
	if err != nil {
		return // checkStored says so
	}
	for _, p := range projects {
		if p.Kind != store.KindProductivity {
			continue
		}
		if err := ompmodel.CheckHome(filepath.Join(cfg.StateDir, "homes", p.ID)); err != nil {
			c.fault("%v, so the assistant cannot start. Remove it; the agent can write there, so look at what it did", err)
		}
	}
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

// checkLogin says which keys a gateway started at login would not have. A login item somebody else
// wrote may load them itself, so only setup's own is judged.
func checkLogin(c *checker, cfg *config.Config, home string) {
	data, err := os.ReadFile(loginAgentPath(home))
	if err != nil || !bytes.Contains(data, []byte(loginMark)) {
		return
	}
	for _, m := range missingAtLogin(cfg) {
		c.fault("Started at login, the gateway has no shell variables, so it lacks %s", m)
	}
}

// checkWorkspace checks the productivity folder, when the assistant is set up.
func checkWorkspace(c *checker, cfg *config.Config) {
	if cfg.Productivity == nil {
		return
	}
	if info, err := os.Stat(cfg.Productivity.Workspace); err != nil || !info.IsDir() {
		c.fault("The workspace folder %s is missing. Make it, or run setup again.", cfg.Productivity.Workspace)
		return
	}
	c.ok("The workspace folder is there")
}

// startedBeforeChange reports whether the running gateway started before the config last changed,
// so it still runs the old one. The pid file is written at the start.
func startedBeforeChange(stateDir, config string) bool {
	started, perr := os.Stat(filepath.Join(stateDir, pidFileName))
	changed, cerr := os.Stat(config)
	return perr == nil && cerr == nil && changed.ModTime().After(started.ModTime())
}

// checkGateway says whether the gateway runs, and whether it started after the config last changed.
func checkGateway(c *checker, cfg *config.Config, target string) {
	pid, running := RunningGateway(cfg.StateDir)
	switch {
	case !running:
		c.fault("The gateway is not running. Start it with: %s (or log in again, if you chose to start at login).", c.run)
	case startedBeforeChange(cfg.StateDir, target):
		c.fault("The gateway (pid %d) started before the config last changed, so it runs the old settings. Stop it and start it again with: %s", pid, c.run)
	default:
		c.ok("The gateway is running (pid %d) and started after the config last changed", pid)
	}
}

// checkAddressReach makes a TLS connection to the address phones use. A server that wants a phone's
// certificate answers with a refusal to a connection that has none, and that is the right answer.
func checkAddressReach(c *checker, raw *jsonv.Value) {
	address, _ := raw.Get("address").StringValue()
	if address == "" {
		c.note("no address is set: only this Mac can reach the gateway")
		return
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		host, port = address, "443"
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), 5*time.Second)
	if err != nil {
		c.fault("The address %s does not answer (%v). Check the proxy, and that its port is open to this Mac.", address, err)
		return
	}
	defer conn.Close()
	tc := tls.Client(conn, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
	_ = tc.SetDeadline(time.Now().Add(5 * time.Second))
	err = tc.Handshake()
	switch {
	case err == nil:
		c.ok("The address %s answers and its certificate is trusted", address)
	case strings.Contains(err.Error(), "certificate required") || strings.Contains(err.Error(), "bad certificate"):
		c.ok("The address %s answers and asks for a phone's certificate, as it should. A refusal from it here is not a fault", address)
	default:
		c.fault("The address %s answers, but its certificate is not trusted (%v). Check the proxy's certificate.", address, err)
	}
}

// checkPhones counts the paired phones and those that can approve changes (a signing key that is not
// revoked). Opening the database here is the only write-capable step, and it is read-only in effect.
func checkPhones(c *checker, cfg *config.Config) {
	if len(cfg.Tokens) == 0 {
		c.fault("No phone is paired, so nothing can connect. Pair one with acpcode-gateway pair, then run doctor again.")
		return
	}
	keyed := deviceKeyed(cfg.StateDir)
	approve := 0
	for _, t := range cfg.Tokens {
		if t.Scope == config.ScopeFull && keyed[t.ID] {
			approve++
		}
	}
	if approve == 0 {
		c.fault("No paired phone can approve changes. Pair a phone again with acpcode-gateway pair.")
		return
	}
	c.ok("Phones paired: %d. Able to approve changes: %d.", len(cfg.Tokens), approve)
}

// deviceKeyed is the set of device ids with a signing key that is not revoked. A missing database
// means none.
func deviceKeyed(stateDir string) map[string]bool {
	out := map[string]bool{}
	path := filepath.Join(stateDir, "gateway.db")
	if _, err := os.Stat(path); err != nil {
		return out
	}
	// A read-only connection, not store.Open: opening the store migrates an older schema, and doctor
	// must change nothing.
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return out
	}
	defer db.Close()
	rows, err := db.Query(`SELECT device FROM device_keys WHERE revoked = ''`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var device string
		if rows.Scan(&device) == nil {
			out[device] = true
		}
	}
	return out
}

// checkLeftovers names what an old run left behind. These are notes: they are not faults.
func checkLeftovers(c *checker, target, stateDir string) {
	backups, _ := filepath.Glob(target + ".backup-*")
	for _, b := range backups {
		c.note("left over: %s is an old copy of the config; delete it once the setup works", b)
	}
	if _, pidErr := os.Stat(filepath.Join(stateDir, pidFileName)); pidErr == nil {
		if _, running := RunningGateway(stateDir); !running {
			c.note("left over: %s is from a gateway that has stopped; it is replaced at the next start", filepath.Join(stateDir, pidFileName))
		}
	} else if !errors.Is(pidErr, fs.ErrNotExist) {
		c.note("the pid file %s cannot be read", filepath.Join(stateDir, pidFileName))
	}
}
