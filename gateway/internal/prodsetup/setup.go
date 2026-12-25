package prodsetup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/ompmodel"
	"acpcode/gateway/internal/store"
)

var (
	clockPattern   = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
	hoursPattern   = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]-([01][0-9]|2[0-3]):[0-5][0-9]$`)
	runnerIDRegexp = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	proxyPortRange = []int{8790, 8791, 8792, 8793, 8794, 8795, 8796, 8797, 8798, 8799}
)

// timing is the checked working day and early time.
type timing struct{ start, end, early string }

// turnOnInput is what setup has read and checked before it decides what to change.
type turnOnInput struct {
	target   string
	original []byte
	mode     fs.FileMode
	raw      *jsonv.Value
	cfg      *config.Config
	opts     Options
	tm       timing
}

// setup is `productivity setup` (section 3.1). It changes the config only after the person agrees.
func setup(env Env, cfgPath string, opts Options, out io.Writer) error {
	tm, err := checkOptions(opts)
	if err != nil {
		return err
	}
	target, original, mode, err := readConfig(cfgPath)
	if err != nil {
		return err
	}
	raw, err := jsonv.Parse(original)
	if err != nil {
		return refuse("%s is not valid JSON: %v", target, err)
	}
	cfg, err := config.Validate(raw)
	if err != nil {
		return refusalOf(err)
	}
	in := turnOnInput{target: target, original: original, mode: mode, raw: raw, cfg: cfg, opts: opts, tm: tm}
	if !raw.Get("productivity").IsNull() {
		return alreadyOn(env, cfgPath, in, out)
	}
	return turnOn(env, cfgPath, in, out)
}

// refusalOf turns the config's own errors into a refusal, one line each.
func refusalOf(err error) error {
	var ce *config.Error
	if errors.As(err, &ce) {
		return &refusal{ce.Errors}
	}
	return refuse("%v", err)
}

// checkOptions checks the flags' shape. A bad value is a usage error (exit 2).
func checkOptions(opts Options) (timing, error) {
	if opts.NoModel && opts.ModelURL != "" {
		return timing{}, usage("--no-model and --model-url cannot be used together")
	}
	if opts.Model != "" && opts.ModelURL == "" {
		return timing{}, usage("--model needs --model-url: the model and its server are saved together")
	}
	if opts.ModelKeyEnv != "" && !envNamePattern.MatchString(opts.ModelKeyEnv) {
		return timing{}, usage("--model-key-env must be an environment variable name, such as OMP_MODEL_KEY")
	}
	if opts.Model != "" {
		if clean, ok := cleanModelID(opts.Model); !ok || clean != opts.Model {
			return timing{}, usage("--model must be printable text of 1 to %d characters", maxModelID)
		}
	}
	if opts.ProxyPort < 0 || opts.ProxyPort > 65535 {
		return timing{}, usage("--proxy-port must be a port from 1 to 65535")
	}
	tm := timing{start: "09:00", end: "17:00", early: "08:00"}
	if opts.WorkingHours != "" {
		m := hoursPattern.FindStringSubmatch(opts.WorkingHours)
		if m == nil {
			return timing{}, usage("--working-hours must be HH:MM-HH:MM, for example 09:00-17:00")
		}
		if clockMinutes(opts.WorkingHours[:5]) >= clockMinutes(opts.WorkingHours[6:]) {
			return timing{}, usage("--working-hours must end after it starts")
		}
		tm.start, tm.end = opts.WorkingHours[:5], opts.WorkingHours[6:]
	}
	if opts.EarlyBefore != "" {
		if !clockPattern.MatchString(opts.EarlyBefore) {
			return timing{}, usage("--early-before must be HH:MM")
		}
		tm.early = opts.EarlyBefore
	}
	return tm, nil
}

// clockMinutes turns a checked HH:MM text into minutes after midnight.
func clockMinutes(s string) int {
	h, _ := strconv.Atoi(s[:2])
	m, _ := strconv.Atoi(s[3:5])
	return h*60 + m
}

// commitInput is one config change, ready to write: the bytes, the folder to make, the model
// settings to save and the file it replaces.
type commitInput struct {
	target   string
	original []byte
	mode     fs.FileMode
	stateDir string
	newBytes []byte
	folder   string
	settings *ompmodel.Settings
}

// commit writes a change (steps 7 and 8). Every failure removes the folder this call made and
// leaves the config as it was. The backup of the old file is kept beside it.
func commit(env Env, c commitInput, out io.Writer) error {
	created := false
	rollback := func() {
		if created {
			_ = os.Remove(c.folder) // only an empty folder goes
		}
	}
	if c.folder != "" {
		if _, err := os.Lstat(c.folder); errors.Is(err, fs.ErrNotExist) {
			if err := os.Mkdir(c.folder, 0o755); err != nil {
				return refuse("cannot create the workspace folder %s: %v", c.folder, err)
			}
			created = true
		}
	}
	checked, err := jsonv.Parse(c.newBytes)
	if err != nil {
		rollback()
		return refuse("cannot check the new config: %v", err)
	}
	if _, err := config.Validate(checked); err != nil {
		rollback()
		return refusalOf(err)
	}
	now := time.Now()
	if env.Now != nil {
		now = env.Now()
	}
	current, err := os.ReadFile(c.target)
	if err != nil || !bytes.Equal(current, c.original) {
		rollback()
		return refuse("%s changed while setup was running. Nothing was written; run it again", c.target)
	}
	backup, err := writeBackup(c.target, now, c.original)
	if err != nil {
		rollback()
		return refuse("cannot keep a backup of %s: %v", c.target, err)
	}
	if err := replaceFile(c.target, c.newBytes, c.mode); err != nil {
		rollback()
		return refuse("cannot write %s: %v. The file is unchanged; the backup is %s", c.target, err, backup)
	}
	// The settings come last: a config that could not be written must not leave a new model behind it.
	if c.settings != nil {
		if err := ompmodel.Save(c.stateDir, *c.settings); err != nil {
			if back := replaceFile(c.target, c.original, c.mode); back != nil {
				return refuse("cannot save the model settings: %v. The new config is in place; the old one is %s", err, backup)
			}
			rollback()
			return refuse("cannot save the model settings: %v. The config is as it was", err)
		}
	}
	fmt.Fprintf(out, "Written: %s. The old config is kept at %s.\n", c.target, backup)
	return nil
}

// writeBackup keeps the old bytes as <file>.backup-<UTC time>, with a numbered suffix when that name
// is taken (two changes in one second). A name that exists is never written over.
func writeBackup(target string, now time.Time, data []byte) (string, error) {
	base := backupPath(target, now)
	for i := 0; i < 100; i++ {
		name := base
		if i > 0 {
			name = fmt.Sprintf("%s-%d", base, i+1)
		}
		err := writeNew(name, data, 0o600)
		if err == nil {
			return name, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("no free backup name next to %s", target)
}

// alreadyOn is step 2: the block is there. With --model-url, the workspace runners get the model
// server's domain and the key variable where they lack them; nothing else changes.
func alreadyOn(env Env, cfgPath string, in turnOnInput, out io.Writer) error {
	opts, cfg := in.opts, in.cfg
	ctx := context.Background()
	fmt.Fprintf(out, "Productivity is already on in %s.\n", cfgPath)
	if used := setupOnly(opts); len(used) > 0 {
		printWarnings(out, []string{fmt.Sprintf("not applied: %s. These are used only when Productivity is turned on; change them in the config file", strings.Join(used, ", "))})
	}
	if opts.ModelURL == "" {
		if opts.ModelKeyEnv != "" {
			printWarnings(out, []string{"not applied: --model-key-env. It needs --model-url: the key's name and the server are saved together"})
		}
		fmt.Fprintln(out, "No config change is needed. Model settings are unchanged; give --model-url to save new ones.")
		return nil
	}
	res, err := modelStep(ctx, env, opts)
	if err != nil {
		return err
	}
	saved, hadSaved, _ := ompmodel.Load(cfg.StateDir) // unreadable settings are replaced
	if hadSaved && saved.KeyEnv != "" && opts.ModelKeyEnv == "" {
		res.warnings = append(res.warnings, fmt.Sprintf("the saved settings take a key from %s; the new ones use no key. Add --model-key-env %s to keep it", saved.KeyEnv, saved.KeyEnv))
	}
	printWarnings(out, res.warnings)
	nb, err := buildConfig(in.raw, build{})
	if err != nil {
		return refuse("%v", err)
	}
	ids := []string{cfg.Productivity.Runner, cfg.Productivity.ShellRunner}
	changes := widenRunners(nb, ids, res.domain, opts.ModelKeyEnv, in.raw.Get("runner"))
	if len(changes) == 0 {
		fmt.Fprintln(out, "The workspace runners already allow this model server and key. No config change is needed.")
	} else {
		fmt.Fprintln(out, "Changes to the workspace runners:")
		for _, c := range changes {
			fmt.Fprintf(out, "  %s\n", c)
		}
		fmt.Fprintf(out, "A backup of the current file is kept beside it.\n")
	}
	if hadSaved {
		fmt.Fprintf(out, "Model settings: %s, model %s (now %s, model %s)\n", res.settings.BaseURL, res.settings.Default, saved.BaseURL, saved.Default)
	} else {
		fmt.Fprintf(out, "Model settings: %s, model %s\n", res.settings.BaseURL, res.settings.Default)
	}
	newBytes := in.original
	if len(changes) > 0 {
		if newBytes, err = render(nb); err != nil {
			return refuse("cannot write the config: %v", err)
		}
		if err := checkConfig(newBytes, false); err != nil {
			return err
		}
	}
	if opts.DryRun {
		fmt.Fprintln(out, "Dry run: nothing was written.")
		return nil
	}
	if !opts.Yes {
		if opts.Confirm == nil {
			return refuse("--yes is needed when the input is not a terminal. Nothing was changed.")
		}
		if !opts.Confirm("Write these changes? [y/N] ") {
			return refuse("Not changed: the answer was no.")
		}
	}
	stateDir := cfg.StateDir
	settings := &res.settings
	if len(changes) == 0 {
		if err := ompmodel.Save(stateDir, *settings); err != nil {
			return refuse("cannot save the model settings: %v", err)
		}
		fmt.Fprintf(out, "Model settings saved for %s, model %s.\n", settings.BaseURL, settings.Default)
		fmt.Fprintln(out, "Restart the gateway, or wait until the assistant has been idle and stops: it reads them at its next start.")
		return nil
	}
	if err := commit(env, commitInput{
		target: in.target, original: in.original, mode: in.mode, stateDir: stateDir,
		newBytes: newBytes, settings: settings,
	}, out); err != nil {
		return err
	}
	fmt.Fprintf(out, "Model settings saved for %s, model %s.\n", settings.BaseURL, settings.Default)
	fmt.Fprintln(out, "Restart the gateway, so it reads the new config.")
	return nil
}

// turnOn is steps 3 to 8 for a config without the block.
func turnOn(env Env, cfgPath string, in turnOnInput, out io.Writer) error {
	ctx := context.Background()
	opts, cfg, raw := in.opts, in.cfg, in.raw
	stateDir := cfg.StateDir

	stored, err := store.PeekProjects(filepath.Join(stateDir, "gateway.db"))
	if err != nil {
		return refuse("cannot read the projects in %s: %v", stateDir, err)
	}
	ws, runnerID, err := chooseWorkspace(opts, cfg, stored)
	if err != nil {
		return err
	}
	shellID := runnerID + "-shell"
	omp, err := chooseOMP(env, opts, cfg, runnerID)
	if err != nil {
		return err
	}
	srt, err := chooseSRT(env, opts, cfg)
	if err != nil {
		return err
	}
	for _, prog := range []string{omp, srt} {
		for _, dir := range append([]string{cfg.StateDir}, cfg.Roots...) {
			if folderHolds(resolved(dir), resolved(prog)) {
				return refuse("%s lies inside a project root or the state folder. The sandboxed agent could replace it: move it outside", prog)
			}
		}
	}
	port, err := chooseProxyPort(env, opts, cfg)
	if err != nil {
		return err
	}
	tz, err := chooseTimezone(env, opts)
	if err != nil {
		return err
	}

	var warnings []string
	ver, err := ompVersion(env, omp)
	if err != nil {
		return err
	}
	programs, interpDir, pwarn := programsFor(env, omp)
	warnings = append(warnings, pwarn...)
	pathDirs := []string{interpDir}
	// srt runs outside the sandbox, but the gateway must find its interpreter too.
	if interp, name := interpreterOf(env, resolved(srt)); interp != "" {
		pathDirs = append(pathDirs, filepath.Dir(interp))
	} else if name != "" {
		warnings = append(warnings, fmt.Sprintf("srt runs with %s, which is not on PATH here: the gateway must find it", name))
	}
	if cfg.MCPProxyPort == 0 && reachesLoopback(cfg) {
		warnings = append(warnings, "coding sessions on a host runner, or on srt with allowLocalBinding, now reach the gateway's MCP servers through its proxy: a tool nobody reviewed asks you first (D-168)")
	}
	if cfg.Limits.MaxAgentsTotal == 1 {
		warnings = append(warnings, "limits.maxAgentsTotal is 1: the workspace and other projects cannot run at the same time. Raise it to run them together")
	}

	var settings *ompmodel.Settings
	var keptModel *ompmodel.Settings
	domain := ""
	switch {
	case opts.NoModel:
		warnings = append(warnings, "--no-model: allowedDomains is set to localhost. Pass --model-url later to set the model server")
	case opts.ModelURL != "":
		res, err := modelStep(ctx, env, opts)
		if err != nil {
			return err
		}
		settings = &res.settings
		domain = res.domain
		warnings = append(warnings, res.warnings...)
	default:
		saved, err := ompmodel.Saved(stateDir)
		if err != nil {
			return refuse("cannot read the saved model settings: %v", err)
		}
		if !saved {
			return refuse("the model server is not set. Give --model-url <address> (and --model-key-env NAME when it needs a key), or --no-model")
		}
		// The saved settings name the server and the key's variable: the runners must match them.
		if kept, ok, err := ompmodel.Load(stateDir); err == nil && ok {
			addr, err := parseModelURL(env, kept.BaseURL)
			if err != nil {
				return refuse("the saved model address cannot be used. Give --model-url <address>")
			}
			domain = addr.domain
			if opts.ModelKeyEnv != "" && opts.ModelKeyEnv != kept.KeyEnv {
				return refuse("the saved model settings name another key variable. Give --model-url with --model-key-env to change it")
			}
			opts.ModelKeyEnv = kept.KeyEnv
			keptModel = &kept
		} else {
			return refuse("the saved model settings cannot be read. Give --model-url <address> to save them again")
		}
	}

	addedRunners := !reusableRunner(raw, runnerID) || !reusableRunner(raw, shellID)
	var allow []string
	if !addedRunners {
		// Both runners stay as they are, so the plan must not promise what only new ones take.
		var used []string
		for _, f := range []struct {
			name  string
			given bool
		}{{"--omp", opts.OMP != ""}, {"--srt", opts.SRT != ""}, {"--secrets-file", opts.SecretsFile != ""}, {"--allow-read", len(opts.AllowRead) > 0}} {
			if f.given {
				used = append(used, f.name)
			}
		}
		if len(used) > 0 {
			return refuse("%s: the config already has the runners %s and %s, and setup keeps them. Change them in %s, or remove both and run setup again", strings.Join(used, ", "), runnerID, shellID, cfgPath)
		}
	}
	if addedRunners {
		if why := shimOf(env, omp, guardFor(stateDir, cfg.Roots).home); why != "" && len(opts.AllowRead) == 0 {
			return refuse("%s is %s, and the sandbox cannot follow it. Name the real program with --omp, or every folder it needs with --allow-read", omp, why)
		}
		allow, err = allowReadFor(programs, opts.AllowRead, guardFor(stateDir, cfg.Roots))
		if err != nil {
			return err
		}
	}

	secrets := ""
	if opts.SecretsFile != "" {
		if secrets, err = filepath.Abs(opts.SecretsFile); err != nil {
			return refuse("--secrets-file %s is not a path", opts.SecretsFile)
		}
	}
	keyEnv := opts.ModelKeyEnv
	b := build{
		ws: ws, runnerID: runnerID, shellID: shellID, omp: omp, srt: srt,
		keyEnv: keyEnv, secretsFile: secrets, domain: domain, allowRead: allow,
		proxyPort: port, tz: tz, start: in.tm.start, end: in.tm.end, early: in.tm.early,
	}
	// The check of everything but the block: the runners are checked here, so a taken id is refused
	// in a dry run as well.
	noProd, changes, err := prepare(raw, b)
	if err != nil {
		return refuse("%v", err)
	}
	noProdBytes, err := render(noProd)
	if err != nil {
		return refuse("cannot write the config: %v", err)
	}
	checked, err := jsonv.Parse(noProdBytes)
	if err != nil {
		return refuse("cannot check the new config: %v", err)
	}
	checkedCfg, err := config.Validate(checked)
	if err != nil {
		return refusalOf(err)
	}
	if secrets != "" && keyEnv != "" && addedRunners {
		r, ok := checkedCfg.Agent(runnerID)
		if !ok || !slices.Contains(r.SecretNames, keyEnv) {
			return refuse("the secrets file %s does not hold %s. Put NAME=value for %s in it, or leave --secrets-file out", secrets, keyEnv, keyEnv)
		}
	}
	// The workspace folder is checked when it is made; everything else is checked now.
	if exists(ws) {
		if entries, err := os.ReadDir(ws); err == nil && len(entries) > 0 {
			warnings = append(warnings, fmt.Sprintf("the workspace folder %s is not empty: the agent can read and change everything in it", ws))
		}
	}
	full, _, err := prepare(raw, withBlock(b))
	if err != nil {
		return refuse("%v", err)
	}
	fullBytes, err := render(full)
	if err != nil {
		return refuse("cannot write the config: %v", err)
	}
	// All of it is checked before the question, so a dry run refuses what the real run would.
	if err := checkConfig(fullBytes, !exists(ws)); err != nil {
		return err
	}
	// A folder that is not there yet is not checked by the config, so these two are checked here.
	if overlaps(ws, resolved(stateDir)) {
		return refuse("the workspace %s must not hold or lie inside the state folder. Choose another with --workspace", ws)
	}
	if cfg.Builder != nil && cfg.Builder.Path != "" && overlaps(ws, resolved(cfg.Builder.Path)) {
		return refuse("the workspace %s must not hold or lie inside the Agents folder %s. Choose another with --workspace", ws, cfg.Builder.Path)
	}

	printPlan(out, planView{
		cfgPath: cfgPath, target: in.target, ws: ws, wsExists: exists(ws), runnerID: runnerID,
		shellID: shellID, added: addedRunners, omp: omp, ver: ver, srt: srt, allow: allow,
		settings: cmpSettings(settings, keptModel), port: port, tz: tz, tm: in.tm, keyEnv: keyEnv, secrets: secrets,
		agentForm: raw.Get("runners").IsNull(), changes: changes,
	})
	printWarnings(out, warnings)

	if opts.DryRun {
		fmt.Fprintln(out, "Dry run: nothing was written.")
		return nil
	}
	if !opts.Yes {
		if opts.Confirm == nil {
			return refuse("--yes is needed when the input is not a terminal. Nothing was changed.")
		}
		if !opts.Confirm("Write these changes? [y/N] ") {
			return refuse("Not changed: the answer was no.")
		}
	}
	if err := commit(env, commitInput{
		target: in.target, original: in.original, mode: in.mode, stateDir: stateDir,
		newBytes: fullBytes, folder: ws, settings: settings,
	}, out); err != nil {
		return err
	}
	printNext(out, keyEnv, secrets, pathDirs)
	return nil
}

// setupOnly names the flags that only turning Productivity on uses.
func setupOnly(o Options) []string {
	var used []string
	for _, f := range []struct {
		name  string
		given bool
	}{
		{"--no-model", o.NoModel}, {"--secrets-file", o.SecretsFile != ""}, {"--workspace", o.Workspace != ""},
		{"--omp", o.OMP != ""}, {"--srt", o.SRT != ""}, {"--allow-read", len(o.AllowRead) > 0},
		{"--timezone", o.Timezone != ""}, {"--working-hours", o.WorkingHours != ""},
		{"--early-before", o.EarlyBefore != ""}, {"--proxy-port", o.ProxyPort != 0},
	} {
		if f.given {
			used = append(used, f.name)
		}
	}
	return used
}

// checkConfig validates a config that is about to be written. newFolder leaves out the one complaint
// that the workspace folder is not there, because the write makes it first.
func checkConfig(data []byte, newFolder bool) error {
	v, err := jsonv.Parse(data)
	if err != nil {
		return refuse("cannot check the new config: %v", err)
	}
	_, err = config.Validate(v)
	var ce *config.Error
	if newFolder && errors.As(err, &ce) {
		left := slices.DeleteFunc(slices.Clone(ce.Errors), func(l string) bool { return strings.HasPrefix(l, "productivity.workspace ") })
		if len(left) == 0 {
			return nil
		}
		return &refusal{left}
	}
	if err != nil {
		return refusalOf(err)
	}
	return nil
}

// withBlock is the build with the productivity block written.
func withBlock(b build) build {
	b.withProductivity = true
	return b
}

// printNext lists what the person does after the write. The steps are numbered in order.
func printNext(out io.Writer, keyEnv, secrets string, pathDirs []string) {
	var steps []string
	steps = append(steps, "Restart the gateway, so it reads the new config.")
	if keyEnv != "" && secrets == "" {
		steps = append(steps, fmt.Sprintf("Set %s in the environment the gateway starts with (its launchd environment or a secrets file). This command does not store the key.", keyEnv))
	}
	var dirs []string
	for _, d := range pathDirs {
		if d != "" && d != "/usr/bin" && d != "/bin" && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	if len(dirs) > 0 {
		steps = append(steps, fmt.Sprintf("The gateway must start with %s on PATH, so omp and srt find the programs that run them (launchd: EnvironmentVariables, PATH).", strings.Join(dirs, " and ")))
	}
	steps = append(steps, "Reopen the app. The Productivity tab then shows Today.")
	steps = append(steps, "Add MCP servers in the app (Settings, MCP servers); the workspace uses them.")
	fmt.Fprintln(out, "Productivity is on. Next:")
	for i, s := range steps {
		fmt.Fprintf(out, "  %d. %s\n", i+1, s)
	}
}

// cmpSettings is the model the plan shows: the new settings, else the saved ones that stay.
func cmpSettings(settings, kept *ompmodel.Settings) *ompmodel.Settings {
	if settings != nil {
		return settings
	}
	return kept
}

// reachesLoopback reports whether a runner of the config gets gateway MCP servers through the proxy once
// there is one (server.runnerReachesLoopback).
func reachesLoopback(cfg *config.Config) bool {
	for _, r := range cfg.Runners {
		if r.Runner.Kind == "host" || (r.Runner.Kind == "srt" && r.Runner.AllowLocalBinding) {
			return true
		}
	}
	return false
}

// planView is what the plan shows before the person decides.
type planView struct {
	cfgPath, target, ws string
	wsExists            bool
	runnerID, shellID   string
	added               bool
	omp, ver, srt       string
	allow               []string
	settings            *ompmodel.Settings
	port                int
	tz                  string
	tm                  timing
	keyEnv, secrets     string
	agentForm           bool
	changes             []string
}

func printPlan(out io.Writer, p planView) {
	fmt.Fprintf(out, "Productivity setup for %s", p.cfgPath)
	if p.target != p.cfgPath {
		fmt.Fprintf(out, " (the file written is %s)", p.target)
	}
	fmt.Fprintln(out, ":")
	if p.agentForm {
		fmt.Fprintln(out, "  the single agent entry becomes runners.default (its settings are kept)")
	}
	if p.wsExists {
		fmt.Fprintf(out, "  workspace folder: %s (exists)\n", p.ws)
	} else {
		fmt.Fprintf(out, "  workspace folder: %s (will be created)\n", p.ws)
	}
	if p.added {
		fmt.Fprintf(out, "  runners added: %s (omp), %s (omp, shell)\n", p.runnerID, p.shellID)
	} else {
		fmt.Fprintf(out, "  runners kept: %s, %s\n", p.runnerID, p.shellID)
	}
	for _, c := range p.changes {
		fmt.Fprintf(out, "  %s\n", c)
	}
	version := p.ver
	if version == "" {
		version = "version unknown"
	}
	fmt.Fprintf(out, "  omp: %s (%s)\n", p.omp, version)
	fmt.Fprintf(out, "  srt: %s\n", p.srt)
	if len(p.allow) > 0 {
		fmt.Fprintf(out, "  sandbox may read: %s\n", strings.Join(p.allow, ", "))
	}
	if p.settings != nil {
		fmt.Fprintf(out, "  model: %s, model %s", p.settings.BaseURL, p.settings.Default)
		if p.keyEnv != "" {
			fmt.Fprintf(out, ", key from %s (not stored)", p.keyEnv)
		}
		fmt.Fprintln(out)
	}
	if p.secrets != "" {
		fmt.Fprintf(out, "  secrets file: %s (the gateway reads it at each start)\n", p.secrets)
	}
	fmt.Fprintf(out, "  proxy port: %d, time zone: %s, working hours: %s-%s, early before: %s\n", p.port, p.tz, p.tm.start, p.tm.end, p.tm.early)
	fmt.Fprintln(out, "  a backup of the current file is kept beside it")
}

func printWarnings(out io.Writer, warnings []string) {
	for _, w := range warnings {
		fmt.Fprintf(out, "Warning: %s\n", w)
	}
}

// reusableRunner reports whether the config already holds a usable omp runner under this id.
func reusableRunner(raw *jsonv.Value, id string) bool {
	entry := raw.Get("runners").Get(id)
	if entry.IsNull() {
		return false
	}
	return reusable(entry, raw.Get("runner"))
}

// guardFor is the set of places allowRead may never reach (step 5).
func guardFor(stateDir string, roots []string) guard {
	g := guard{state: resolved(stateDir)}
	if home, err := config.HomeFolder(); err == nil {
		g.home = home
	}
	for _, r := range roots {
		g.roots = append(g.roots, resolved(r))
	}
	return g
}

// exists reports whether a path is there, following links.
func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// chooseWorkspace picks the workspace folder and its runner id (step 3). A stored workspace fixes
// both. A project that overlaps the folder is refused: the gateway would refuse to start.
func chooseWorkspace(opts Options, cfg *config.Config, stored []store.PeekProject) (string, string, error) {
	var sw *store.PeekProject
	for i := range stored {
		if stored[i].Kind == store.KindProductivity {
			sw = &stored[i]
			break
		}
	}
	var ws, runnerID string
	if sw != nil {
		if opts.Workspace != "" {
			want, err := resolveWorkspace(opts.Workspace, cfg.Roots)
			if err != nil || want != sw.Path {
				return "", "", refuse("the productivity workspace is already stored at %s and cannot move. Use that folder, or leave --workspace out", sw.Path)
			}
		}
		ws = sw.Path
		runnerID = sw.Runner
		if runnerID == "" {
			runnerID = "assistant"
		}
	} else {
		given := opts.Workspace
		if given == "" {
			if len(cfg.Roots) == 0 {
				return "", "", refuse("projects.roots holds no folder to put the workspace in: pass --workspace")
			}
			given = filepath.Join(cfg.Roots[0], "productivity")
		}
		var err error
		ws, err = resolveWorkspace(given, cfg.Roots)
		if err != nil {
			return "", "", err
		}
		runnerID = "assistant"
	}
	for _, p := range stored {
		if p.Kind == store.KindProductivity || p.Path == "" {
			continue
		}
		if overlaps(ws, p.Path) {
			return "", "", refuse("the project %s at %s overlaps the workspace folder %s. Choose another folder with --workspace", p.ID, p.Path, ws)
		}
	}
	if len(runnerID+"-shell") > 32 || !runnerIDRegexp.MatchString(runnerID) {
		return "", "", refuse("the stored workspace runner %q cannot be used by setup", runnerID)
	}
	return ws, runnerID, nil
}

// sameFolder reports whether two paths name the same folder (the gateway's rule, server.folderHolds).
func sameFolder(a, b string) bool {
	ai, err1 := os.Stat(a)
	bi, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(ai, bi)
}

// resolveWorkspace checks the folder setup would make: its parent must exist, the result must lie
// inside a project root and must not be one. The folder itself is not created here.
func resolveWorkspace(given string, roots []string) (string, error) {
	abs, err := filepath.Abs(given)
	if err != nil {
		return "", refuse("--workspace %s is not a path", given)
	}
	abs = filepath.Clean(abs)
	base := filepath.Base(abs)
	if base == "." || base == "/" || base == "" {
		return "", refuse("--workspace must name a folder, not the top of a disk")
	}
	parent := filepath.Dir(abs)
	realParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		for _, r := range roots {
			if filepath.Clean(r) == parent {
				return "", refuse("the project root %s does not exist. Create that folder, then run setup again", parent)
			}
		}
		return "", refuse("the folder above the workspace does not exist: %s. Create it first (projects.roots must hold the workspace)", parent)
	}
	cand := filepath.Join(realParent, base)
	if info, err := os.Stat(cand); err == nil {
		if !info.IsDir() {
			return "", refuse("the workspace %s exists and is not a folder", cand)
		}
		if real, err := filepath.EvalSymlinks(cand); err == nil {
			cand = real
		}
	}
	for _, r := range roots {
		rr := resolved(r)
		if sameFolder(cand, rr) || cand == rr {
			return "", refuse("the workspace cannot be a project root: %s", cand)
		}
		if folderHolds(rr, cand) {
			return cand, nil
		}
	}
	return "", refuse("the workspace %s must be a folder inside a project root (projects.roots)", cand)
}

// chooseOMP finds omp: --omp, else the command of the runner already named, else PATH.
func chooseOMP(env Env, opts Options, cfg *config.Config, runnerID string) (string, error) {
	if opts.OMP != "" {
		return findProgram(env, opts.OMP, "omp")
	}
	if r, ok := cfg.Agent(runnerID); ok && len(r.Command) > 0 && filepath.Base(r.Command[0]) == "omp" {
		if filepath.IsAbs(r.Command[0]) {
			return findProgram(env, r.Command[0], "omp")
		}
	}
	return findProgram(env, "", "omp")
}

// chooseSRT finds srt: --srt, else the one a runner already names, else PATH.
func chooseSRT(env Env, opts Options, cfg *config.Config) (string, error) {
	if opts.SRT != "" {
		return findProgram(env, opts.SRT, "srt")
	}
	if cfg.Runner.Kind == "srt" && cfg.Runner.SRT != "" {
		return findProgram(env, cfg.Runner.SRT, "srt")
	}
	for _, r := range cfg.Runners {
		if r.Runner.SRT != "" {
			return findProgram(env, r.Runner.SRT, "srt")
		}
	}
	return findProgram(env, "", "srt")
}

// chooseProxyPort picks the workspace's proxy port (section 3): the first free one of 8790 to 8799
// that the config does not use.
func chooseProxyPort(env Env, opts Options, cfg *config.Config) (int, error) {
	used := map[int]bool{cfg.ListenPort: true, cfg.Connector.Port: true}
	if cfg.MCPProxyPort != 0 {
		used[cfg.MCPProxyPort] = true
	}
	free := func(p int) bool { return env.PortFree == nil || env.PortFree(p) }
	if opts.ProxyPort != 0 {
		if used[opts.ProxyPort] {
			return 0, refuse("--proxy-port %d is used by the gateway's own listeners. Pick another", opts.ProxyPort)
		}
		if !free(opts.ProxyPort) {
			return 0, refuse("--proxy-port %d is in use on this machine. Pick another", opts.ProxyPort)
		}
		return opts.ProxyPort, nil
	}
	for _, p := range proxyPortRange {
		if !used[p] && free(p) {
			return p, nil
		}
	}
	return 0, refuse("no free port from 8790 to 8799 is left. Pass --proxy-port with a free port")
}

// chooseTimezone is --timezone, else the zone /etc/localtime links to.
func chooseTimezone(env Env, opts Options) (string, error) {
	name := opts.Timezone
	if name == "" {
		if env.Localtime == nil {
			return "", refuse("cannot read the time zone: pass --timezone")
		}
		target, err := env.Localtime()
		if err != nil {
			return "", refuse("cannot read the time zone from /etc/localtime: pass --timezone")
		}
		i := strings.Index(target, "zoneinfo/")
		if i < 0 {
			return "", refuse("cannot read the time zone from %s: pass --timezone", target)
		}
		name = target[i+len("zoneinfo/"):]
	}
	if name == "" || name == "Local" {
		return "", refuse("the time zone must be an IANA name, for example Europe/London")
	}
	if _, err := time.LoadLocation(name); err != nil {
		return "", refuse("%q is not a time zone the system knows", name)
	}
	return name, nil
}
