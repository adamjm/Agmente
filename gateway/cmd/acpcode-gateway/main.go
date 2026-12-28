// Command acpcode-gateway is the authenticated ACP gateway (SPEC 6.4).
//
// With no command it runs the gateway. The commands people use are setup, pair, doctor and devices
// (`acpcode-gateway help`). The others are for tests and the Mac admin, and keep their own flags.
// The config file is ~/.acpcode/config.json unless --config names another.
package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/mapping"
	"acpcode/gateway/internal/push"
	"acpcode/gateway/internal/server"
	"acpcode/gateway/internal/store"
)

// usage is the help for the gateway's own run and for a bad argument.
const usage = "Usage: acpcode-gateway [--config <file>] [--dry-run]     run the gateway\n" +
	"       acpcode-gateway [--config <file>] setup | pair | doctor | devices | help\n"

// pidFileName is the running gateway's process id, in the state directory. revoke-token signals it.
const pidFileName = "gateway.pid"

// command is one word on the command line. run gets the config file ("" for the default) and the
// words after the command. listed commands are shown by help.
type command struct {
	run    func(cfg string, args []string) int
	listed bool
	about  string
}

// commands is the table of commands. The first four are the ones people use; the rest keep their
// flags and are not listed.
func commands() map[string]command {
	return map[string]command{
		"setup": {run: setupCommand, listed: true, about: "set up this Mac, or convert an old config file"},
		"pair": {run: func(cfg string, args []string) int {
			return pairCommand(cfg, args, os.Stdin, os.Stdout, os.Stderr, isTerminal(os.Stdout))
		}, listed: true, about: "pair a phone so it can connect"},
		"doctor":  {run: doctorCommand, listed: true, about: "check the setup and say what is wrong"},
		"devices": {run: devicesCommand, listed: true, about: "list paired phones; devices remove <id> removes one"},
		"new-token": {run: func(_ string, args []string) int {
			return newToken(args, os.Stdout, os.Stderr)
		}},
		"revoke-token": {run: func(cfg string, args []string) int {
			return revokeTokenCommand(orDefault(cfg), args, os.Stdout, os.Stderr)
		}},
		"mcp-server": {run: func(cfg string, args []string) int {
			if len(args) > 0 && args[0] == "mapping" {
				return mappingCommand(withConfig(cfg, args[1:]), os.Stdin, os.Stdout, os.Stderr)
			}
			return mcpServerCommand(withConfig(cfg, args), os.Stdin, os.Stdout, os.Stderr)
		}},
		"enrol-device": {run: func(cfg string, args []string) int {
			return enrolDeviceCommand(orDefault(cfg), args, os.Stdin, os.Stdout, os.Stderr)
		}},
		"device-key": {run: func(cfg string, args []string) int {
			return deviceKeyCommand(orDefault(cfg), args, os.Stdout, os.Stderr)
		}},
		"routine": {run: func(cfg string, args []string) int {
			return routineCommand(withConfig(cfg, args), os.Stdin, os.Stdout, os.Stderr)
		}},
		"harness": {run: func(cfg string, args []string) int {
			return harnessCommand(withConfig(cfg, args), os.Stdout, os.Stderr)
		}},
		"tool-rule": {run: func(cfg string, args []string) int {
			return toolRuleCommand(withConfig(cfg, args), os.Stdout, os.Stderr)
		}},
	}
}

// orDefault is the config file given, else the default one.
func orDefault(cfg string) string {
	if cfg == "" {
		return defaultConfigPath()
	}
	return cfg
}

// withConfig puts the config file in front of the words of a command that reads it as a flag.
func withConfig(cfg string, args []string) []string {
	return append([]string{"--config", orDefault(cfg)}, args...)
}

// defaultConfigPath is ~/.acpcode/config.json; a process with no home folder gets a name that fails
// at load, which says what to do.
func defaultConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "config.json"
	}
	return filepath.Join(home, ".acpcode", "config.json")
}

// printHelp lists the commands people use, and says what a bare run does.
func printHelp(w io.Writer) {
	fmt.Fprint(w, "acpcode-gateway lets your phone use the coding agents on this Mac.\n\n")
	fmt.Fprint(w, "Usage: acpcode-gateway [--config <file>] [command]\n")
	fmt.Fprint(w, "With no command the gateway runs. The config file is ~/.acpcode/config.json unless --config names another.\n\n")
	fmt.Fprint(w, "Commands:\n")
	names := []string{}
	for name, c := range commands() {
		if c.listed {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Fprintf(w, "  %-9s %s\n", name, commands()[name].about)
	}
	fmt.Fprintf(w, "  %-9s %s\n", "help", "show this list")
	fmt.Fprint(w, "\nRun a command with -h to see its flags.\n")
}

func main() {
	os.Exit(dispatch(os.Args[1:], os.Stdout, os.Stderr))
}

// dispatch reads the optional --config first, then the command, and runs it.
func dispatch(args []string, stdout, stderr io.Writer) int {
	cfg := ""
	if len(args) > 0 { // every way the flag package writes it, so that a command after it still runs
		switch name, value, joined := strings.Cut(args[0], "="); {
		case name != "--config" && name != "-config":
		case joined:
			cfg, args = value, args[1:]
		case len(args) >= 2:
			cfg, args = args[1], args[2:]
		}
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
			printHelp(stdout)
			return 0
		}
		return run(cfg, args)
	}
	if args[0] == "help" {
		printHelp(stdout)
		return 0
	}
	c, ok := commands()[args[0]]
	if !ok {
		fmt.Fprintf(stderr, "acpcode-gateway: %q is not a command.\n", args[0])
		printHelp(stderr)
		return 2
	}
	return c.run(cfg, args[1:])
}

func run(cfgArg string, args []string) int {
	fs := flag.NewFlagSet("acpcode-gateway", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	configPath := fs.String("config", cfgArg, "config file")
	dryRun := fs.Bool("dry-run", false, "validate the config, print a summary and exit")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		} else {
			fmt.Fprintln(os.Stderr, "There is a word too many: the command comes first, before its flags.")
		}
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	*configPath = orDefault(*configPath)

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		return 1
	}
	var pushClient *push.Client
	if cfg.Push != nil {
		// Refuse to start on a key that is readable by others or cannot be parsed (PLAN 3.11).
		pushClient, err = push.NewClient(pushOptions(cfg.Push))
		if err != nil {
			fmt.Fprintf(os.Stderr, "push: %v\n", err)
			return 1
		}
	}
	if *dryRun {
		return printSummary(cfg)
	}

	db, err := store.Open(filepath.Join(cfg.StateDir, "gateway.db"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot open the database in %s: %v\n", cfg.StateDir, err)
		return 1
	}
	defer db.Close()

	logger := audit.New(os.Stderr)
	// Keys of an old file that this build no longer uses are named once, so nothing is dropped in silence.
	for _, key := range cfg.IgnoredKeys {
		logger.Log("config_ignored", audit.Fields{Reason: key})
	}
	if cfg.ShellDefaultNote != "" {
		logger.Log("config_ignored", audit.Fields{Reason: cfg.ShellDefaultNote})
	}
	// Multi-runner: the stored projects must name runners the config still has (PrepareRunners).
	if err := server.PrepareRunners(context.Background(), cfg, db); err != nil {
		fmt.Fprintf(os.Stderr, "cannot start: %v\n", err)
		return 1
	}
	srv := server.New(cfg, logger, db)
	// A damaged revoked-token list stops the start: a revocation must never be lost silently.
	if err := srv.LoadRevoked(); err != nil {
		fmt.Fprintf(os.Stderr, "cannot read the revoked-token list: %v\n", err)
		return 1
	}
	// The default working directory is made and registered before the gateway listens (working_dir.go).
	if err := srv.EnsureWorkingDir(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "cannot prepare the working_dir folder: %v\n", err)
		return 1
	}
	ln, err := srv.Listen()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot listen: %v\n", err)
		return 1
	}
	if pushClient != nil {
		srv.SetPush(pushClient)
		logger.Log("push_enabled", audit.Fields{})
	}
	logger.Log("listening", audit.Fields{Reason: ln.Addr().String()})

	pidPath := filepath.Join(cfg.StateDir, pidFileName)
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		logger.Log("pid_file_failed", audit.Fields{Reason: err.Error()})
	} else {
		defer os.Remove(pidPath)
	}

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	// SIGHUP reloads the revoked-token list (token_revoke.go); it does not stop the gateway.
	reloads := make(chan os.Signal, 1)
	signal.Notify(reloads, syscall.SIGHUP)
	go srv.ReloadOnSIGHUP(reloads)
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	select {
	case sig := <-signals:
		name := "SIGTERM"
		if sig == syscall.SIGINT {
			name = "SIGINT"
		}
		logger.Log("shutdown", audit.Fields{Signal: name})
		srv.Shutdown()
		return 0
	case err := <-served:
		fmt.Fprintf(os.Stderr, "server stopped: %v\n", err)
		return 1
	}
}

// pushOptions maps the config's push block to the APNs client (D-053).
func pushOptions(p *config.Push) push.Options {
	return push.Options{
		KeyFile: p.KeyFile, KeyID: p.KeyID, TeamID: p.TeamID, Topic: p.Topic,
		SandboxURL: p.SandboxURL, ProductionURL: p.ProductionURL, CAFile: p.CAFile,
	}
}

// pushSummary shows the APNs settings with ids and paths only; "off" when the block is absent.
func pushSummary(p *config.Push) any {
	if p == nil {
		return "off"
	}
	o := pushOptions(p)
	sandbox, production := o.SandboxURL, o.ProductionURL
	if sandbox == "" {
		sandbox = push.DefaultSandboxURL
	}
	if production == "" {
		production = push.DefaultProductionURL
	}
	return map[string]any{
		"keyFile": p.KeyFile, "keyId": p.KeyID, "teamId": p.TeamID, "topic": p.Topic,
		"sandboxURL": sandbox, "productionURL": production, "caFile": p.CAFile,
	}
}

// printSummary prints the config without token hashes or key material (SPEC 6.4).
func printSummary(cfg *config.Config) int {
	tokens := make([]string, 0, len(cfg.Tokens))
	for _, t := range cfg.Tokens {
		tokens = append(tokens, fmt.Sprintf("%s (%s)", t.ID, t.Identity))
	}
	roots := make([]string, 0, len(cfg.Roots))
	for _, r := range cfg.Roots {
		if _, err := os.Stat(r); errors.Is(err, os.ErrNotExist) {
			r += " (missing: no cwd will be allowed)"
		}
		roots = append(roots, r)
	}
	summary := struct {
		Listen        string        `json:"listen"`
		Runner        config.Runner `json:"runner"`
		TrustProxy    bool          `json:"trustProxy"`
		Tokens        []string      `json:"tokens"`
		DefaultRunner string        `json:"defaultRunner"`
		Runners       []runnerLine  `json:"runners"`
		Roots         []string      `json:"roots"`
		StateDir      string        `json:"stateDir"`
		Limits        config.Limits `json:"limits"`
		Push          any           `json:"push"`
		// Set only when the file's defaultRunner was replaced (D-179).
		DefaultRunnerNote string `json:"defaultRunnerNote,omitempty"`
		// Left out when the block is absent, so such a summary is unchanged.
		Productivity *config.Productivity `json:"productivity,omitempty"`
	}{
		Listen:            fmt.Sprintf("%s:%d", cfg.ListenHost, cfg.ListenPort),
		Runner:            cfg.Runner,
		TrustProxy:        cfg.TrustProxy,
		Tokens:            tokens,
		DefaultRunner:     cfg.DefaultRunner,
		DefaultRunnerNote: cfg.ShellDefaultNote,
		Runners:           runnerLines(cfg),
		Roots:             roots,
		StateDir:          cfg.StateDir,
		Limits:            cfg.Limits,
		Push:              pushSummary(cfg.Push),
		Productivity:      cfg.Productivity,
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(summary); err != nil {
		return 1
	}
	fmt.Fprintln(os.Stdout, "Config OK (dry run).")
	return 0
}

// newToken prints a new random token once, and the config entry that holds only its hash. The
// entry names the token's scope; full is the default.
func newToken(args []string, stdout, stderr io.Writer) int {
	const usageLine = "Usage: acpcode-gateway new-token <device-id> <identity> [--scope full|intent|connector]\n"
	scope := config.ScopeFull
	var positional []string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--scope" && i+1 < len(args):
			scope = args[i+1]
			i++
		case strings.HasPrefix(a, "--scope="):
			scope = strings.TrimPrefix(a, "--scope=")
		case strings.HasPrefix(a, "-"):
			fmt.Fprint(stderr, usageLine)
			return 2
		default:
			positional = append(positional, a)
		}
	}
	if len(positional) != 2 || positional[0] == "" || positional[1] == "" {
		fmt.Fprint(stderr, usageLine)
		return 2
	}
	if !slices.Contains(config.TokenScopes, scope) {
		fmt.Fprintf(stderr, "--scope must be full, intent or connector (got %q)\n", scope)
		return 2
	}
	token, err := newTokenValue()
	if err != nil {
		fmt.Fprintf(stderr, "cannot read random bytes: %v\n", err)
		return 1
	}
	entry, _ := json.Marshal(struct {
		ID       string `json:"id"`
		Identity string `json:"identity"`
		SHA256   string `json:"sha256"`
		Scope    string `json:"scope"`
	}{positional[0], positional[1], server.HashToken(token), scope})
	fmt.Fprintln(stderr, "Copy the token into the app now. It is not stored anywhere and is shown once.")
	fmt.Fprintf(stdout, "token: %s\n", token)
	fmt.Fprintf(stdout, "config entry: %s\n", entry)
	return 0
}

// newTokenValue returns a new bearer token: 256 random bits, base64url without padding.
func newTokenValue() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// revokeTokenCommand adds a token id to the revoked-token list in the state directory, then signals
// a running gateway to reload it (SIGHUP). The token's open connections close, and its next request
// is refused. With no running gateway the list is read at the next start.
func revokeTokenCommand(configPath string, args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] == "" {
		fmt.Fprint(stderr, "Usage: acpcode-gateway --config <file> revoke-token <device-id>\n")
		return 2
	}
	id := args[0]
	cfg, err := config.Load(configPath)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	known := false
	for _, t := range cfg.Tokens {
		known = known || t.ID == id
	}
	if !known {
		fmt.Fprintf(stderr, "no token with id %q in %s\n", id, configPath)
		return 1
	}
	ids, err := server.ReadRevokedTokens(cfg.StateDir)
	if err != nil {
		fmt.Fprintf(stderr, "cannot read the revoked-token list: %v\n", err)
		return 1
	}
	if !slices.Contains(ids, id) {
		ids = append(ids, id)
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		fmt.Fprintf(stderr, "cannot create the state directory: %v\n", err)
		return 1
	}
	if err := server.WriteRevokedTokens(cfg.StateDir, ids); err != nil {
		fmt.Fprintf(stderr, "cannot write the revoked-token list: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Revoked token %q. Its open connections close and its next request is refused.\n", id)
	if pid, ok := runningGateway(cfg.StateDir); ok {
		if err := syscall.Kill(pid, syscall.SIGHUP); err == nil {
			fmt.Fprintf(stdout, "Told the running gateway (pid %d) to reload the list.\n", pid)
			return 0
		}
	}
	fmt.Fprintln(stdout, "No running gateway was told. It reads the list at its next start, or on SIGHUP.")
	return 0
}

// runningGateway reads the pid file and reports the pid when that process is alive.
func runningGateway(stateDir string) (int, bool) {
	data, err := os.ReadFile(filepath.Join(stateDir, pidFileName))
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 1 {
		return 0, false
	}
	return pid, syscall.Kill(pid, 0) == nil
}

// runnerLine is one runner in the --dry-run summary: its command and environment names, never values.
type runnerLine struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	ShellOf        string   `json:"shellOf,omitempty"` // the agent this runner is the shell variant of (simplify 5)
	Kind           string   `json:"kind"`              // the runner's own block kind (D-167)
	Command        string   `json:"command"`
	EnvPassthrough []string `json:"envPassthrough"`
	Image          string   `json:"image,omitempty"`
}

func runnerLines(cfg *config.Config) []runnerLine {
	out := []runnerLine{}
	for _, r := range cfg.Runners {
		out = append(out, runnerLine{ID: r.ID, Name: r.Name, ShellOf: cfg.ShellOf(r.ID), Kind: r.Runner.Kind, Command: strings.Join(r.Command, " "), EnvPassthrough: append([]string{}, r.EnvPassthrough...), Image: r.Image})
	}
	return out
}

// mappingUsage is the help for `mcp-server mapping`.
const mappingUsage = "Usage: acpcode-gateway --config <file> mcp-server mapping put <id> < mapping.json\n" +
	"       acpcode-gateway --config <file> mcp-server mapping delete <id>\n"

// maxMappingInput bounds the mapping read on stdin: the largest mapping the parser accepts.
const maxMappingInput = 64 * 1024

// mappingCommand is `mcp-server mapping put <id>` (mapping read from stdin) and `mapping delete <id>`.
// A mapping says which tool gives which record (D-145). It is stored under <stateDir>/productivity/
// mappings and checked by the same parser the gateway uses. Its text is never printed.
func mappingCommand(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mapping", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	configPath := fs.String("config", "", "config file")
	if err := fs.Parse(args); err != nil || *configPath == "" || fs.NArg() == 0 {
		fmt.Fprint(stderr, mappingUsage)
		return 2
	}
	rest := fs.Args()
	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	dir := mapping.Dir(cfg.StateDir)
	logger := audit.New(stderr)
	switch {
	case rest[0] == "put" && len(rest) == 2:
		data, err := io.ReadAll(io.LimitReader(stdin, maxMappingInput+1))
		if err != nil || len(data) > maxMappingInput {
			fmt.Fprintln(stderr, "the mapping on stdin is larger than 64 KiB or cannot be read")
			return 1
		}
		if err := mapping.Save(dir, rest[1], data); err != nil {
			fmt.Fprintln(stderr, err.Error())
			return 1
		}
		m, err := mapping.Parse(data)
		if err != nil {
			fmt.Fprintln(stderr, err.Error())
			return 1
		}
		logger.Log("mapping_put", audit.Fields{Reason: "id=" + rest[1]})
		return printJSON(stdout, stderr, map[string]any{
			"serverId": rest[1],
			"events":   m.Events != nil,
			"tasks":    m.Tasks != nil,
			"messages": m.Messages != nil,
			"writes":   slices.Sorted(maps.Keys(m.Writes)),
		})
	case rest[0] == "delete" && len(rest) == 2:
		if err := mapping.Delete(dir, rest[1]); err != nil {
			fmt.Fprintln(stderr, err.Error())
			return 1
		}
		logger.Log("mapping_deleted", audit.Fields{Reason: "id=" + rest[1]})
		return printJSON(stdout, stderr, map[string]string{"deleted": rest[1]})
	}
	fmt.Fprint(stderr, mappingUsage)
	return 2
}
