package config

// Convert turns a version 1 config into a version 2 file (simplify-build-plan 2.3). It is what setup
// shows the owner before anything is written. It writes nothing: the caller saves the three texts
// it returns, backing up the old file first. The old file is checked with the same Validate that
// loads it, so the values compared are the ones the gateway would run, and the new file is checked
// with the loader before it is returned.
//
// Rules: nothing is dropped in silence. A key that version 2 cannot say is named in an error, and
// the conversion stops. A change that gives an agent more hosts or folders than the old file gave it
// is refused; the two cases version 2 decides otherwise (local ports, variables) are notes.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"acpcode/gateway/internal/devices"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/ompmodel"
)

// ConvertOptions are the values the old file cannot give. setup asks for them.
type ConvertOptions struct {
	ConfigPath   string            // where the new file will be saved; its state folder is next to it
	Created      string            // RFC 3339 time for the devices (default: now, UTC)
	Address      string            // host or host:port phones use; needed when the old file turns trustProxy on
	ModelURL     string            // the assistant's model server address; default: the saved model settings
	ProgramPaths map[string]string // full paths for programs the old file names bare (bob, omp, podman, ...)
}

// Conversion is the result: the new file, the programs and devices files, and the notes.
type Conversion struct {
	Config   []byte
	Programs []byte
	Devices  []byte
	Notes    []string
}

// The keys of a version 1 file, at each level the loader accepts. An unknown top-level key stops the
// conversion; an unknown key inside a block was ignored by the old loader, so it is a note.
var (
	oldTopKeys = keySet("version listen trustProxy tokens agent runners defaultRunner projects stateDir runner files limits push connector git productivity builder mcpProxyPort")

	oldListenKeys   = keySet("host port")
	oldTokenKeys    = keySet("id identity sha256 scope")
	oldAgentKeys    = keySet("command envPassthrough secretsFile")
	oldRunnerKeys   = keySet("name command envPassthrough secretsFile image allowedDomains allowRead runner")
	oldProjectKeys  = keySet("roots")
	oldSharedExtras = keySet("kind allowHost image")
)

func keySet(s string) map[string]bool {
	out := map[string]bool{}
	for _, k := range strings.Fields(s) {
		out[k] = true
	}
	return out
}

// Convert converts old (a version 1 file) to the version 2 texts.
func Convert(old []byte, opt ConvertOptions) (Conversion, error) {
	raw, err := jsonv.Parse(old)
	if err != nil || raw == nil || raw.Kind != jsonv.Object {
		return Conversion{}, errors.New("the old config is not a JSON object")
	}
	if v := raw.Get("version"); !v.IsNull() {
		if n, ok := v.Int(); !ok || n != 1 {
			return Conversion{}, errors.New("the old config is not version 1: nothing to convert")
		}
	}
	c := &converter{opt: opt, raw: raw, adv: jsonv.Obj(), advAgent: map[string]*jsonv.Value{}, programs: map[string]Program{}}
	for _, k := range raw.Keys {
		if !oldTopKeys[k] {
			c.refuse("%s is not a key this conversion knows", k)
		}
	}
	cfg, err := Validate(raw)
	if err != nil {
		return Conversion{}, err
	}
	c.cfg = cfg
	// Devices already paired live in the state folder; the new file list keeps them.
	paired, err := devices.Read(cfg.StateDir)
	if err == nil {
		// A device identical to a token of the old file is already in the new list (a re-run after
		// a crash between the writes): it is kept once, from the file's own tokens.
		paired = slices.DeleteFunc(paired, func(d devices.Device) bool {
			return slices.ContainsFunc(cfg.FileTokens, func(t Token) bool { return t.ID == d.ID && t.SHA256 == d.SHA256 })
		})
		_, err = AddDevices(cfg.FileTokens, paired)
	}
	if err != nil {
		c.refuse("%v", err)
	}
	if len(c.errs) > 0 {
		return Conversion{}, &Error{c.errs}
	}
	c.devs = paired
	c.run()
	if len(c.errs) > 0 {
		return Conversion{}, &Error{c.errs}
	}
	out, err := c.result()
	if err != nil {
		return Conversion{}, err
	}
	if err := c.check(out); err != nil {
		return Conversion{}, err
	}
	return out, nil
}

type converter struct {
	opt   ConvertOptions
	cfg   *Config
	raw   *jsonv.Value
	errs  []string
	notes []string
	// programs are the paths of the programs (programs.json).
	programs map[string]Program
	devs     []devices.Device
	agents   []*jsonv.Value // one entry per agent, default first
	ids      []string
	advAgent map[string]*jsonv.Value
	adv      *jsonv.Value
	testHost bool
}

func (c *converter) refuse(format string, args ...any) {
	c.errs = append(c.errs, fmt.Sprintf(format, args...))
}

func (c *converter) note(format string, args ...any) {
	if n := fmt.Sprintf(format, args...); !slices.Contains(c.notes, n) {
		c.notes = append(c.notes, n)
	}
}

// run builds every part of the new file. Each step names what it refused.
func (c *converter) run() {
	c.testHost = c.cfg.Runner.Kind == "host"
	c.noteIgnoredKeys()
	c.convertListen()
	c.convertFolders()
	c.convertDevices()
	c.convertAgents()
	c.convertProductivity()
	c.passThrough()
}

// noteIgnoredKeys names every key inside a block that the old loader accepted and ignored.
func (c *converter) noteIgnoredKeys() {
	unknown := func(path string, v *jsonv.Value, known map[string]bool) {
		if v.IsNull() || v.Kind != jsonv.Object {
			return
		}
		for _, k := range v.Keys {
			if !known[k] {
				c.note("%s.%s was not used by the old gateway and is not carried", path, k)
			}
		}
	}
	unknown("listen", c.raw.Get("listen"), oldListenKeys)
	unknown("projects", c.raw.Get("projects"), oldProjectKeys)
	if t := c.raw.Get("tokens"); !t.IsNull() {
		for i, e := range t.Arr {
			unknown(fmt.Sprintf("tokens[%d]", i), e, oldTokenKeys)
		}
	}
	if rs := c.raw.Get("runners"); !rs.IsNull() {
		for _, id := range rs.Keys {
			unknown("runners."+id, rs.Obj[id], oldRunnerKeys)
			own := rs.Obj[id].Get("runner")
			c.noteRunnerBlock("runners."+id+".runner", own, stringOf(own.Get("kind")))
		}
	} else {
		unknown("agent", c.raw.Get("agent"), oldAgentKeys)
		if !c.raw.Get("defaultRunner").IsNull() {
			c.note("defaultRunner was not used with a single agent and is not carried")
		}
	}
	c.noteRunnerBlock("runner", c.raw.Get("runner"), c.cfg.Runner.Kind)
	if !c.raw.Get("runner").Get("allowedDomains").IsNull() && c.everyRunnerHasOwnHosts() {
		c.note("runner.allowedDomains was not used, every runner has its own list, and is not carried")
	}
}

// everyRunnerHasOwnHosts reports whether no runner takes the shared host list.
func (c *converter) everyRunnerHasOwnHosts() bool {
	rs := c.raw.Get("runners")
	if rs.IsNull() {
		return false
	}
	return !slices.ContainsFunc(rs.Keys, func(id string) bool { return rs.Obj[id].Get("allowedDomains").IsNull() })
}

// noteRunnerBlock names the keys of a runner block that its kind does not use.
func (c *converter) noteRunnerBlock(path string, v *jsonv.Value, kind string) {
	if v.IsNull() || v.Kind != jsonv.Object {
		return
	}
	if kind == "" {
		kind = c.cfg.Runner.Kind
	}
	for _, k := range v.Keys {
		if !oldSharedExtras[k] && !slices.Contains(runnerKeys[kind], k) {
			c.note("%s.%s was not used by the old gateway (runner kind %s) and is not carried", path, k, kind)
		}
	}
}

func (c *converter) convertListen() {
	cfg := c.cfg
	if cfg.ListenHost != "127.0.0.1" {
		c.note("version 2 listens on 127.0.0.1, not on %s: point Caddy at 127.0.0.1", cfg.ListenHost)
	}
	ports := obj()
	if cfg.ListenPort != defaultV2Listen {
		ports.Set("listen", num(int64(cfg.ListenPort)))
	}
	proxy := cfg.ProxyPort()
	if p := cfg.Productivity; p != nil && cfg.MCPProxyPort != 0 && cfg.MCPProxyPort != p.ProxyPort {
		c.refuse("mcpProxyPort %d differs from productivity.proxyPort %d; version 2 has one proxy port", cfg.MCPProxyPort, p.ProxyPort)
	}
	switch {
	case proxy == 0:
		c.note("the MCP proxy for coding sessions now listens on 127.0.0.1:%d (version 2 always has it; it serves only sessions that ask)", defaultV2Proxy)
	case proxy != defaultV2Proxy:
		ports.Set("proxy", num(int64(proxy)))
	}
	if len(ports.Keys) > 0 {
		c.adv.Set("ports", ports)
	}
	switch {
	case cfg.TrustProxy && c.opt.Address == "":
		c.refuse("trustProxy is on in the old file: give the address phones use (setup asks for it), because version 2 turns trustProxy on when an address is set")
	case !cfg.TrustProxy && c.opt.Address != "":
		c.refuse("an address is given, but the old file has no \"trustProxy\": true, so no proxy was in front of the gateway, and the short format would trust one. Run setup without --address; once the proxy is in place, run setup again with --address")
	case c.opt.Address != "" && !validAddress(c.opt.Address):
		c.refuse("address must be host or host:port, with no scheme or path")
	}
}

func (c *converter) convertFolders() {
	cfg := c.cfg
	if len(cfg.Roots) > 1 {
		c.adv.Set("moreProjects", strs(cfg.Roots[1:]))
	}
	if !sameDir(cfg.StateDir, filepath.Join(configFolder(c.opt.ConfigPath), "state")) {
		c.adv.Set("stateDir", jsonv.Str(cfg.StateDir))
	}
}

// sameDir reports whether two paths name one folder. Links are followed and, for folders that
// exist, the file system decides (a Mac's ignores letter case).
func sameDir(a, b string) bool {
	ai, aerr := os.Stat(a)
	bi, berr := os.Stat(b)
	if aerr == nil && berr == nil {
		return os.SameFile(ai, bi)
	}
	return resolvedPrefix(a) == resolvedPrefix(b)
}

// convertDevices adds the old tokens, with their scopes, to the devices already paired.
func (c *converter) convertDevices() {
	created := c.opt.Created
	if created == "" {
		created = time.Now().UTC().Format(time.RFC3339)
	}
	var tokens []devices.Device
	for _, t := range c.cfg.FileTokens {
		tokens = append(tokens, devices.Device{ID: t.ID, Identity: t.Identity, SHA256: t.SHA256, Scope: t.Scope, Created: created})
	}
	c.devs = append(tokens, c.devs...)
}

// convertAgents writes one entry per agent, the default first. Runner ids are kept, because stored
// projects name them.
func (c *converter) convertAgents() {
	cfg := c.cfg
	if cfg.ShellDefaultNote != "" {
		c.note("%s", cfg.ShellDefaultNote)
	}
	order := []AgentRunner{}
	for _, r := range cfg.Runners {
		switch r.ID {
		case assistantShellID:
		case cfg.DefaultRunner:
			order = append([]AgentRunner{r}, order...)
		default:
			order = append(order, r)
		}
	}
	c.checkOneSandbox()
	for _, r := range order {
		c.ids = append(c.ids, r.ID)
		c.agents = append(c.agents, c.agentEntry(r))
	}
	c.checkShellRunner()
	// The stdio MCP servers' sandbox reads what the shared block allowed (D-147).
	if p, ok := c.programs["srt"]; ok {
		p.Read = slices.Clone(cfg.Runner.AllowRead)
		c.programs["srt"] = p
	}
}

// checkOneSandbox finds the one srt program of every sandboxed runner.
func (c *converter) checkOneSandbox() {
	blocks := []Runner{c.cfg.Runner}
	for _, r := range c.cfg.Runners {
		blocks = append(blocks, r.Runner)
	}
	for _, b := range blocks {
		if b.WeakerNetworkIsolation {
			c.refuse("runner.weakerNetworkIsolation cannot be given in version 2")
			return
		}
		if b.Kind == "srt" && b.SRT != "" {
			c.setProgram("srt", b.SRT, "runner.srt")
		}
	}
}

// checkShellRunner refuses a shell runner that is not what version 2 makes from assistant.
func (c *converter) checkShellRunner() {
	shell := c.cfg.runnerByID(assistantShellID)
	if shell == nil {
		return
	}
	a := c.cfg.runnerByID("assistant")
	if a == nil {
		c.refuse("runners.%s has no runners.assistant beside it: version 2 makes it from assistant", assistantShellID)
		return
	}
	same := func(key string, x, y []string) {
		if !slices.Equal(sortedUniq(x), sortedUniq(y)) {
			c.refuse("runners.%s.%s differs from runners.assistant.%s: version 2 makes the shell runner from assistant", assistantShellID, key, key)
		}
	}
	same("command", a.Command, shell.Command)
	same("allowedDomains", a.AllowedDomains, shell.AllowedDomains)
	same("allowRead", a.AllowRead, shell.AllowRead)
	same("envPassthrough", a.EnvPassthrough, shell.EnvPassthrough)
	if a.SecretsFile != shell.SecretsFile {
		c.refuse("runners.%s.secretsFile differs from runners.assistant.secretsFile: version 2 makes the shell runner from assistant", assistantShellID)
	}
	if a.Runner.Kind != shell.Runner.Kind || a.Runner.AllowLocalBinding != shell.Runner.AllowLocalBinding {
		c.refuse("runners.%s.runner differs from runners.assistant.runner: version 2 makes the shell runner from assistant", assistantShellID)
	}
}

func sortedUniq(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

// agentEntry builds one agent's entry, the advanced values it needs, and its program.
func (c *converter) agentEntry(r AgentRunner) *jsonv.Value {
	what := "runners." + r.ID
	entry := jsonv.Obj()
	if len(r.Command) == 0 {
		c.refuse("%s has no command", what)
		return entry
	}
	k, known := knownAgents[r.ID]
	if known && filepath.Base(r.Command[0]) != k.program {
		c.refuse("%s runs %s, but version 2 uses the id %s for %s: rename the runner", what, filepath.Base(r.Command[0]), r.ID, k.name)
		return entry
	}
	kind := r.Runner.Kind
	if r.Name != "" && r.Name != r.ID && !(known && r.Name == k.name) {
		c.setAdvAgent(r.ID, "name", jsonv.Str(r.Name))
	}
	if r.SecretsFile != "" {
		entry.Set("secrets", jsonv.Str(r.SecretsFile))
	}
	c.convertEnv(r, k, known)
	switch kind {
	case "apple", "podman":
		c.containerAgent(entry, r, k, known, what)
	case "host":
		if !c.testHost {
			c.refuse("%s runs without a sandbox: only the test host kind can, through advanced.testHost", what)
		}
		c.command(entry, r, k, known, what)
	default:
		if c.testHost {
			c.refuse("%s runs under %s while runner.kind is host: version 2 cannot mix them", what, kind)
		}
		c.command(entry, r, k, known, what)
		c.sandbox(entry, r, k, known, what)
	}
	return entry
}

// convertEnv writes the variables beyond what version 2 passes by itself, and notes the ones it
// passes that the old file did not.
func (c *converter) convertEnv(r AgentRunner, k knownAgent, known bool) {
	base := []string{"PATH", "HOME"}
	if known {
		base = slices.Clone(k.env)
	}
	if r.ID == "assistant" {
		if key := c.savedModel().KeyEnv; key != "" {
			base = append(base, key)
		}
	}
	var added []string
	for _, name := range base {
		// The gateway sets HOME for every agent itself, so it is never a change.
		if name != "HOME" && !slices.Contains(r.EnvPassthrough, name) {
			added = append(added, name)
		}
	}
	if len(added) > 0 {
		c.note("%s is now also given %s (when the gateway has it): version 2 always passes it", r.ID, strings.Join(added, ", "))
	}
	var extra []string
	for _, name := range r.EnvPassthrough {
		if name != "HOME" && name != "PATH" && !slices.Contains(base, name) {
			extra = append(extra, name)
		}
	}
	if len(extra) > 0 {
		c.setAdvAgent(r.ID, "env", strs(uniq(extra)))
	}
}

// command records the program of a known agent, or writes the command of another one.
func (c *converter) command(entry *jsonv.Value, r AgentRunner, k knownAgent, known bool, what string) {
	container := r.Runner.Kind == "apple" || r.Runner.Kind == "podman"
	if known {
		if !slices.Equal(r.Command[1:], k.args) {
			c.refuse("%s.command has arguments that differ from what version 2 runs for %s (%q): the conversion stops", what, k.name, strings.Join(k.args, " "))
			return
		}
		switch {
		case !container:
			c.setProgram(k.program, c.fullPath(r.Command[0], what), what)
		case r.Command[0] != k.program:
			c.refuse("%s.command names %s inside the image; version 2 runs %s from the image's PATH", what, r.Command[0], k.program)
		}
		return
	}
	command := slices.Clone(r.Command)
	if !container {
		command[0] = c.fullPath(command[0], what)
	}
	entry.Set("command", strs(command))
}

// fullPath is path, or the full path setup found for a bare name. A bare name with no path is
// refused: version 2 never searches PATH.
func (c *converter) fullPath(path, what string) string {
	if filepath.IsAbs(path) {
		return path
	}
	given := c.opt.ProgramPaths[path]
	if !filepath.IsAbs(given) {
		c.refuse("%s names %s by a bare name; give its full path (setup finds it once)", what, path)
		return path
	}
	c.note("%s: %s is written as %s, the path setup found", what, path, given)
	return given
}

// setProgram records the path of one program of programs.json.
func (c *converter) setProgram(program, path, what string) {
	if !filepath.IsAbs(path) {
		if program == "srt" {
			path = c.fullPath(path, what)
		}
		if !filepath.IsAbs(path) {
			return // refused by fullPath
		}
	}
	if old, ok := c.programs[program]; ok && old.Path != filepath.Clean(path) {
		c.refuse("two runners run %s from different paths (%s and %s); version 2 keeps one", program, old.Path, path)
		return
	}
	p := c.programs[program]
	p.Path = filepath.Clean(path)
	c.programs[program] = p
}

// containerAgent writes a podman or Apple agent: the image, the tool's path and the shared settings.
func (c *converter) containerAgent(entry *jsonv.Value, r AgentRunner, k knownAgent, known bool, what string) {
	block := r.Runner
	entry.Set("isolation", jsonv.Str("container"))
	c.command(entry, r, k, known, what)
	c.setAdvAgent(r.ID, "image", jsonv.Str(r.Image))
	tool, path := "container", block.Container
	if block.Kind == "podman" {
		tool, path = "podman", block.Podman
	}
	c.setProgram(tool, c.fullPath(path, what+" ("+block.Kind+")"), what)
	if _, apple := c.programs["container"]; apple && block.Kind == "podman" {
		c.refuse("runners use both Apple containers and podman; version 2 runs one of them")
	}
	if _, podman := c.programs["podman"]; podman && block.Kind == "apple" {
		c.refuse("runners use both Apple containers and podman; version 2 runs one of them")
	}

	settings := obj()
	if block.DNS != "" {
		settings.Set("dns", jsonv.Str(block.DNS))
	}
	if block.ContainerUID != 0 {
		settings.Set("uid", num(int64(block.ContainerUID)))
	}
	if block.ContainerGID != 0 {
		settings.Set("gid", num(int64(block.ContainerGID)))
	}
	// One advanced.container serves every container agent, so they must agree.
	old := c.adv.Get("container")
	if old.IsNull() {
		c.adv.Set("container", settings)
	} else if !bytes.Equal(old.Marshal(), settings.Marshal()) {
		c.refuse("%s has a different dns, containerUid or containerGid than another container agent; version 2 has one advanced.container", what)
	}
	if len(r.AllowedDomains) > 0 {
		c.note("%s: the allowedDomains of a container agent were not used and are not carried", what)
	}
	if len(r.AllowRead) > 0 {
		c.note("%s: the allowRead of a container agent was not used and is not carried", what)
	}
}

// sandbox writes what an srt agent may reach and read, beyond what version 2 gives it by itself.
func (c *converter) sandbox(entry *jsonv.Value, r AgentRunner, k knownAgent, known bool, what string) {
	block := r.Runner
	portsOnly := PortsOnly(r.Command)
	old := r.AllowedDomains
	// Bare localhost, or allowLocalBinding, opened every local port.
	everyPort := block.AllowLocalBinding
	local := everyPort || slices.Contains(old, "localhost")

	switch {
	case block.AllowLocalBinding && portsOnly:
		c.note("%s reaches only its own ports on this Mac now (the MCP proxy and its model server), not every port as before", r.ID)
	case !block.AllowLocalBinding && !portsOnly:
		c.note("%s can now reach every port on this Mac: version 2 gives Bob and Claude Code local ports until their check passes (D-175)", r.ID)
	case !block.AllowLocalBinding:
		c.note("%s can now reach the MCP proxy port on this Mac, which the old sandbox did not allow", r.ID)
	}

	derived := c.derivedHosts(r, k, known, what)
	for _, d := range derived {
		if !slices.Contains(old, d) && !(local && strings.HasPrefix(d, "localhost:")) {
			hint := ""
			if r.ID == "claude" {
				hint = ": put ANTHROPIC_BASE_URL in its secrets file, version 2 reads the host there"
			}
			c.refuse("%s: version 2 gives it %s, which the old file does not allow (the conversion stops rather than widen it)%s", what, d, hint)
		}
	}
	var hosts []string
	for _, d := range old {
		switch {
		case slices.Contains(derived, d):
		case d == "localhost" || strings.HasSuffix(d, ".localhost"):
			if portsOnly {
				c.note("%s: %q opened every local port and is not carried; only the ports named as localhost:PORT stay open", r.ID, d)
			}
		default:
			if err := checkHostEntry(d); err != nil {
				c.refuse("%s: the host %s cannot be written in version 2: %v", what, d, err)
			}
			hosts = append(hosts, d)
		}
	}
	// A coding omp agent used its model server on localhost through the open ports. Keep that one.
	if !known && portsOnly && local && filepath.Base(r.Command[0]) == knownAgents["assistant"].program {
		if h, err := hostFromURL(c.modelURL()); err == nil && strings.HasPrefix(h, "localhost:") && !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
			c.note("%s keeps %s open: it is your saved model server", r.ID, h)
		}
	}
	if !known && len(hosts) == 0 {
		c.refuse("%s: version 2 needs at least one host for this agent, and %s has none it can carry", r.ID, what)
	}
	if len(hosts) > 0 {
		entry.Set("hosts", strs(uniq(hosts)))
	}

	// Readable folders: a known program's own list, plus this agent's extra ones.
	read := slices.Clone(r.AllowRead)
	shared := c.cfg.Runner.AllowRead
	if known && !slices.ContainsFunc(shared, func(s string) bool { return !slices.Contains(r.AllowRead, s) }) {
		if p, ok := c.programs[k.program]; ok {
			p.Read = slices.Clone(shared)
			c.programs[k.program] = p
			read = slices.DeleteFunc(read, func(s string) bool { return slices.Contains(shared, s) })
		}
	}
	if len(read) > 0 {
		c.setAdvAgent(r.ID, "read", strs(uniq(read)))
	}
}

// derivedHosts are the hosts version 2 gives a known agent without being told.
func (c *converter) derivedHosts(r AgentRunner, k knownAgent, known bool, what string) []string {
	if !known {
		return nil
	}
	switch r.ID {
	case "claude":
		h, err := claudeHost(r.SecretsFile)
		if err != nil {
			c.refuse("%s.secretsFile: %v", what, err)
			return nil
		}
		return []string{h}
	case "assistant":
		u := c.modelURL()
		if u == "" {
			c.refuse("%s is the assistant: give its model server address, because version 2 needs it", what)
			return nil
		}
		h, err := hostFromURL(u)
		if err != nil {
			c.refuse("the model server address of the assistant %v", err)
			return nil
		}
		return []string{h}
	}
	return k.hosts
}

// savedModel is the model server setup saved in the state folder, if any.
func (c *converter) savedModel() ompmodel.Settings {
	s, saved, err := ompmodel.Load(c.cfg.StateDir)
	if err != nil {
		c.refuse("the saved model settings in %s cannot be read: %v", c.cfg.StateDir, err)
	}
	if !saved {
		return ompmodel.Settings{}
	}
	return s
}

func (c *converter) modelURL() string {
	if c.opt.ModelURL != "" {
		return c.opt.ModelURL
	}
	return c.savedModel().BaseURL
}

// setAdvAgent sets one advanced value of an agent.
func (c *converter) setAdvAgent(id, key string, v *jsonv.Value) {
	ad := c.advAgent[id]
	if ad == nil {
		ad = jsonv.Obj()
		c.advAgent[id] = ad
	}
	ad.Set(key, v)
}

// convertProductivity writes what differs from the version 2 defaults of the productivity block.
func (c *converter) convertProductivity() {
	cfg := c.cfg
	p := cfg.Productivity
	hasAssistant := cfg.runnerByID("assistant") != nil
	if p == nil {
		if hasAssistant {
			c.refuse("the assistant runner is listed but productivity is off: version 2 turns productivity on with the assistant, so rename or remove that runner")
		}
		return
	}
	if !hasAssistant || p.Runner != "assistant" || p.ShellRunner != assistantShellID {
		c.refuse("productivity.runner is %q and productivity.shellRunner %q: version 2 only has them as assistant and assistant-shell. Rename those runners", p.Runner, p.ShellRunner)
		return
	}
	pv := obj()
	// checkWorkspace gave p.Workspace with links followed; the file names the root as written.
	if !sameDir(p.Workspace, filepath.Join(cfg.Roots[0], "workspace")) {
		pv.Set("workspace", jsonv.Str(p.Workspace))
	}
	if p.Timezone != systemZone() {
		pv.Set("timezone", jsonv.Str(p.Timezone))
	}
	if p.WorkingStart != defaultWorkStart || p.WorkingEnd != defaultWorkEnd {
		pv.Set("workingHours", strs([]string{p.WorkingStart, p.WorkingEnd}))
	}
	if p.EarlyBefore != "08:00" {
		pv.Set("earlyBefore", jsonv.Str(p.EarlyBefore))
	}
	if p.RefreshSeconds != 900 {
		pv.Set("refreshSeconds", num(int64(p.RefreshSeconds)))
	}
	if p.ProposalRetentionDays != 7 {
		pv.Set("proposalRetentionDays", num(int64(p.ProposalRetentionDays)))
	}
	if len(p.Runners) > 0 {
		pv.Set("runners", strs(p.Runners))
	}
	if len(pv.Keys) > 0 {
		c.adv.Set("productivity", pv)
	}
}

// passThrough copies what differs from the defaults of the blocks version 2 keeps under advanced.
func (c *converter) passThrough() {
	cfg := c.cfg
	if v := c.raw.Get("push"); !v.IsNull() {
		c.adv.Set("push", v)
	}
	c.convertConnector()
	if !slices.Equal(cfg.GitHosts, DefaultGitHosts) {
		c.adv.Set("git", c.raw.Get("git"))
	}
	c.convertLimits()
	if v := c.raw.Get("builder"); !v.IsNull() && len(v.Keys) > 0 {
		c.adv.Set("builder", v)
	}
	if !c.raw.Get("files").IsNull() {
		c.note("the files block (signed file URLs) is not converted: it is removed in this release")
	}
	if c.testHost {
		c.adv.Set("testHost", boolValue(true))
	}
}

// convertConnector carries an enabled connector's own values. A disabled one does nothing, so its
// settings are named in a note and left behind.
func (c *converter) convertConnector() {
	v := c.raw.Get("connector")
	if v.IsNull() {
		return
	}
	got := c.cfg.Connector
	def, _ := validateConnector(nil)
	out := obj()
	if got.Port != def.Port {
		out.Set("port", v.Get("port"))
	}
	if got.PublicOrigin != "" {
		out.Set("publicOrigin", v.Get("publicOrigin"))
	}
	if len(got.AllowedOrigins) > 0 {
		out.Set("allowedOrigins", v.Get("allowedOrigins"))
	}
	if got.PairingTimeoutSeconds != def.PairingTimeoutSeconds {
		out.Set("pairingTimeoutSeconds", v.Get("pairingTimeoutSeconds"))
	}
	if lim := v.Get("limits"); !lim.IsNull() {
		changed := obj()
		for _, k := range lim.Keys {
			one, errs := validateConnector(obj("limits", obj(k, lim.Obj[k])))
			if len(errs) > 0 || one.Limits != def.Limits {
				changed.Set(k, lim.Obj[k])
			}
		}
		if len(changed.Keys) > 0 {
			out.Set("limits", changed)
		}
	}
	if !got.Enabled {
		if len(out.Keys) > 0 {
			c.note("the connector is off, so its settings (%s) are not carried: give them under advanced.connector to turn it on", strings.Join(out.Keys, ", "))
		}
		return
	}
	on := obj("enabled", boolValue(true))
	for _, k := range out.Keys {
		on.Set(k, out.Obj[k])
	}
	c.adv.Set("connector", on)
}

// convertLimits carries the limits that differ from the defaults. maxAgentsPerIdentity is not used
// (D-025); it is carried only when a low maxAgentsTotal needs it to pass the check.
func (c *converter) convertLimits() {
	v := c.raw.Get("limits")
	if v.IsNull() {
		return
	}
	out := obj()
	for _, k := range v.Keys {
		n, _ := v.Obj[k].Int()
		if k == "maxAgentsPerIdentity" {
			if c.cfg.Limits.MaxAgentsTotal >= defaultLimits[k] {
				if n != defaultLimits[k] {
					c.note("limits.maxAgentsPerIdentity is not used by the gateway and is not carried")
				}
				continue
			}
		} else if n == defaultLimits[k] {
			continue
		}
		out.Set(k, v.Obj[k])
	}
	if len(out.Keys) > 0 {
		c.adv.Set("limits", out)
	}
}

// result is the three texts. The version 2 agents follow the order chosen above.
func (c *converter) result() (Conversion, error) {
	out := jsonv.Obj()
	out.Set("version", num(2))
	out.Set("projects", jsonv.Str(c.cfg.Roots[0]))
	if c.opt.Address != "" {
		out.Set("address", jsonv.Str(c.opt.Address))
	}
	agents := jsonv.Obj()
	for i, id := range c.ids {
		entry := c.agents[i]
		if id == "assistant" {
			entry.Set("model", jsonv.Str(c.modelURL()))
		}
		agents.Set(id, entry)
	}
	out.Set("agents", agents)
	if len(c.advAgent) > 0 {
		aa := obj()
		for _, id := range c.ids {
			if ad, ok := c.advAgent[id]; ok {
				aa.Set(id, ad)
			}
		}
		c.adv.Set("agents", aa)
	}
	if c.adv.Get("container") != nil && len(c.adv.Get("container").Keys) == 0 {
		c.adv = without(c.adv, "container")
	}
	if len(c.adv.Keys) > 0 {
		out.Set("advanced", c.adv)
	}
	cfgText, err := indent(out)
	if err != nil {
		return Conversion{}, err
	}
	progText, err := json.MarshalIndent(programsFile{Version: 1, Programs: c.programs}, "", "  ")
	if err != nil {
		return Conversion{}, err
	}
	devText, err := devices.Encode(c.devs)
	if err != nil {
		return Conversion{}, err
	}
	return Conversion{Config: cfgText, Programs: append(progText, '\n'), Devices: devText, Notes: c.notes}, nil
}

// check reads the new file as the gateway would, so setup never writes one that does not start.
func (c *converter) check(out Conversion) error {
	_, err := Check(out.Config, c.opt.ConfigPath, out.Programs)
	if err == nil {
		_, err = devices.Parse(out.Devices)
	}
	if err != nil {
		return fmt.Errorf("the old config cannot be written as version 2: %w", err)
	}
	return nil
}

// without is a copy of an object with one key left out.
func without(v *jsonv.Value, key string) *jsonv.Value {
	out := jsonv.Obj()
	for _, k := range v.Keys {
		if k != key {
			out.Set(k, v.Obj[k])
		}
	}
	return out
}

// indent writes a tree with two spaces, keeping its key order.
func indent(v *jsonv.Value) ([]byte, error) {
	var buf bytes.Buffer
	if err := json.Indent(&buf, v.Marshal(), "", "  "); err != nil {
		return nil, err
	}
	return append(buf.Bytes(), '\n'), nil
}

// runnerByID is the runner with this id, or nil.
func (c *Config) runnerByID(id string) *AgentRunner {
	for i := range c.Runners {
		if c.Runners[i].ID == id {
			return &c.Runners[i]
		}
	}
	return nil
}
