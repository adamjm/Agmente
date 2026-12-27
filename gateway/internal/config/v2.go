package config

// Version 2 of the config file (simplify-build-plan 2.1 and 2.2). A version 2 file is turned into the
// version 1 tree by expandV2, and then the same Validate checks it, so one set of rules guards both
// forms. Errors name the version 2 key that a person wrote, not the tree key it became.

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/ompmodel"
)

// readProgramsFunc gives the programs of a state folder. Load reads programs.json; Convert passes the
// programs it is about to write, so the file it returns is checked before anything is saved.
type readProgramsFunc func(stateDir string, roots []string, required bool) (map[string]Program, error)

// programsFromState reads programs.json. When nothing needs a program, a missing file is no error.
func programsFromState(stateDir string, roots []string, required bool) (map[string]Program, error) {
	if !required {
		if _, err := os.Lstat(filepath.Join(stateDir, ProgramsFile)); errors.Is(err, fs.ErrNotExist) {
			return map[string]Program{}, nil
		}
	}
	return ReadPrograms(stateDir, roots)
}

const (
	defaultV2Listen = 8788 // fixed: 127.0.0.1:8788 (simplify-build-plan 2.1)
	defaultV2Proxy  = 8790 // fixed: the MCP proxy's loopback port
	maxV2Agents     = 16
	// The working day of a version 2 file (simplify-build-plan 2.2).
	defaultWorkStart = "09:00"
	defaultWorkEnd   = "17:00"
	maxV2Retention   = 3650
)

var v2TopKeys = map[string]bool{"version": true, "projects": true, "address": true, "agents": true, "advanced": true}
var v2AgentKeys = map[string]bool{"secrets": true, "model": true, "hosts": true, "isolation": true, "command": true}
var v2AdvancedKeys = map[string]bool{
	"push": true, "connector": true, "git": true, "limits": true, "builder": true, "stateDir": true,
	"moreProjects": true, "productivity": true, "ports": true, "container": true, "agents": true, "testHost": true,
}
var v2ProductivityKeys = map[string]bool{
	"workspace": true, "timezone": true, "workingHours": true, "earlyBefore": true,
	"refreshSeconds": true, "proposalRetentionDays": true, "runners": true,
}
var v2ContainerKeys = map[string]bool{"image": true, "dns": true, "uid": true, "gid": true}
var v2AgentAdvancedKeys = map[string]bool{"name": true, "env": true, "read": true, "image": true}

// agentDef is one agent of a version 2 file, checked and ready to become a runner entry.
type agentDef struct {
	id        string
	known     bool
	command   []string // unknown agents only; known ones get their program's path
	model     string   // the assistant's model server address
	secrets   string   // absolute path of the agent's secrets file, "" when none
	hosts     []string // the person's own hosts (known agents add theirs)
	container bool     // isolation "container"
	name      string   // from advanced.agents.<id>.name
	env       []string // from advanced.agents.<id>.env
	read      []string // from advanced.agents.<id>.read
	image     string   // from advanced.agents.<id>.image
}

// expandV2 turns a version 2 file into the version 1 tree. configPath names the file, so the state
// folder can be found next to it. Every problem found is returned, each naming its key.
func expandV2(raw *jsonv.Value, configPath string, readPrograms readProgramsFunc) (*jsonv.Value, error) {
	var errs []string
	add := func(format string, args ...any) { errs = append(errs, fmt.Sprintf(format, args...)) }
	for _, k := range raw.Keys {
		if !v2TopKeys[k] {
			add("%s is not a key of a version 2 config file", k)
		}
	}

	projects, ok := raw.Get("projects").StringValue()
	if !ok || !filepath.IsAbs(projects) {
		add("projects must be an absolute path to the folder that holds your projects")
		projects = ""
	}

	address := ""
	if av := raw.Get("address"); !av.IsNull() {
		s, ok := av.StringValue()
		if !ok || !validAddress(s) {
			add("address must be host or host:port, with no scheme or path, for example gateway.example.com:8443")
		} else {
			address = s
		}
	}

	adv := raw.Get("advanced")
	if !adv.IsNull() && adv.Kind != jsonv.Object {
		add("advanced must be an object")
		adv = nil
	}
	if adv != nil {
		for _, k := range adv.Keys {
			if !v2AdvancedKeys[k] {
				add("advanced.%s is not a known key", k)
			}
		}
	}

	// Validate ignores a limits value that is not an object, so the shape is checked here.
	for _, k := range []string{"push", "connector", "git", "limits", "builder"} {
		if v := adv.Get(k); !v.IsNull() && v.Kind != jsonv.Object {
			add("advanced.%s must be an object", k)
		}
	}

	listen, proxy := int64(defaultV2Listen), int64(defaultV2Proxy)
	if pv := adv.Get("ports"); !pv.IsNull() {
		if pv.Kind != jsonv.Object {
			add("advanced.ports must be an object")
		} else {
			for _, k := range pv.Keys {
				if k != "listen" && k != "proxy" {
					add("advanced.ports.%s is not a known key", k)
				}
			}
			if v := pv.Get("listen"); !v.IsNull() {
				if n, ok := v.Int(); ok && n >= 0 && n <= 65535 {
					listen = n
				} else {
					add("advanced.ports.listen must be a port from 0 to 65535")
				}
			}
			if v := pv.Get("proxy"); !v.IsNull() {
				if n, ok := v.Int(); ok && n >= 1 && n <= 65535 {
					proxy = n
				} else {
					add("advanced.ports.proxy must be a port from 1 to 65535")
				}
			}
		}
	}
	if listen != 0 && proxy == listen {
		add("advanced.ports.proxy must differ from advanced.ports.listen")
	}

	stateDir := ""
	if sv := adv.Get("stateDir"); !sv.IsNull() {
		s, ok := sv.StringValue()
		if !ok || !filepath.IsAbs(s) || filepath.Clean(s) == "/" {
			add("advanced.stateDir must be an absolute path other than \"/\"")
		} else {
			stateDir = filepath.Clean(s)
		}
	} else {
		stateDir = filepath.Join(configFolder(configPath), "state")
	}

	// A root that is "/" or holds the home folder is refused here, before the rules below would
	// report its consequences.
	roots := []string{}
	addRoot := func(key, root string) {
		if filepath.Clean(root) == "/" {
			add("%s must not be \"/\"", key)
		} else if msg := rootAboveHome(root); msg != "" {
			add("%s %s", key, msg)
		} else {
			roots = append(roots, root)
		}
	}
	if projects != "" {
		addRoot("projects", projects)
	}
	if mp := adv.Get("moreProjects"); !mp.IsNull() {
		if mp.Kind != jsonv.Array {
			add("advanced.moreProjects must be a list of absolute paths")
		}
		for i, item := range mp.Arr {
			s, ok := item.StringValue()
			if !ok || !filepath.IsAbs(s) {
				add("advanced.moreProjects[%d] must be an absolute path", i)
				continue
			}
			addRoot(fmt.Sprintf("advanced.moreProjects[%d]", i), s)
		}
	}

	testHost := false
	if tv := adv.Get("testHost"); !tv.IsNull() {
		if tv.Kind != jsonv.Bool {
			add("advanced.testHost must be true or false")
		} else {
			testHost = tv.B
		}
	}

	defs := parseV2Agents(raw.Get("agents"), adv, add)

	anySRT, needPrograms, hasAssistant, anyContainer := false, false, false, false
	for _, d := range defs {
		if d.id == "assistant" {
			hasAssistant = true
		}
		if d.container {
			anyContainer = true
			continue // its program is in the image
		}
		needPrograms = needPrograms || d.known
		// Under testHost every agent runs on the host, so none needs srt (D-025).
		if !testHost {
			anySRT = true
		}
	}
	if testHost && hasAssistant {
		add("advanced.testHost cannot be used with the assistant: the workspace runs only under the sandbox")
	}
	checkUnusedAdvanced(adv, hasAssistant, anyContainer, add)
	if stateDir != "" {
		checkAgentWritable(configPath, stateDir, roots, defs, add)
	}

	var progs map[string]Program
	if (needPrograms || anySRT || anyContainer) && stateDir != "" && len(errs) == 0 {
		var err error
		progs, err = readPrograms(stateDir, roots, needPrograms || anySRT)
		if err != nil {
			add("%s", err.Error())
		}
	}
	if anySRT && progs != nil {
		if _, ok := progs["srt"]; !ok {
			add("programs.json has no srt program: run acpcode-gateway setup")
		}
	}
	_, podman := progs["podman"]
	_, apple := progs["container"]
	switch {
	case apple && podman:
		add("programs.json names both container and podman: keep the one you use")
	case anyContainer && progs != nil && !apple && !podman:
		add("programs.json has no container or podman program: run acpcode-gateway setup")
	}

	if len(errs) > 0 {
		return nil, &Error{errs}
	}

	out := jsonv.Obj()
	out.Set("listen", obj("host", jsonv.Str("127.0.0.1"), "port", num(listen)))
	out.Set("trustProxy", boolValue(address != ""))
	out.Set("tokens", strs(nil))
	runners := jsonv.Obj()
	var user []string
	for _, d := range defs {
		user = append(user, d.id)
		runners.Set(d.id, v2RunnerEntry(d, progs, testHost, stateDir, adv, add))
		if d.id == "assistant" {
			runners.Set(assistantShellID, v2RunnerEntry(&agentDef{
				id: assistantShellID, known: true, model: d.model, secrets: d.secrets, hosts: d.hosts,
				name: "Assistant (shell)",
			}, progs, testHost, stateDir, adv, add))
		}
	}
	out.Set("runners", runners)
	errs = shellErrorsOnce(errs)
	if len(user) > 0 {
		out.Set("defaultRunner", jsonv.Str(user[0]))
	}
	out.Set("projects", obj("roots", strs(roots)))
	out.Set("stateDir", jsonv.Str(stateDir))
	out.Set("runner", v2SharedRunner(defs, progs, testHost, adv, add))
	if hasAssistant {
		out.Set("productivity", v2Productivity(adv, projects, proxy, add))
	}
	out.Set("mcpProxyPort", num(proxy))
	for _, k := range []string{"push", "connector", "git", "limits", "builder"} {
		if v := adv.Get(k); !v.IsNull() {
			out.Set(k, v)
		}
	}
	if len(errs) > 0 {
		return nil, &Error{errs}
	}
	return out, nil
}

// shellErrorsOnce names the assistant in the errors of its second runner, and drops the repeats.
func shellErrorsOnce(errs []string) []string {
	var out []string
	for _, e := range errs {
		e = strings.ReplaceAll(e, "agents."+assistantShellID, "agents.assistant")
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	return out
}

// parseV2Agents checks the agents block and the advanced.agents entries for it, in file order.
func parseV2Agents(av *jsonv.Value, adv *jsonv.Value, add func(string, ...any)) []*agentDef {
	if av.IsNull() || av.Kind != jsonv.Object || len(av.Keys) == 0 || len(av.Keys) > maxV2Agents {
		add("agents must be an object with 1 to %d agents; the first one is the default", maxV2Agents)
		return nil
	}
	advAgents := adv.Get("agents")
	if !advAgents.IsNull() && advAgents.Kind != jsonv.Object {
		add("advanced.agents must be an object keyed by agent id")
		advAgents = nil
	}
	if advAgents != nil {
		for _, k := range advAgents.Keys {
			if _, ok := av.Obj[k]; !ok {
				add("advanced.agents.%s has no agent of that id in agents", k)
			}
		}
	}
	var defs []*agentDef
	for _, id := range av.Keys {
		if d := parseV2Agent(id, av.Obj[id], advAgents.Get(id), add); d != nil {
			defs = append(defs, d)
		}
	}
	return defs
}

// checkUnusedAdvanced refuses advanced settings that no agent uses, so a value is never read and
// then ignored in silence.
func checkUnusedAdvanced(adv *jsonv.Value, hasAssistant, anyContainer bool, add func(string, ...any)) {
	if !adv.Get("productivity").IsNull() && !hasAssistant {
		add("advanced.productivity is used only when agents lists the assistant")
	}
	c := adv.Get("container")
	if c.IsNull() {
		return
	}
	if c.Kind != jsonv.Object {
		add("advanced.container must be an object")
		return
	}
	for _, k := range c.Keys {
		if !v2ContainerKeys[k] {
			add("advanced.container.%s is not a known key", k)
		}
	}
	if !anyContainer {
		add("advanced.container is used only by an agent with \"isolation\": \"container\"")
	}
}

// checkAgentWritable refuses a layout where an agent could write what decides how it runs: the
// config file, the state folder (programs.json, devices.json), or an agent's secrets file, whose
// ANTHROPIC_BASE_URL sets Claude's allowed host (K3).
func checkAgentWritable(configPath, stateDir string, roots []string, defs []*agentDef, add func(string, ...any)) {
	abs, err := filepath.Abs(configPath)
	if err != nil {
		abs = configPath
	}
	regions := append([]string{filepath.Join(stateDir, "homes")}, roots...)
	if agentWritable(abs, regions) {
		add("the config file must not be inside a project folder or an agent's home: an agent could change it")
	}
	for _, r := range roots {
		if agentWritable(stateDir, []string{r}) {
			add("advanced.stateDir must not be inside a project folder (%s): an agent could add a device or change a program", r)
		}
	}
	for _, d := range defs {
		if d.secrets != "" && agentWritable(d.secrets, regions) {
			add("agents.%s.secrets must be outside the project folders and the agents' homes: an agent could change it", d.id)
		}
	}
}

// agentWritable reports whether an agent could change what path names: the file lies in one of the
// folders it writes, or the way to it goes through one (it could replace a link there). Links are
// followed, and the path is also checked as written.
func agentWritable(path string, regions []string) bool {
	if inAny(path, regions) {
		return true
	}
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		for _, r := range regions {
			if Within(p, filepath.Clean(r)) || holds(r, filepath.Dir(p)) {
				return true
			}
		}
		if p == filepath.Dir(p) {
			return false
		}
	}
}

func parseV2Agent(id string, entry, ad *jsonv.Value, add func(string, ...any)) *agentDef {
	what := "agents." + id
	if !agentIDPattern.MatchString(id) {
		add("%s: the id must match ^[a-z][a-z0-9-]{0,31}$", what)
		return nil
	}
	if id == assistantShellID {
		add("%s: the id is kept for the assistant's second runner; choose another id", what)
		return nil
	}
	if entry == nil || entry.Kind != jsonv.Object {
		add("%s must be an object (use {} for a known agent)", what)
		return nil
	}
	_, known := knownAgents[id]
	ok := true
	for _, k := range entry.Keys {
		if !v2AgentKeys[k] {
			add("%s.%s is not a known key", what, k)
			ok = false
		}
	}
	d := &agentDef{id: id, known: known}
	if cv := entry.Get("command"); !cv.IsNull() {
		switch {
		case known:
			add("%s.command is set by the gateway for %s; leave it out", what, id)
			ok = false
		default:
			d.command = parseArgvV2(cv, what+".command", add)
			// A container agent's program is found in its image, not on this machine.
			if len(d.command) > 0 && !filepath.IsAbs(d.command[0]) && entry.Get("isolation").IsNull() {
				add("%s.command[0] must be an absolute path to the program: the gateway does not search PATH", what)
				ok = false
			}
		}
	} else if !known {
		add("%s.command is required for an agent the gateway does not know (it knows bob, claude and assistant): the program and its arguments, as a list with an absolute path first", what)
		ok = false
	}
	if mv := entry.Get("model"); !mv.IsNull() {
		s, isStr := mv.StringValue()
		switch {
		case id != "assistant":
			add("%s.model is for the assistant only", what)
			ok = false
		case !isStr:
			add("%s.model must be the model server's address, for example http://localhost:8000/v1", what)
			ok = false
		default:
			d.model = s
		}
	}
	if id == "assistant" && d.model == "" {
		add("agents.assistant.model is required: the model server's address, for example http://localhost:8000/v1")
		ok = false
	}
	if iv := entry.Get("isolation"); !iv.IsNull() {
		if s, isStr := iv.StringValue(); !isStr || s != "container" {
			add("%s.isolation must be \"container\" or left out", what)
			ok = false
		} else {
			d.container = true
		}
	}
	if sv := entry.Get("secrets"); !sv.IsNull() {
		s, isStr := sv.StringValue()
		if !isStr || !filepath.IsAbs(s) {
			add("%s.secrets must be an absolute path to a NAME=value file", what)
			ok = false
		} else {
			d.secrets = s
		}
	}
	if hv := entry.Get("hosts"); !hv.IsNull() {
		if hv.Kind != jsonv.Array {
			add("%s.hosts must be a list of host names, or localhost:PORT", what)
			ok = false
		}
		for i, item := range hv.Arr {
			s, isStr := item.StringValue()
			if !isStr {
				add("%s.hosts[%d] must be a host name or localhost:PORT", what, i)
				ok = false
				continue
			}
			if err := checkHostEntry(s); err != nil {
				add("%s.hosts[%d] %s", what, i, err)
				ok = false
				continue
			}
			d.hosts = append(d.hosts, s)
		}
	}
	if ad != nil {
		if ad.Kind != jsonv.Object {
			add("advanced.agents.%s must be an object", id)
			ok = false
		} else {
			for _, k := range ad.Keys {
				if !v2AgentAdvancedKeys[k] {
					add("advanced.agents.%s.%s is not a known key", id, k)
					ok = false
				}
			}
			d.name, d.env, d.read, d.image = parseV2AgentAdvanced(id, ad, add)
		}
	}
	if d.container {
		// The sandbox's host and path lists do not apply to a container, so they are not accepted.
		switch {
		case id == "assistant":
			add("%s.isolation: the assistant runs only under the sandbox", what)
			ok = false
		case !entry.Get("hosts").IsNull():
			add("%s.hosts has no effect on a container agent: leave it out", what)
			ok = false
		case len(d.read) > 0:
			add("advanced.agents.%s.read has no effect on a container agent: leave it out", id)
			ok = false
		}
	} else if d.image != "" {
		add("advanced.agents.%s.image is used only with \"isolation\": \"container\"", id)
		ok = false
	}
	if !ok {
		return nil
	}
	return d
}

// parseV2AgentAdvanced reads the advanced settings of one agent: name, env, read and image.
func parseV2AgentAdvanced(id string, ad *jsonv.Value, add func(string, ...any)) (name string, env, read []string, image string) {
	what := "advanced.agents." + id
	if nv := ad.Get("name"); !nv.IsNull() {
		s, isStr := nv.StringValue()
		if !isStr || s == "" || len(s) > 64 {
			add("%s.name must be a non-empty string of at most 64 characters", what)
		} else {
			name = s
		}
	}
	if ev := ad.Get("env"); !ev.IsNull() {
		if ev.Kind != jsonv.Array {
			add("%s.env must be a list of environment variable names", what)
		}
		for i, item := range ev.Arr {
			s, isStr := item.StringValue()
			if !isStr || !envName.MatchString(s) || s == "HOME" || s == "PATH" {
				add("%s.env[%d] must be an environment variable name other than HOME or PATH", what, i)
				continue
			}
			env = append(env, s)
		}
	}
	if rv := ad.Get("read"); !rv.IsNull() {
		if rv.Kind != jsonv.Array {
			add("%s.read must be a list of absolute paths", what)
		}
		for i, item := range rv.Arr {
			s, isStr := item.StringValue()
			if !isStr || !filepath.IsAbs(s) || s == "/" || strings.ContainsAny(s, "*?[]") {
				add("%s.read[%d] must be an absolute path other than \"/\", with no glob characters", what, i)
				continue
			}
			read = append(read, filepath.Clean(s))
		}
	}
	if iv := ad.Get("image"); !iv.IsNull() {
		s, isStr := iv.StringValue()
		if !isStr || s == "" || s[0] == '-' {
			add("%s.image must name the project image", what)
		} else {
			image = s
		}
	}
	return name, env, read, image
}

// parseArgvV2 reads an argv array of non-empty strings.
func parseArgvV2(v *jsonv.Value, what string, add func(string, ...any)) []string {
	if v.Kind != jsonv.Array || len(v.Arr) == 0 {
		add("%s must be a non-empty list of strings (no shell string)", what)
		return nil
	}
	var out []string
	for _, item := range v.Arr {
		s, isStr := item.StringValue()
		if !isStr || s == "" {
			add("%s must be a non-empty list of strings (no shell string)", what)
			return nil
		}
		out = append(out, s)
	}
	return out
}

// v2RunnerEntry is the runner entry for one agent in the version 1 tree: its command, variables,
// secrets, hosts and readable paths, or for a container agent its image and own runner block.
func v2RunnerEntry(d *agentDef, progs map[string]Program, testHost bool, stateDir string, adv *jsonv.Value, add func(string, ...any)) *jsonv.Value {
	what := "agents." + d.id
	failed := false // an error above already explains a missing host
	report := add
	add = func(format string, args ...any) {
		failed = true
		report(format, args...)
	}
	var command, env, read, hosts []string
	name := d.name
	if d.known {
		kid := d.id
		if kid == assistantShellID {
			kid = "assistant" // the shell runner runs the assistant's program
		}
		k := knownAgents[kid]
		if name == "" {
			name = k.name
		}
		program := k.program // a container finds it in its image
		if !d.container {
			p, ok := progs[k.program]
			if progs != nil && !ok {
				add("programs.json has no %s program for %s: run acpcode-gateway setup", k.program, what)
			}
			program = p.Path
			read = append(read, p.Read...)
		}
		command = append([]string{program}, k.args...)
		env = append(env, k.env...)
		hosts = append(hosts, k.hosts...)
		switch d.id {
		case "claude":
			if d.container {
				break
			}
			h, err := claudeHost(d.secrets)
			if err != nil {
				add("%s.secrets: %s", what, err)
			} else {
				hosts = []string{h}
			}
		case "assistant", assistantShellID:
			if d.model != "" {
				h, err := hostFromURL(d.model)
				switch {
				case err != nil:
					add("%s.model %s", what, err)
				case !sandboxHost(h):
					add("%s.model must name a host, not an IP address: the sandbox allows host names only, and localhost for a server on this machine", what)
				default:
					hosts = append(hosts, h)
				}
			}
			if key := savedKeyEnv(stateDir, add); key != "" {
				env = append(env, key)
			}
		}
	} else {
		command = d.command
		env = []string{"PATH", "HOME"}
	}
	env = append(env, d.env...)
	read = append(read, d.read...)
	hosts = append(hosts, d.hosts...)

	entry := jsonv.Obj()
	if name == "" {
		name = d.id
	}
	entry.Set("name", jsonv.Str(name))
	entry.Set("command", strs(command))
	entry.Set("envPassthrough", strs(uniq(env)))
	if d.secrets != "" {
		entry.Set("secretsFile", jsonv.Str(d.secrets))
	}
	if d.container {
		image := d.image
		if image == "" {
			image = stringOf(adv.Get("container").Get("image"))
		}
		if image == "" {
			add("%s needs an image: set advanced.container.image, or advanced.agents.%s.image", what, d.id)
		}
		entry.Set("image", jsonv.Str(image))
		entry.Set("runner", containerBlock(adv, progs, add))
		return entry
	}
	if testHost {
		return entry
	}
	if len(hosts) == 0 && !failed {
		add("%s needs at least one host the agent may reach: list one in hosts", what)
	}
	entry.Set("allowedDomains", strs(uniq(hosts)))
	entry.Set("allowRead", strs(uniq(read)))
	if !PortsOnly(command) {
		// Bob and Claude Code keep every local port until their probe passes (D-175): their own
		// runner block says so, and the ports-only agents get the narrow setting.
		entry.Set("runner", obj("kind", jsonv.Str("srt"), "allowLocalBinding", boolValue(true)))
	}
	return entry
}

// v2SharedRunner is the runner block the agents without a block of their own use.
func v2SharedRunner(defs []*agentDef, progs map[string]Program, testHost bool, adv *jsonv.Value, add func(string, ...any)) *jsonv.Value {
	if testHost {
		return obj("kind", jsonv.Str("host"), "allowHost", boolValue(true))
	}
	for _, d := range defs {
		if !d.container {
			r := obj("kind", jsonv.Str("srt"))
			if p, ok := progs["srt"]; ok {
				r.Set("srt", jsonv.Str(p.Path))
				if len(p.Read) > 0 {
					// The stdio MCP servers' sandbox reads these (SandboxRunner, D-147). Every
					// agent has a list of its own, so no agent takes them.
					r.Set("allowRead", strs(p.Read))
				}
			}
			return r
		}
	}
	return containerBlock(adv, progs, add)
}

// containerBlock is the runner block of a container runner, with the tool's stored path. The image
// is set on the agent, not here.
func containerBlock(adv *jsonv.Value, progs map[string]Program, add func(string, ...any)) *jsonv.Value {
	c := adv.Get("container")
	kind := containerKind(progs)
	r := obj("kind", jsonv.Str(kind))
	tool := "container"
	if kind == "podman" {
		tool = "podman"
	}
	r.Set(tool, jsonv.Str(progs[tool].Path))
	if dns := c.Get("dns"); !dns.IsNull() {
		if kind != "apple" {
			add("advanced.container.dns is used by Apple containers only")
		}
		r.Set("dns", dns)
	}
	if u := c.Get("uid"); !u.IsNull() {
		r.Set("containerUid", u)
	}
	if g := c.Get("gid"); !g.IsNull() {
		r.Set("containerGid", g)
	}
	return r
}

// containerKind is the container runner: the tool programs.json names.
func containerKind(progs map[string]Program) string {
	if _, ok := progs["podman"]; ok {
		return "podman"
	}
	return "apple"
}

// v2Productivity makes the productivity block for the assistant. The workspace defaults to a folder
// named workspace inside the first project root; the time zone defaults to this machine's.
func v2Productivity(adv *jsonv.Value, projects string, proxy int64, add func(string, ...any)) *jsonv.Value {
	pv := adv.Get("productivity")
	if !pv.IsNull() && pv.Kind != jsonv.Object {
		add("advanced.productivity must be an object")
		pv = nil
	}
	if pv != nil {
		for _, k := range pv.Keys {
			if !v2ProductivityKeys[k] {
				add("advanced.productivity.%s is not a known key", k)
			}
		}
	}
	p := obj("runner", jsonv.Str("assistant"), "shellRunner", jsonv.Str(assistantShellID), "proxyPort", num(proxy))
	for _, k := range []string{"workspace", "timezone", "workingHours", "earlyBefore", "refreshSeconds", "proposalRetentionDays", "runners"} {
		if v := pv.Get(k); !v.IsNull() {
			p.Set(k, v)
		}
	}
	if p.Get("workspace").IsNull() && projects != "" {
		p.Set("workspace", jsonv.Str(filepath.Join(projects, "workspace")))
	}
	if p.Get("timezone").IsNull() {
		p.Set("timezone", jsonv.Str(machineZone()))
	}
	if p.Get("workingHours").IsNull() {
		p.Set("workingHours", strs([]string{defaultWorkStart, defaultWorkEnd}))
	}
	if p.Get("earlyBefore").IsNull() {
		p.Set("earlyBefore", jsonv.Str("08:00"))
	}
	if p.Get("refreshSeconds").IsNull() {
		p.Set("refreshSeconds", num(900))
	}
	if p.Get("proposalRetentionDays").IsNull() {
		p.Set("proposalRetentionDays", num(7))
	}
	return p
}

// machineZone is this Mac's (or host's) IANA time zone name, or UTC when none can be read.
func machineZone() string {
	if tz := os.Getenv("TZ"); tz != "" {
		if _, err := time.LoadLocation(tz); err == nil && tz != "Local" {
			return tz
		}
	}
	return systemZone()
}

// systemZone is the time zone set on this machine, which a gateway started by launchd or systemd
// sees: TZ is a setting of one shell.
func systemZone() string {
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if _, after, ok := strings.Cut(target, "zoneinfo/"); ok {
			if _, err := time.LoadLocation(after); err == nil {
				return after
			}
		}
	}
	return "UTC"
}

// savedKeyEnv is the variable that holds the workspace model's key, from the model settings that
// setup saved (ompmodel). "" when none are saved, or the key needs none.
func savedKeyEnv(stateDir string, add func(string, ...any)) string {
	s, saved, err := ompmodel.Load(stateDir)
	if err != nil {
		add("the saved model settings in %s cannot be read: %v", stateDir, err)
		return ""
	}
	if !saved {
		return ""
	}
	return s.KeyEnv
}

// stringOf is the text of a JSON string, or "" for anything else.
func stringOf(v *jsonv.Value) string {
	s, _ := v.StringValue()
	return s
}

// sandboxHost reports whether srt can allow this host from a URL: a host name, or localhost with a
// port. srt reads an IP address as an address range, so it cannot be a name in the list.
func sandboxHost(h string) bool {
	name, _, _ := strings.Cut(h, ":")
	return name == "localhost" || net.ParseIP(name) == nil && srtDomainPattern.MatchString(h) && !allDigitsTLD(name)
}

// claudeHost is the host Claude Code reaches: the host of ANTHROPIC_BASE_URL in its secrets file,
// else api.anthropic.com. Only the host is kept; the value is never shown.
func claudeHost(secretsPath string) (string, error) {
	if secretsPath == "" {
		return claudeDefaultHost, nil
	}
	secrets, err := ReadSecretsFile(secretsPath)
	if err != nil {
		return "", err
	}
	for _, s := range secrets {
		if s.Name == "ANTHROPIC_BASE_URL" && s.Value != "" {
			h, err := hostFromURL(s.Value)
			if err != nil {
				return "", fmt.Errorf("ANTHROPIC_BASE_URL %w", err)
			}
			if !sandboxHost(h) {
				return "", errors.New("ANTHROPIC_BASE_URL must name a host, not an IP address: the sandbox allows host names only")
			}
			return h, nil
		}
	}
	return claudeDefaultHost, nil
}

// validAddress is host or host:port, with no scheme, path or user.
func validAddress(s string) bool {
	if strings.ContainsAny(s, "/@?# ") || strings.Contains(s, "://") {
		return false
	}
	host, port, hasPort := strings.Cut(s, ":")
	if host == "" {
		return false
	}
	if hasPort {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	return net.ParseIP(host) != nil || srtDomainPattern.MatchString(host) || host == "localhost"
}

// configFolder is the folder of the config file, with links followed.
func configFolder(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	return filepath.Dir(abs)
}

// v2Names turns the key names of the expanded tree in Validate's messages into the version 2 keys a
// person wrote (simplify-build-plan 2.2). Order matters: longer names come first.
var v2Names = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`runners\.assistant-shell\b`), "runners.assistant"},
	{regexp.MustCompile(`runners\.([a-z0-9-]+)\.secretsFile`), "agents.$1.secrets"},
	{regexp.MustCompile(`runners\.([a-z0-9-]+)\.allowedDomains(\[\d+\])?`), "agents.$1.hosts (or its model or ANTHROPIC_BASE_URL)"},
	{regexp.MustCompile(`runners\.([a-z0-9-]+)\.(allowRead|image|name)`), "advanced.agents.$1.$2"},
	{regexp.MustCompile(`runners\.([a-z0-9-]+)\.envPassthrough`), "advanced.agents.$1.env"},
	{regexp.MustCompile(`runners\.([a-z0-9-]+)\.runner\.`), "advanced.container."},
	{regexp.MustCompile(`runners\.([a-z0-9-]+)`), "agents.$1"},
	{regexp.MustCompile(`advanced\.agents\.([a-z0-9-]+)\.allowRead`), "advanced.agents.$1.read"},
	{regexp.MustCompile(`\brunner\.srt\b`), "programs.srt.path in programs.json"},
	{regexp.MustCompile(`\brunner\.allowedDomains\b`), "agents.<id>.hosts"},
	{regexp.MustCompile(`\brunner\.`), "advanced.container."},
	{regexp.MustCompile(`projects\.roots\[0\]`), "projects"},
	{regexp.MustCompile(`\(projects\.roots\)`), "(projects)"},
	{regexp.MustCompile(`\bstateDir\b`), "advanced.stateDir"},
	{regexp.MustCompile(`\blisten\.port\b`), "advanced.ports.listen"},
	{regexp.MustCompile(`\b(mcpProxyPort|productivity\.proxyPort)\b`), "advanced.ports.proxy"},
	{regexp.MustCompile(`\bproductivity\.(runner|shellRunner)\b`), "agents.assistant"},
	{regexp.MustCompile(`(^|\s)(productivity|push|connector|git|limits|builder)\.`), "${1}advanced.$2."},
}

var rootIndex = regexp.MustCompile(`projects\.roots\[(\d+)\]`)

// v2Error renames the keys in an error from Validate of a version 2 file. defaultWorkspace is the
// workspace folder the gateway chose, "" when the file names one.
func v2Error(err error, defaultWorkspace string) error {
	var e *Error
	if !errors.As(err, &e) {
		return err
	}
	out := make([]string, len(e.Errors))
	for i, m := range e.Errors {
		m = rootIndex.ReplaceAllStringFunc(m, func(s string) string {
			n, _ := strconv.Atoi(rootIndex.FindStringSubmatch(s)[1])
			if n == 0 {
				return "projects"
			}
			return fmt.Sprintf("advanced.moreProjects[%d]", n-1)
		})
		for _, r := range v2Names {
			m = r.re.ReplaceAllString(m, r.with)
		}
		if defaultWorkspace != "" && strings.HasPrefix(m, "advanced.productivity.workspace ") {
			m += fmt.Sprintf(" (the assistant's workspace is %s: make that folder, or set advanced.productivity.workspace)", defaultWorkspace)
		}
		if !slices.Contains(out[:i], m) {
			out[i] = m
		}
	}
	return &Error{slices.DeleteFunc(out, func(s string) bool { return s == "" })}
}

// loadV2 expands a version 2 file and checks it, with errors in its own key names.
// Check reads a version 2 file that is not on disk yet, the way the gateway will read it from
// configPath. programs is the programs.json that goes with it. The workspace folder may be missing.
// Setup uses it, so it never writes a file that does not load.
func Check(text []byte, configPath string, programs []byte) (*Config, error) {
	raw, err := jsonv.Parse(text)
	if err != nil {
		return nil, &Error{[]string{fmt.Sprintf("the new config is not valid JSON: %v", err)}}
	}
	return loadV2(raw, configPath, func(stateDir string, roots []string, _ bool) (map[string]Program, error) {
		return parsePrograms(programs, stateDir, roots)
	}, true)
}

func loadV2(raw *jsonv.Value, configPath string, readPrograms readProgramsFunc, mayMake bool) (*Config, error) {
	expanded, err := expandV2(raw, configPath, readPrograms)
	if err != nil {
		return nil, err
	}
	cfg, err := validate(expanded, true, mayMake)
	if err != nil {
		def := ""
		if raw.Get("advanced").Get("productivity").Get("workspace").IsNull() {
			def, _ = expanded.Get("productivity").Get("workspace").StringValue()
		}
		return nil, v2Error(err, def)
	}
	return cfg, nil
}

// fileVersion is the version a config file declares: 1 when it does not say (the old form).
func fileVersion(raw *jsonv.Value) (int64, error) {
	v := raw.Get("version")
	if v.IsNull() {
		return 1, nil
	}
	n, ok := v.Int()
	if !ok || (n != 1 && n != 2) {
		return 0, errors.New("version must be 1 (the old form) or 2")
	}
	return n, nil
}

// --- small helpers for building the tree ---

func obj(pairs ...any) *jsonv.Value {
	v := jsonv.Obj()
	for i := 0; i+1 < len(pairs); i += 2 {
		v.Set(pairs[i].(string), pairs[i+1].(*jsonv.Value))
	}
	return v
}

func num(n int64) *jsonv.Value {
	return &jsonv.Value{Kind: jsonv.Number, Num: strconv.FormatInt(n, 10)}
}

func boolValue(b bool) *jsonv.Value { return &jsonv.Value{Kind: jsonv.Bool, B: b} }

func strs(items []string) *jsonv.Value {
	a := &jsonv.Value{Kind: jsonv.Array, Arr: []*jsonv.Value{}}
	for _, s := range items {
		a.Arr = append(a.Arr, jsonv.Str(s))
	}
	return a
}

func uniq(items []string) []string {
	var out []string
	for _, s := range items {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}
