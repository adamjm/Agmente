package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
)

// agentNames are the three agents a version 2 file knows, with the words shown to the person.
var agentNames = map[string]string{
	"bob":       "Bob (IBM Bob Shell)",
	"claude":    "Claude Code",
	"assistant": "Assistant (oh-my-pi 19, for the productivity area)",
}

// agentOrder is the order the agents are offered in.
var agentOrder = []string{"bob", "claude", "assistant"}

// editConfig is the version 2 file: doc, which is the file as it was (empty for a new machine),
// with the answers put in. Keys keep their places, and what setup does not ask about stays. The
// agents keep the order they were given, because the first one is the default.
func editConfig(doc *jsonv.Value, projects, address string, agents *jsonv.Value) ([]byte, error) {
	if doc.Get("version") == nil {
		doc.Set("version", &jsonv.Value{Kind: jsonv.Number, Num: "2"})
	}
	doc.Set("projects", jsonv.Str(projects))
	if address == "" {
		doc = without(doc, "address")
	} else {
		doc.Set("address", jsonv.Str(address))
	}
	doc.Set("agents", agents)
	if adv := doc.Get("advanced"); adv != nil {
		// A setting of an agent that left would be refused as unused.
		if own := adv.Get("agents"); own != nil {
			for _, id := range own.Keys {
				if agents.Get(id) == nil {
					own = without(own, id)
				}
			}
			adv = setOrDrop(adv, "agents", own)
		}
		if agents.Get("assistant") == nil {
			adv = without(adv, "productivity")
		}
		if !slices.ContainsFunc(agents.Keys, func(id string) bool { return agents.Get(id).Get("isolation") != nil }) {
			adv = without(adv, "container")
		}
		doc = setOrDrop(doc, "advanced", adv)
	}
	return render(doc)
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

// setOrDrop sets an object member, or leaves the key out when the object is empty.
func setOrDrop(v *jsonv.Value, key string, member *jsonv.Value) *jsonv.Value {
	if len(member.Keys) == 0 {
		return without(v, key)
	}
	v.Set(key, member)
	return v
}

// programsDoc is programs.json (simplify-build-plan 2.2).
type programsDoc struct {
	Version  int                       `json:"version"`
	Programs map[string]config.Program `json:"programs"`
}

// storedPrograms is what programs.json held, nothing when there is none or it cannot be read.
func storedPrograms(data []byte) map[string]config.Program {
	var d programsDoc
	_ = json.Unmarshal(data, &d)
	return d.Programs
}

// programNames lists the programs the chosen agents run on this Mac, by the names programs.json
// uses. An agent in a container has its program in the image.
func programNames(env Env, stored map[string]config.Program, agents *jsonv.Value, sandboxed bool) []string {
	var names []string
	if sandboxed {
		names = append(names, "srt")
	}
	contained := false
	for _, id := range agents.Keys {
		if agents.Get(id).Get("isolation") != nil {
			contained = true
			continue
		}
		switch id {
		case "bob":
			names = append(names, "bob")
		case "claude":
			names = append(names, "claude-agent-acp")
			if _, err := locate(env, stored, "claude"); err == nil {
				names = append(names, "claude")
			}
		case "assistant":
			names = append(names, "omp")
		}
	}
	// A container agent needs the tool that runs its container: the one on file, else the one this
	// machine has (Apple's container on a Mac, podman on Linux).
	if contained {
		tool := "podman"
		if _, ok := stored[tool]; !ok {
			if _, err := locate(env, stored, "container"); err == nil {
				tool = "container"
			}
		}
		names = append(names, tool)
	}
	return names
}

// programsText is the new programs.json. A program on file stays while it can still be used. Others
// are found once and checked, and what the sandbox must read for each is worked out (2.2). Nothing
// on file is taken away, so a run that stops before the config changes leaves the old one working.
func programsText(env Env, g guard, stored map[string]config.Program, names []string) ([]byte, error) {
	out := map[string]config.Program{}
	for name, p := range stored {
		out[name] = p
	}
	for _, name := range names {
		if p, ok := out[name]; ok && usableProgram(env, g, name, p.Path) == nil {
			continue
		}
		path, err := findProgram(env, name)
		if err != nil {
			return nil, err
		}
		if err := usableProgram(env, g, name, path); err != nil {
			return nil, err
		}
		reads, err := allowReadFor(programsFor(env, path), g)
		if err != nil {
			return nil, err
		}
		out[name] = config.Program{Path: path, Read: reads}
	}
	b, err := json.MarshalIndent(programsDoc{Version: 1, Programs: out}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// usableProgram says why the sandbox cannot run this program.
func usableProgram(env Env, g guard, name, path string) error {
	if !executable(path) {
		return refuse("%s is not an executable program", path)
	}
	for _, root := range g.roots {
		if overlaps(root, path) {
			return refuse("%s at %s is inside the project folder %s: the agent could replace it. Install %s outside the projects folder, then run setup again", name, path, root, name)
		}
	}
	if why := shimOf(env, path, g.home); why != "" {
		return refuse("%s at %s is %s: the sandbox cannot follow it to the real program. Install %s directly, then run setup again", name, path, why, name)
	}
	if name == "omp" { // the gateway starts only version 19 (D-146)
		if _, err := ompVersion(env, path); err != nil {
			return err
		}
	}
	return nil
}

// checkProjects says why a projects folder cannot be used, in words a person can act on.
func checkProjects(path, home string) error {
	if path == "" {
		return errors.New("type the folder that holds your projects")
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("%s is not a full path: start it with /", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("there is no folder at %s: make it first, or type another path", path)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is a file, not a folder", path)
	}
	if home != "" && (config.AtOrAboveHome(path, home) || folderHolds(path, home)) {
		return fmt.Errorf("%s is your home folder or holds it: choose a folder inside it, such as %s", path, filepath.Join(home, "Projects"))
	}
	return nil
}

// expandHome turns a leading ~ into the home folder.
func expandHome(path, home string) string {
	if home != "" && (path == "~" || strings.HasPrefix(path, "~/")) {
		return home + path[1:]
	}
	return path
}

// checkAddress accepts host or host:port, with no scheme, path, query or user name.
func checkAddress(s string) error {
	if strings.ContainsAny(s, "/?#@ ") || strings.Contains(s, "://") {
		return errors.New("write only the host name and port, such as gateway.example.com:8443: no http://, no path")
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		host, port = s, ""
	}
	if host == "" || !strings.ContainsAny(s, ".:") {
		// A bare word is more likely an answer to another question, such as "no".
		return errors.New("write the host name, such as gateway.example.com:8443")
	}
	if port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return errors.New("the port must be a number from 1 to 65535")
		}
	}
	return nil
}

// checkSecrets says why a secrets file cannot be used. It must hold NAME=value lines, one of them
// the name asked for. No value is shown.
func checkSecrets(path string, roots []string, name string) error {
	if path == "" {
		return errors.New("type the path of the file")
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("%s is not a full path: start it with /", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("there is no file at %s", path)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a plain file", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s can be read by others: make it private with chmod 600 %s", path, path)
	}
	for _, r := range roots {
		if folderHolds(r, path) {
			return fmt.Errorf("%s is inside your projects folder: move it outside, so the agent cannot read or change it", path)
		}
	}
	secrets, err := config.ReadSecretsFile(path)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if !slices.ContainsFunc(secrets, func(s config.Secret) bool { return s.Name == name }) {
		return fmt.Errorf("%s has no %s line: it must hold NAME=value lines, with the key under %s", path, name, name)
	}
	return nil
}
