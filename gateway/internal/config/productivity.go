package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"acpcode/gateway/internal/harness"
	"acpcode/gateway/internal/jsonv"
)

// Productivity is the optional productivity block (productivity-area-plan 4.5). It names one
// workspace folder inside a project root, the two omp runners that work there (one without and
// one with the shell), the local proxy port, and the working-day settings. Nil when the block is
// absent: the feature is off and nothing else changes.
type Productivity struct {
	Workspace             string   `json:"workspace"`         // links followed, strictly inside a project root
	Runner                string   `json:"runner"`            // the omp runner without the shell
	ShellRunner           string   `json:"shellRunner"`       // the omp runner that may run shell commands
	Runners               []string `json:"runners,omitempty"` // more workspace runners, each a known harness (D-164); see harness.Detect
	ProxyPort             int      `json:"proxyPort"`
	Timezone              string   `json:"timezone"`     // IANA name, loaded with time.LoadLocation
	WorkingStart          string   `json:"workingStart"` // "HH:MM", 24-hour
	WorkingEnd            string   `json:"workingEnd"`   // "HH:MM", 24-hour, after WorkingStart
	EarlyBefore           string   `json:"earlyBefore"`  // "HH:MM"
	RefreshSeconds        int      `json:"refreshSeconds"`
	ProposalRetentionDays int      `json:"proposalRetentionDays"`
}

// Upper bounds, so later arithmetic on these values cannot overflow a time.Duration (a retention
// that wraps negative would expire everything at once).
const (
	maxRefreshSeconds        = 86400
	maxProposalRetentionDays = 3650
)

var productivityKeys = map[string]bool{
	"workspace": true, "runner": true, "shellRunner": true, "runners": true, "proxyPort": true, "timezone": true,
	"workingHours": true, "earlyBefore": true, "refreshSeconds": true, "proposalRetentionDays": true,
}

var clockTime = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// productivityCheck is what the block is checked against: the parts of the config it refers to.
type productivityCheck struct {
	runner        Runner
	runners       []AgentRunner
	roots         []string
	stateDir      string
	listenPort    int64
	connectorPort int
	// mayMake lets the workspace folder be missing, when the folder above it is there: setup checks
	// a file before it makes the folder.
	mayMake bool
}

// validateProductivity checks the productivity block. A null or missing block is off (nil, no
// errors). Every problem found is returned, each naming its field.
func validateProductivity(v *jsonv.Value, in productivityCheck) (*Productivity, []string) {
	if v.IsNull() {
		return nil, nil
	}
	if v.Kind != jsonv.Object {
		return nil, []string{"productivity must be an object (or left out to turn the productivity area off)"}
	}
	var errs []string
	add := func(format string, args ...any) { errs = append(errs, fmt.Sprintf(format, args...)) }
	for _, k := range v.Keys {
		if !productivityKeys[k] {
			add("productivity.%s is not a known key", k)
		}
	}

	p := &Productivity{}
	ok := true

	// workspace: an existing folder strictly inside a project root, apart from the state folder.
	if ws, isStr := v.Get("workspace").StringValue(); !isStr || !filepath.IsAbs(ws) {
		add("productivity.workspace must be an absolute path to the workspace folder inside a project root")
		ok = false
	} else if real, msg := checkWorkspace(filepath.Clean(ws), in.roots, in.stateDir, in.mayMake); msg != "" {
		add("productivity.workspace %s", msg)
		ok = false
	} else {
		p.Workspace = real
	}

	// The two runners must exist and be omp commands.
	runnerID := func(key string, dst *string) {
		id, isStr := v.Get(key).StringValue()
		if !isStr || id == "" {
			add("productivity.%s must name a configured runner id", key)
			ok = false
			return
		}
		*dst = id
		r, found := findRunner(in.runners, id)
		if !found {
			add("productivity.%s names runner \"%s\", which the config does not list", key, id)
			ok = false
			return
		}
		// Exactly [omp, "acp"]: omp's runtime flags outrank the --config overlay the gateway
		// writes (D-146), so any extra argument could turn approvals off.
		if len(r.Command) != 2 || filepath.Base(r.Command[0]) != "omp" || r.Command[1] != "acp" {
			add("productivity.%s must name a runner whose command is omp: exactly [\"omp\", \"acp\"], or an absolute path to omp and \"acp\"", key)
			ok = false
			return
		}
		// The workspace runs only under the srt sandbox, with local binding for the model proxy (D-138).
		// Each runner is checked on its own block (D-167).
		if r.Runner.Kind != "srt" {
			add("productivity.%s: runner \"%s\" needs runner.kind \"srt\" (the omp runners run only under the sandbox)", key, id)
			ok = false
		} else if !r.Runner.AllowLocalBinding && !r.PortsOnly {
			add("productivity.%s: runner \"%s\" needs localhost access: runner.allowLocalBinding true, or the version 2 ports-only setting (omp reaches its model proxy on localhost)", key, id)
			ok = false
		}
		regions := append([]string{in.stateDir}, in.roots...)
		if bin := r.Command[0]; bin != "omp" && (!filepath.IsAbs(bin) || inAny(bin, regions)) {
			add("productivity.%s: the omp command must be \"omp\" or an absolute path outside the project roots and the state folder (an agent could replace it)", key)
			ok = false
		}
		if r.SecretsFile != "" && inAny(r.SecretsFile, in.roots) {
			add("productivity.%s: the runner's secretsFile must lie outside the project roots", key)
			ok = false
		}
		// allowRead is allowed back over the sandbox's denial of the state folder, which holds the
		// MCP server secrets, the tool rules and the database (D-139).
		for _, path := range r.AllowRead {
			if in.stateDir != "" && (holds(path, in.stateDir) || holds(in.stateDir, path)) {
				add("productivity.%s: the runner's allowRead must not contain or lie inside the state folder", key)
				ok = false
				break
			}
		}
	}
	runnerID("runner", &p.Runner)
	runnerID("shellRunner", &p.ShellRunner)
	if p.Runner != "" && p.Runner == p.ShellRunner {
		add("productivity.shellRunner must differ from productivity.runner (one of them has no shell)")
		ok = false
	}

	// runners: more workspace runners (D-164). Each is a srt runner with local binding, its command
	// must name a known harness, and the same path rules as the omp runners apply. Bob is refused.
	if list := v.Get("runners"); !list.IsNull() {
		if list.Kind != jsonv.Array {
			add("productivity.runners must be a list of runner ids")
			ok = false
		}
		seen := map[string]bool{}
		for _, item := range list.Arr {
			id, isStr := item.StringValue()
			if !isStr || id == "" {
				add("productivity.runners must hold runner ids (strings)")
				ok = false
				continue
			}
			if seen[id] {
				add("productivity.runners names runner \"%s\" twice", id)
				ok = false
				continue
			}
			seen[id] = true
			if msg := checkWorkspaceRunner(id, in); msg != "" {
				add("%s", msg)
				ok = false
				continue
			}
			p.Runners = append(p.Runners, id)
		}
	}

	// proxyPort: a port that no other listener uses.
	port, isInt := v.Get("proxyPort").Int()
	switch {
	case !isInt || port < 1 || port > 65535:
		add("productivity.proxyPort must be an integer from 1 to 65535")
		ok = false
	case port == in.listenPort:
		add("productivity.proxyPort must differ from listen.port")
		ok = false
	case int(port) == in.connectorPort:
		add("productivity.proxyPort must differ from connector.port")
		ok = false
	default:
		p.ProxyPort = int(port)
	}

	// timezone: an IANA name the system knows.
	if tz, isStr := v.Get("timezone").StringValue(); !isStr || tz == "" || tz == "Local" {
		add("productivity.timezone must be an IANA time zone name, for example \"Europe/London\"")
		ok = false
	} else if _, err := time.LoadLocation(tz); err != nil {
		add("productivity.timezone must be a time zone the system knows, for example \"Europe/London\"")
		ok = false
	} else {
		p.Timezone = tz
	}

	// workingHours: exactly [start, end], both HH:MM, start before end.
	if wh := v.Get("workingHours"); wh.Kind != jsonv.Array || len(wh.Arr) != 2 {
		add("productivity.workingHours must be two times, [\"HH:MM\", \"HH:MM\"]")
		ok = false
	} else {
		start, sOK := wh.Arr[0].StringValue()
		end, eOK := wh.Arr[1].StringValue()
		switch {
		case !sOK || !clockTime.MatchString(start) || !eOK || !clockTime.MatchString(end):
			add("productivity.workingHours must be two times in HH:MM, 24-hour")
			ok = false
		case clockMinutes(end) <= clockMinutes(start):
			add("productivity.workingHours must end after it starts")
			ok = false
		default:
			p.WorkingStart, p.WorkingEnd = start, end
		}
	}

	if e, isStr := v.Get("earlyBefore").StringValue(); !isStr || !clockTime.MatchString(e) {
		add("productivity.earlyBefore must be a time in HH:MM, 24-hour")
		ok = false
	} else {
		p.EarlyBefore = e
	}

	for _, item := range []struct {
		key string
		max int64
		dst *int
	}{
		{"refreshSeconds", maxRefreshSeconds, &p.RefreshSeconds},
		{"proposalRetentionDays", maxProposalRetentionDays, &p.ProposalRetentionDays},
	} {
		n, isInt := v.Get(item.key).Int()
		if !isInt || n < 1 || n > item.max {
			add("productivity.%s must be a positive integer, at most %d", item.key, item.max)
			ok = false
			continue
		}
		*item.dst = int(n)
	}

	if len(errs) > 0 || !ok {
		return nil, errs
	}
	return p, nil
}

// checkWorkspace returns the workspace with links followed, or the reason it is refused. The agent
// can write everything in the workspace, so it must not be, or contain, a project root or the state
// folder. A workspace that cannot be resolved is refused: the gateway cannot check it.
func checkWorkspace(ws string, roots []string, stateDir string, mayMake bool) (string, string) {
	real, err := filepath.EvalSymlinks(ws)
	toMake := false
	if _, lerr := os.Lstat(ws); err != nil && mayMake && errors.Is(lerr, fs.ErrNotExist) {
		var above string
		if above, err = filepath.EvalSymlinks(filepath.Dir(ws)); err == nil {
			real, toMake = filepath.Join(above, filepath.Base(ws)), true
		}
	}
	if err != nil {
		return "", "cannot be resolved; the folder must exist inside a project root"
	}
	if info, err := os.Stat(real); !toMake && (err != nil || !info.IsDir()) {
		return "", "must be a folder"
	}
	if !inAny(real, roots) {
		return "", "must be inside a project root (projects.roots), with links followed"
	}
	for _, root := range roots {
		if holds(real, root) {
			return "", "must be a folder below a project root, not a project root or a folder that contains one"
		}
	}
	if stateDir != "" && (holds(real, stateDir) || holds(stateDir, real)) {
		return "", "must not contain or lie inside the state folder (stateDir)"
	}
	return real, ""
}

// inAny reports whether path is, or lies inside, one of dirs.
func inAny(path string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(d string) bool { return d != "" && holds(d, path) })
}

// holds reports whether path is dir or lies inside it, with links followed. It also compares the
// files themselves, because a Mac's file system ignores case and a text comparison does not.
func holds(dir, path string) bool {
	dir, path = resolvedPrefix(dir), resolvedPrefix(path)
	if Within(path, dir) {
		return true
	}
	want, err := os.Stat(dir)
	if err != nil {
		return false
	}
	for {
		if got, err := os.Stat(path); err == nil && os.SameFile(want, got) {
			return true
		}
		up := filepath.Dir(path)
		if up == path {
			return false
		}
		path = up
	}
}

// resolvedPrefix follows links in the longest part of path that exists (the state folder may not
// exist yet).
func resolvedPrefix(path string) string {
	path = filepath.Clean(path)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	up := filepath.Dir(path)
	if up == path {
		return path
	}
	return filepath.Join(resolvedPrefix(up), filepath.Base(path))
}

func findRunner(runners []AgentRunner, id string) (AgentRunner, bool) {
	for _, r := range runners {
		if r.ID == id {
			return r, true
		}
	}
	return AgentRunner{}, false
}

// clockMinutes turns a checked HH:MM text into minutes after midnight.
func clockMinutes(s string) int {
	h, m, _ := strings.Cut(s, ":")
	var hh, mm int
	fmt.Sscanf(h, "%d", &hh)
	fmt.Sscanf(m, "%d", &mm)
	return hh*60 + mm
}

// checkWorkspaceRunner checks one runner of productivity.runners. It returns the problem, or "".
func checkWorkspaceRunner(id string, in productivityCheck) string {
	r, found := findRunner(in.runners, id)
	if !found {
		return fmt.Sprintf("productivity.runners names runner \"%s\", which the config does not list", id)
	}
	if _, err := harness.Detect(r.Command); err != nil {
		return fmt.Sprintf("productivity.runners: runner \"%s\": %s", id, err)
	}
	if r.Runner.Kind != "srt" {
		return fmt.Sprintf("productivity.runners: runner \"%s\" needs runner.kind \"srt\" (workspace runners run only under the sandbox)", id)
	}
	if !r.Runner.AllowLocalBinding && !r.PortsOnly {
		return fmt.Sprintf("productivity.runners: runner \"%s\" needs localhost access: runner.allowLocalBinding true, or the version 2 ports-only setting (the harness reaches its model proxy on localhost)", id)
	}
	regions := append([]string{in.stateDir}, in.roots...)
	if bin := r.Command[0]; filepath.IsAbs(bin) && inAny(bin, regions) {
		return fmt.Sprintf("productivity.runners: runner \"%s\": the command must lie outside the project roots and the state folder (an agent could replace it)", id)
	}
	if r.SecretsFile != "" && inAny(r.SecretsFile, in.roots) {
		return fmt.Sprintf("productivity.runners: runner \"%s\": the secretsFile must lie outside the project roots", id)
	}
	for _, path := range r.AllowRead {
		if in.stateDir != "" && (holds(path, in.stateDir) || holds(in.stateDir, path)) {
			return fmt.Sprintf("productivity.runners: runner \"%s\": allowRead must not contain or lie inside the state folder", id)
		}
	}
	return ""
}

// ShellOf names the runner that id is the shell variant of, or "" (simplify 5, D-179). The
// productivity shell runner is the same agent as the productivity runner with shell commands on, so
// it is never offered as an agent of its own: the app reaches it through a switch.
func (c *Config) ShellOf(id string) string {
	if c.Productivity == nil || id == "" || id != c.Productivity.ShellRunner {
		return ""
	}
	return c.Productivity.Runner
}
