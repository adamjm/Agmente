package setup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/ompmodel"
	"acpcode/gateway/internal/store"
)

// Options are the flags of `setup`. A zero value means "not given": the question is asked.
type Options struct {
	Config        string   // the config file; "" is the default path
	Projects      string   // --projects
	Agents        []string // --agents, nil when not given
	ClaudeSecrets string   // --claude-secrets
	BobSecrets    string   // --bob-secrets: the file with BOB_API_KEY
	KeyFile       string   // --assistant-secrets: the file with the model's key
	ModelURL      string   // --model-url
	Model         string   // --model
	ModelKeyEnv   string   // --model-key-env
	Address       string   // --address
	LoginItem     string   // --login-item yes|no, "" when not given
	DryRun        bool     // --dry-run: show what would be written, write nothing
	Yes           bool     // --yes: write without the final question
	// Fault, when set, is called before each write and may fail it. Tests use it to stop a run at
	// every write and check that the old file still works. Nothing sets it in a real run.
	Fault func(step string) error
}

// Run is `setup` (simplify-build-plan 2.4). It returns the exit code: 0 done or nothing to do,
// 1 refused or stopped, 2 bad usage.
func Run(env Env, opts Options, in io.Reader, out, errOut io.Writer) int {
	ask := newAsker(in, out)
	err := setupFlow(env, opts, ask, out)
	if err == nil {
		return 0
	}
	var ue *usageError
	var re *refusal
	switch {
	case errors.As(err, &ue):
		fmt.Fprintln(errOut, ue.msg)
		return 2
	case errors.As(err, &re):
		for _, line := range re.lines {
			fmt.Fprintln(errOut, line)
		}
		return 1
	case errors.Is(err, errNoAnswer):
		fmt.Fprintln(errOut, "Setup needs an answer it did not get, and nothing was changed. Run it in a terminal, or give the answers as flags with --yes.")
		return 1
	default:
		fmt.Fprintln(errOut, err.Error())
		return 1
	}
}

// configPath is the file setup works on: the one given, else ~/.acpcode/config.json.
func configPath(opt, home string) (string, error) {
	if opt != "" {
		return filepath.Abs(opt)
	}
	if home == "" {
		return "", refuse("cannot find your home folder: give the config file with --config")
	}
	return filepath.Join(home, ".acpcode", "config.json"), nil
}

// command is what a person types to run the gateway with this config file. The default file needs
// no --config.
func command(target, home string) string {
	def := filepath.Join(home, ".acpcode", "config.json")
	if real, err := filepath.EvalSymlinks(def); err == nil {
		def = real
	}
	if real, err := filepath.EvalSymlinks(target); err == nil {
		target = real
	}
	if target == def {
		return "acpcode-gateway"
	}
	return "acpcode-gateway --config " + shellWord(target)
}

// shellWord is a path as a person pastes it into a shell.
func shellWord(path string) string {
	if strings.ContainsAny(path, " '\"$&;()<>|*?`\\") {
		return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
	}
	return path
}

// openState says what is wrong when others can read the state folder: the gateway then opens no
// pairing socket (internal/control). Older guides had people make the folder by hand. "" when it is
// private or not there.
func openState(dir string) string {
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm()&0o077 == 0 {
		return ""
	}
	return fmt.Sprintf("Other users can read the state folder %s, so pair cannot work. Run chmod 700 %s", dir, shellWord(dir))
}

// locateConfig returns the real path of the config file, its bytes when it exists, and its mode.
func locateConfig(path string) (target string, data []byte, mode fs.FileMode, existed bool, err error) {
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return path, nil, 0o600, false, nil
	}
	target, data, mode, err = readConfig(path)
	if err != nil {
		return "", nil, 0, false, err
	}
	return target, data, mode, true, nil
}

// setupFlow decides between the two ways in: a new config (for a new machine, or to run again) and a
// conversion of a version 1 file. Nothing is written until the person has seen the change.
func setupFlow(env Env, opts Options, ask *asker, out io.Writer) error {
	home := env.Getenv("HOME")
	path, err := configPath(opts.Config, home)
	if err != nil {
		return err
	}
	target, old, mode, existed, err := locateConfig(path)
	if err != nil {
		return err
	}
	// Run again with --yes, the values the file holds are the answers. A new file is never guessed.
	ask.defaults = opts.Yes && existed
	p := plan{target: target, mode: mode, seen: map[string][]byte{}}
	if err := p.see(target); err != nil {
		return err
	}
	var raw *jsonv.Value
	if existed {
		p.oldBytes = old
		p.seen[target] = old
		if raw, err = jsonv.Parse(old); err != nil {
			return refuse("%s is not valid JSON: %v", target, err)
		}
	}
	if existed && fileVersionOf(raw) == 1 {
		err = convertFlow(env, opts, ask, out, &p, raw, home)
	} else {
		err = newFlow(env, opts, ask, out, &p, existed, home)
	}
	if err != nil {
		return err
	}
	return finish(env, opts, ask, out, p, home)
}

// finish shows the new file and what else will be written, asks, and writes. It is the last step of
// both flows. The file holds no key: only paths, addresses and names.
func finish(env Env, opts Options, ask *asker, out io.Writer, p plan, home string) error {
	same := p.oldBytes != nil && bytes.Equal(p.oldBytes, p.newConfig)
	if same && p.devices == nil && p.programs == nil && p.settings == nil && p.workspace == "" && p.loginPath == "" {
		fmt.Fprintf(out, "\nNothing to change: %s already says this.\n", p.target)
		if open := openState(p.stateDir); open != "" {
			fmt.Fprintln(out, open)
		}
		return nil
	}
	if same {
		fmt.Fprintf(out, "\nThe config file does not change. It reads:\n\n%s\n", p.newConfig)
	} else {
		fmt.Fprintf(out, "\nThe new config file, %s:\n\n%s\n", p.target, p.newConfig)
	}
	fmt.Fprintln(out, "Setup will write:")
	if !same {
		fmt.Fprintf(out, "  %s\n", p.target)
		if p.oldBytes != nil {
			fmt.Fprintln(out, "    (a copy of the old file is kept beside it)")
		}
	}
	if p.devices != nil {
		fmt.Fprintf(out, "  %s  (the phones that may connect)\n", filepath.Join(p.stateDir, "devices.json"))
	}
	if p.programs != nil {
		fmt.Fprintf(out, "  %s  (where each program is)\n", filepath.Join(p.stateDir, "programs.json"))
	}
	if p.settings != nil {
		fmt.Fprintf(out, "  %s  (the assistant's model)\n", ompmodel.Dir(p.stateDir))
	}
	if p.workspace != "" {
		fmt.Fprintf(out, "  %s  (the assistant's folder)\n", p.workspace)
	}
	if p.loginPath != "" {
		fmt.Fprintf(out, "  %s  (start at login)\n", p.loginPath)
	}
	if opts.DryRun {
		fmt.Fprintln(out, "\nDry run: nothing was written.")
		return nil
	}
	if !opts.Yes {
		yes, err := ask.yesNo("Write these files?", true)
		if err != nil {
			return err
		}
		if !yes {
			return refuse("Not changed: you chose not to write the files.")
		}
	}
	backup, err := commit(p, env.Now(), opts.Fault)
	if err != nil {
		return err
	}
	if same {
		fmt.Fprintln(out, "Written.")
	} else {
		fmt.Fprintf(out, "Written: %s.\n", p.target)
	}
	if backup != "" {
		fmt.Fprintf(out, "The old file is kept at %s.\n", backup)
	}
	if open := openState(p.stateDir); open != "" {
		fmt.Fprintln(out, open)
	}
	run := command(p.target, home)
	if p.loginPath != "" {
		fmt.Fprintf(out, "The gateway will start when you log in. To start it now, run this (setup did not run it):\n  launchctl bootstrap gui/%d %s\n", os.Getuid(), p.loginPath)
	}
	if pid, ok := RunningGateway(p.stateDir); ok {
		fmt.Fprintf(out, "A gateway is running (process %d) with the old settings. Stop it and start it again to use the new ones; setup did not restart it.\n", pid)
	} else if p.loginPath == "" {
		fmt.Fprintf(out, "Start the gateway with: %s\n", run)
	}
	fmt.Fprintf(out, "Then check the setup with: %s doctor\n", run)
	return nil
}

// cannotConvert heads the reasons a conversion stops, so that none of them reads like one more note.
func cannotConvert(err error) error {
	var re *refusal
	if !errors.As(err, &re) {
		return err
	}
	return &refusal{append([]string{"Setup cannot convert this file. Nothing was changed."}, re.lines...)}
}

// refusalOfConfig turns the config package's errors into a refusal, one line each.
func refusalOfConfig(err error) error {
	var ce *config.Error
	if errors.As(err, &ce) {
		return &refusal{ce.Errors}
	}
	return refuse("%v", err)
}

// review reads the planned file the way the gateway will, before anything is written: the loader's
// own rules, against the real folders, and then what the gateway checks at its start against the
// projects it already holds.
func review(p *plan) (*config.Config, error) {
	cfg, err := config.Check(p.newConfig, p.target, p.programs)
	if err != nil {
		return nil, refusalOfConfig(err)
	}
	p.stateDir = cfg.StateDir
	for _, root := range cfg.Roots {
		if overlaps(root, cfg.StateDir) {
			return nil, refuse("the state folder %s and the projects folder %s overlap; move one of them", cfg.StateDir, root)
		}
	}
	return cfg, checkStored(cfg)
}

// checkStored refuses a file the gateway would not start with, because a project it already holds
// uses an agent or a workspace folder the file no longer has. The database is only read.
func checkStored(cfg *config.Config) error {
	projects, err := store.PeekProjects(filepath.Join(cfg.StateDir, "gateway.db"))
	if err != nil {
		return refuse("cannot read the gateway's database in %s: %v", cfg.StateDir, err)
	}
	pc := cfg.Productivity
	for _, p := range projects {
		if p.Runner != "" {
			if _, ok := cfg.Agent(p.Runner); !ok {
				return refuse("the project at %s uses the agent %s: keep %s in the list of agents, or the gateway will not start", p.Path, p.Runner, p.Runner)
			}
		}
		if pc == nil {
			continue
		}
		if p.Kind == store.KindProductivity {
			if p.Path != pc.Workspace {
				return refuse("the assistant's folder is %s and cannot move to %s. Keep your projects folder as it was, or set advanced.productivity.workspace to %s", p.Path, pc.Workspace, p.Path)
			}
		} else if overlaps(p.Path, pc.Workspace) {
			return refuse("the project at %s overlaps the assistant's workspace folder %s. Remove that project, or set advanced.productivity.workspace to another folder", p.Path, pc.Workspace)
		}
	}
	return nil
}

// convertFlow converts a version 1 file (2.4, "old file present"): the same agents, folders, ports
// and phones, in the short format. It asks only what the old file cannot say.
func convertFlow(env Env, opts Options, ask *asker, out io.Writer, p *plan, raw *jsonv.Value, home string) error {
	cfg, err := config.Validate(raw)
	if err != nil {
		return cannotConvert(refusalOfConfig(err))
	}
	fmt.Fprintf(out, "%s is in the old format. Setup will convert it to the short format.\n", p.target)
	fmt.Fprintln(out, "The agents, folders, ports and limits stay as they are. A copy of the old file is kept.")

	options := config.ConvertOptions{ConfigPath: p.target, Created: env.Now().UTC().Format(time.RFC3339), ProgramPaths: map[string]string{}}
	for name := range installHint {
		if path, err := findProgram(env, name); err == nil {
			options.ProgramPaths[name] = path
		}
	}
	for _, name := range []string{"container", "podman"} {
		if path, err := env.LookPath(name); err == nil {
			options.ProgramPaths[name] = path
		}
	}
	trust := raw.Get("trustProxy")
	trusted := !trust.IsNull() && trust.Kind == jsonv.Bool && trust.B
	if trusted || opts.Address != "" { // without a proxy an address could only be refused
		if options.Address, err = askAddress(ask, opts, "", trusted); err != nil {
			return err
		}
	}
	// The sandbox opens the assistant's model server, so the file must name it. Its settings stay
	// where the person put them.
	saved := false
	if _, ok := cfg.Agent("assistant"); ok {
		var s ompmodel.Settings
		if s, saved, err = ompmodel.Load(cfg.StateDir); err != nil {
			return refuse("the saved model settings cannot be read: %v", err)
		}
		if saved {
			options.ModelURL = s.BaseURL
		} else {
			given := opts.ModelURL
			if given == "" {
				if given, err = ask.ask("The assistant has its own model settings, which stay as they are. Which server do they use? Type its address, such as http://localhost:8000/v1", "", func(s string) error {
					_, err := parseModelURL(env, s)
					return err
				}); err != nil {
					return err
				}
			}
			addr, err := parseModelURL(env, given)
			if err != nil {
				return refuse("the model server address: %v", err)
			}
			options.ModelURL = addr.base
		}
	}
	var unused []string
	for _, f := range []struct {
		name  string
		given bool
	}{
		{"--projects", opts.Projects != ""}, {"--agents", opts.Agents != nil}, {"--claude-secrets", opts.ClaudeSecrets != ""},
		{"--bob-secrets", opts.BobSecrets != ""}, {"--assistant-secrets", opts.KeyFile != ""}, {"--model", opts.Model != ""},
		{"--model-key-env", opts.ModelKeyEnv != ""}, {"--model-url", opts.ModelURL != "" && saved},
	} {
		if f.given {
			unused = append(unused, f.name)
		}
	}
	if len(unused) > 0 {
		fmt.Fprintf(out, "Not used while converting: %s. Run setup again afterwards to change these.\n", strings.Join(unused, ", "))
	}

	// The devices already paired are read by the conversion: they must not change under it.
	if err := p.see(filepath.Join(cfg.StateDir, "devices.json")); err != nil {
		return err
	}
	conv, err := config.Convert(p.oldBytes, options)
	if err != nil {
		return cannotConvert(refusalOfConfig(err))
	}
	p.newConfig, p.devices, p.programs = conv.Config, conv.Devices, conv.Programs
	checked, err := review(p)
	if err != nil {
		return cannotConvert(err)
	}
	if len(conv.Notes) > 0 {
		fmt.Fprintln(out, "\nThese things change:")
		for _, n := range conv.Notes {
			fmt.Fprintf(out, "  - %s\n", n)
		}
	}
	return addLogin(env, opts, ask, out, p, checked, home)
}

// newFlow writes a config for a new machine, or runs setup again on a short file. Run again, the
// values in the file are the defaults, and everything setup does not ask about stays as it is.
func newFlow(env Env, opts Options, ask *asker, out io.Writer, p *plan, existed bool, home string) error {
	doc := jsonv.Obj()
	stateDir := filepath.Join(filepath.Dir(p.target), "state")
	if existed {
		// The file is read as it is, not loaded: setup is also how a file that does not load is
		// mended (a program or a secrets file that moved, a hand-written file with no programs yet).
		doc, _ = jsonv.Parse(p.oldBytes)
		if doc.Kind != jsonv.Object || fileVersionOf(doc) != 2 {
			return refuse("%s is not a config this setup knows. Fix it, or move it away and run setup again", p.target)
		}
		if moved := stringAt(doc.Get("advanced"), "stateDir"); moved != "" {
			stateDir = moved
		}
	}
	was := doc.Get("agents") // the entries the file has, nil for a new one
	// Older guides put the file in ~/acpcode. A bare setup would start a second, empty setup beside it.
	if other := filepath.Join(home, "acpcode", "config.json"); !existed && opts.Config == "" && home != "" {
		if _, err := os.Stat(other); err == nil {
			fmt.Fprintf(out, "There is already a config at %s. To convert that one, stop here (Ctrl-C) and run: acpcode-gateway setup --config %s\n", other, shellWord(other))
		}
	}

	projects, err := askProjects(ask, opts, home, stringAt(doc, "projects"))
	if err != nil {
		return err
	}
	roots := []string{projects}
	if more := doc.Get("advanced").Get("moreProjects"); more != nil && more.Kind == jsonv.Array {
		for _, m := range more.Arr {
			if r, ok := m.StringValue(); ok {
				roots = append(roots, r)
			}
		}
	}

	progsFile := filepath.Join(stateDir, "programs.json")
	if err := p.see(progsFile); err != nil {
		return err
	}
	stored := storedPrograms(p.seen[progsFile])
	choices := detectAgents(env, stored, doc)
	printChoices(out, choices)
	if !anyFound(choices) {
		return refuse("No agent is installed on this Mac, so there is nothing for the gateway to run. Install one of them as shown above, then run setup again.")
	}
	var current []string
	if was != nil {
		current = was.Keys
	}
	agents, err := askAgents(ask, opts, choices, current)
	if err != nil {
		return err
	}

	var unused []string
	for _, f := range []struct {
		name, agent string
		given       bool
	}{
		{"--claude-secrets", "claude", opts.ClaudeSecrets != ""}, {"--bob-secrets", "bob", opts.BobSecrets != ""},
		{"--assistant-secrets", "assistant", opts.KeyFile != ""}, {"--model-url", "assistant", opts.ModelURL != ""},
		{"--model", "assistant", opts.Model != ""}, {"--model-key-env", "assistant", opts.ModelKeyEnv != ""},
	} {
		if f.given && !slices.Contains(agents, f.agent) {
			unused = append(unused, f.name)
		}
	}
	if len(unused) > 0 {
		fmt.Fprintf(out, "Not used, because its agent was not chosen: %s.\n", strings.Join(unused, ", "))
	}

	entries := jsonv.Obj()
	var settings *ompmodel.Settings
	sandboxed := false
	for _, id := range agents {
		entry := was.Get(id)
		if entry == nil {
			entry = jsonv.Obj()
		}
		entries.Set(id, entry)
		sandboxed = sandboxed || entry.Get("isolation").IsNull()
		switch id {
		case "claude", "bob":
			if err := askAgentSecrets(ask, opts, id, entry, roots, home); err != nil {
				return err
			}
		case "assistant":
			if settings, err = askModel(env, ask, opts, out, entry, was.Get(id) != nil, stateDir, roots, home); err != nil {
				return err
			}
		}
	}
	if sandboxed {
		if _, err := locate(env, stored, "srt"); err != nil {
			return refuse("The sandbox program is missing: %s. Then run setup again.", installHint["srt"])
		}
	}
	address, err := askAddress(ask, opts, stringAt(doc, "address"), false)
	if err != nil {
		return err
	}
	if p.newConfig, err = editConfig(doc, projects, address, entries); err != nil {
		return err
	}
	g := guard{home: home, roots: roots, state: stateDir}
	if p.programs, err = programsText(env, g, stored, programNames(env, stored, entries, sandboxed)); err != nil {
		return err
	}
	p.settings = settings
	checked, err := review(p)
	if err != nil {
		return err
	}
	if pc := checked.Productivity; pc != nil {
		if _, err := os.Stat(pc.Workspace); errors.Is(err, fs.ErrNotExist) {
			p.workspace = pc.Workspace
		}
	}
	// What would be written with the bytes it already holds is left alone.
	if bytes.Equal(p.programs, p.seen[progsFile]) {
		p.programs = nil
	}
	if p.settings != nil && savedAs(stateDir, *p.settings) {
		p.settings = nil
	}
	return addLogin(env, opts, ask, out, p, checked, home)
}

// savedAs reports whether the saved model files already hold exactly these settings.
func savedAs(stateDir string, s ompmodel.Settings) bool {
	models, cfg, err := ompmodel.Render(s)
	if err != nil {
		return false
	}
	haveModels, merr := os.ReadFile(filepath.Join(ompmodel.Dir(stateDir), ompmodel.ModelsFile))
	haveConfig, cerr := os.ReadFile(filepath.Join(ompmodel.Dir(stateDir), ompmodel.ConfigFile))
	return merr == nil && cerr == nil && bytes.Equal(models, haveModels) && bytes.Equal(cfg, haveConfig)
}

// stringAt is a string member of an object, "" when it is missing or not a string.
func stringAt(v *jsonv.Value, key string) string {
	s, _ := v.Get(key).StringValue()
	return s
}

// anyFound reports whether at least one agent could be used.
func anyFound(choices []agentChoice) bool {
	return slices.ContainsFunc(choices, func(c agentChoice) bool { return c.path != "" })
}

// askProjects asks for the folder that holds the projects. The default is the one in the file, else
// ~/Projects when that exists.
func askProjects(ask *asker, opts Options, home, current string) (string, error) {
	if opts.Projects != "" {
		p := expandHome(opts.Projects, home)
		if err := checkProjects(p, home); err != nil {
			return "", refuse("--projects: %v", err)
		}
		return p, nil
	}
	def := current
	if def == "" && home != "" {
		if info, err := os.Stat(filepath.Join(home, "Projects")); err == nil && info.IsDir() {
			def = filepath.Join(home, "Projects")
		}
	}
	ans, err := ask.ask("Which folder holds your projects? Type the full path, such as ~/Projects", def, func(s string) error {
		return checkProjects(expandHome(s, home), home)
	})
	if err != nil {
		return "", err
	}
	return expandHome(ans, home), nil
}

// askAgents asks which installed agents to use. The default is the ones found, or the ones in the
// file. Naming an agent that is not installed is asked again, with the reason.
func askAgents(ask *asker, opts Options, choices []agentChoice, current []string) ([]string, error) {
	var usable, known []string
	for _, c := range choices {
		known = append(known, c.id)
		if c.path != "" {
			usable = append(usable, c.id)
		}
	}
	check := func(list []string) error {
		if len(list) == 0 {
			return errors.New("name at least one agent")
		}
		for _, id := range list {
			c, ok := choiceOf(choices, id)
			if !ok {
				return fmt.Errorf("%s is not an agent the gateway knows: use %s", id, strings.Join(known, ", "))
			}
			if c.path == "" {
				return fmt.Errorf("%s is not installed: %s", id, c.why)
			}
		}
		return nil
	}
	if opts.Agents != nil {
		if err := check(opts.Agents); err != nil {
			return nil, refuse("--agents: %v", err)
		}
		return opts.Agents, nil
	}
	def := usable
	if len(current) > 0 {
		def = current // an agent of the file that cannot be found is named, not dropped in silence
	}
	ans, err := ask.ask("Which agents should the gateway use? Type the names, separated by commas", strings.Join(def, ","), func(s string) error {
		return check(splitList(s))
	})
	if err != nil {
		return nil, err
	}
	return splitList(ans), nil
}

// splitList reads "a, b,a" as [a b], in order, without repeats.
func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part != "" && !slices.Contains(out, part) {
			out = append(out, part)
		}
	}
	return out
}

func choiceOf(choices []agentChoice, id string) (agentChoice, bool) {
	for _, c := range choices {
		if c.id == id {
			return c, true
		}
	}
	return agentChoice{}, false
}

// optional asks a question that may stay unanswered: when the input ends, the default stands.
func optional(ask *asker, question, def string, check func(string) error) (string, error) {
	ans, err := ask.ask(question, def, check)
	if errors.Is(err, errNoAnswer) {
		return def, nil
	}
	return ans, err
}

// askAgentSecrets asks for the file that holds an agent's key or settings, and checks it without
// keeping a value. Claude Code needs one. Bob needs one only when the gateway is not started from a
// shell that has the key.
func askAgentSecrets(ask *asker, opts Options, id string, entry *jsonv.Value, roots []string, home string) error {
	name, flag, given := "ANTHROPIC_AUTH_TOKEN", "--claude-secrets", opts.ClaudeSecrets
	question := "Where is the file with Claude's settings? It holds NAME=value lines, with the token under ANTHROPIC_AUTH_TOKEN. Type its path; never type the token itself"
	if id == "bob" {
		name, flag, given = "BOB_API_KEY", "--bob-secrets", opts.BobSecrets
		question = "Bob needs BOB_API_KEY. Type the path of a private file that holds the line BOB_API_KEY=..., never the key itself. Leave empty if the shell that starts the gateway has the key"
	}
	check := func(s string) error {
		if s == "" && id == "bob" {
			return nil
		}
		return checkSecrets(expandHome(s, home), roots, name)
	}
	path := stringAt(entry, "secrets")
	switch {
	case given != "":
		if err := check(given); err != nil {
			return refuse("%s: %v", flag, err)
		}
		path = given
	case id == "bob":
		var err error
		if path, err = optional(ask, question, path, check); err != nil {
			return err
		}
	default:
		var err error
		if path, err = ask.ask(question, path, check); err != nil {
			return err
		}
	}
	if path != "" {
		entry.Set("secrets", jsonv.Str(expandHome(path, home)))
	}
	return nil
}

// askModel asks for the assistant's model server, the model and, when the server needs a key, the
// name of its variable and the file that holds it. It sets the entry's model and secrets, and
// returns the settings to save, or nil to leave the assistant's own settings alone.
func askModel(env Env, ask *asker, opts Options, out io.Writer, entry *jsonv.Value, inFile bool, stateDir string, roots []string, home string) (*ompmodel.Settings, error) {
	saved, hasSaved, err := ompmodel.Load(stateDir)
	if err != nil {
		return nil, refuse("the saved model settings cannot be read: %v", err)
	}
	// Refused without being repeated: what was typed may be the key itself.
	if k := opts.ModelKeyEnv; k != "" && k != "none" && !envNamePattern.MatchString(k) {
		return nil, refuse("--model-key-env takes the name of the variable that holds the key, such as OPENAI_API_KEY, never the key itself")
	}
	current := stringAt(entry, "model")
	url := opts.ModelURL
	if url == "" {
		if url, err = ask.ask("The assistant needs a model. Address of its model server (OpenAI compatible), such as http://localhost:8000/v1", current, func(s string) error {
			_, err := parseModelURL(env, s)
			return err
		}); err != nil {
			return nil, err
		}
	} else if _, err := parseModelURL(env, url); err != nil {
		return nil, refuse("--model-url: %v", err)
	}
	// A converted file has no settings of setup's: the person wrote their own, and they stay.
	if inFile && !hasSaved && url == current && opts.Model == "" && opts.ModelKeyEnv == "" {
		fmt.Fprintln(out, "The assistant keeps the model settings in its own folder. To have setup write them, give --model <name>.")
		if opts.KeyFile != "" {
			entry.Set("secrets", jsonv.Str(expandHome(opts.KeyFile, home)))
		}
		return nil, nil
	}

	keyEnv := opts.ModelKeyEnv
	switch {
	case keyEnv != "":
	case opts.ModelURL != "": // a script: what was saved, without a question
		keyEnv = saved.KeyEnv
	default:
		question := "If the model server needs a key, type the name of the variable that holds it, such as OPENAI_API_KEY (the name, never the key). Leave empty if it needs none"
		if saved.KeyEnv != "" {
			question = "Name of the variable that holds the model's key, or none"
		}
		if keyEnv, err = optional(ask, question, saved.KeyEnv, func(s string) error {
			if s != "" && s != "none" && !envNamePattern.MatchString(s) {
				return errors.New("that is not a variable name, such as OPENAI_API_KEY: type the name, never the key") // not repeated: it may be the key
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	if keyEnv == "none" {
		keyEnv = ""
	}

	key := ""
	if keyEnv != "" {
		file := stringAt(entry, "secrets")
		check := func(s string) error {
			if s == "" {
				return nil
			}
			return checkSecrets(expandHome(s, home), roots, keyEnv)
		}
		if opts.KeyFile != "" {
			if err := check(opts.KeyFile); err != nil {
				return nil, refuse("--assistant-secrets: %v", err)
			}
			file = opts.KeyFile
		} else if file, err = optional(ask, fmt.Sprintf("Type the path of a private file that holds the line %s=..., never the key itself. Leave empty if the shell that starts the gateway has the key", keyEnv), file, check); err != nil {
			return nil, err
		}
		if file != "" {
			file = expandHome(file, home)
			entry.Set("secrets", jsonv.Str(file))
		}
		if key = env.Getenv(keyEnv); key == "" {
			key = secretValue(file, keyEnv)
		}
	}

	model := opts.Model
	if model == "" {
		addr, _ := parseModelURL(env, url) // checked above
		ids, ferr := fetchModels(context.Background(), env, addr.fetch, key)
		def := saved.Default
		switch {
		case ferr == nil && len(ids) > 1:
			if !slices.Contains(ids, def) {
				def = ids[0]
			}
			shown := ids[:min(len(ids), 40)]
			fmt.Fprintf(out, "The server's models: %s\n", quoteList(shown))
			if more := len(ids) - len(shown); more > 0 {
				fmt.Fprintf(out, "and %d more\n", more)
			}
			if model, err = ask.ask(fmt.Sprintf("The server lists %d models. Which one should the assistant use? Type its name", len(ids)), def, func(s string) error {
				if !slices.Contains(ids, s) {
					return fmt.Errorf("%s is not on the list: %s", s, quoteList(ids))
				}
				return nil
			}); err != nil {
				return nil, err
			}
		case ferr != nil:
			if p := urlPath(addr.fetch); p == "" || p == "/" {
				fmt.Fprintf(out, "The address has no path: many servers need %s/v1. To change it, stop here (Ctrl-C) and run setup again.\n", addr.fetch)
			}
			if model, err = ask.ask(fmt.Sprintf("The model list could not be read (%v). Type the model's name as the server knows it", ferr), def, func(s string) error {
				if s == "" {
					return errors.New("type the model's name")
				}
				return nil
			}); err != nil {
				return nil, err
			}
		}
	}
	res, err := modelStep(context.Background(), env, modelInput{URL: url, Model: model, KeyEnv: keyEnv, Key: key})
	if err != nil {
		return nil, err
	}
	for _, w := range res.warnings {
		fmt.Fprintf(out, "Note: %s\n", w)
	}
	// The sandbox opens the server the config names, so it is written as the agent will call it.
	entry.Set("model", jsonv.Str(res.settings.BaseURL))
	return &res.settings, nil
}

// secretValue is one value of a secrets file, to send with a request. It is never shown or stored.
func secretValue(path, name string) string {
	if path == "" {
		return ""
	}
	secrets, err := config.ReadSecretsFile(path)
	if err != nil {
		return ""
	}
	for _, s := range secrets {
		if s.Name == name {
			return s.Value
		}
	}
	return ""
}

// askAddress asks for the address phones use: host or host:port, or nothing. When required, an empty
// answer asks again, with the reason.
func askAddress(ask *asker, opts Options, current string, required bool) (string, error) {
	if opts.Address != "" {
		if err := checkAddress(opts.Address); err != nil {
			return "", refuse("--address: %v", err)
		}
		return opts.Address, nil
	}
	check := func(s string) error {
		if s == "" {
			if required {
				return errors.New("an address is needed here")
			}
			return nil
		}
		return checkAddress(s)
	}
	if required {
		return ask.ask("The address your phone uses to reach this Mac, such as gateway.example.com:8443. It is needed: the old file has a proxy in front of the gateway", current, check)
	}
	// An optional question takes its default when the input ends: no address is the safe one.
	return optional(ask, "The address your phone will use to reach this Mac, such as gateway.example.com:8443. Leave empty if you have not set one up", current, check)
}

// printChoices shows each agent and whether it can be used, in plain words.
func printChoices(out io.Writer, choices []agentChoice) {
	fmt.Fprintln(out, "Coding agents the gateway can run:")
	for _, c := range choices {
		if c.path != "" {
			fmt.Fprintf(out, "  %-10s %s (%s)\n", c.id, c.name, c.path)
		} else {
			fmt.Fprintf(out, "  %-10s %s: not installed here. To add it, %s\n", c.id, c.name, c.why)
		}
	}
}
