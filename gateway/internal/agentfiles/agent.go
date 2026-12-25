package agentfiles

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"acpcode/gateway/internal/routines"
)

// Limits of an agent's own content.
const (
	MaxServers     = 32
	MaxTools       = 8
	MaxSkills      = 8
	MaxSkillsBytes = 256 << 10
	MaxDomains     = 32
)

var (
	toolNameRE  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}[a-z0-9]$|^[a-z]$`)
	skillNameRE = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	domainRE    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
)

// Tool is one MCP server the agent brings: a folder under tools/<name>/ with an entry file to run.
type Tool struct {
	Name           string   `json:"name"`
	Command        string   `json:"command"`
	Entry          string   `json:"entry"`
	AllowedDomains []string `json:"allowedDomains"`
}

// Skill is one skill of the agent, from skills/<name>/SKILL.md.
type Skill struct {
	Name    string
	Content []byte
}

// Agent is agent.json, checked. Its own problems are plain sentences.
type Agent struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Schedule    json.RawMessage `json:"schedule"`
	Timezone    string          `json:"timezone"`
	Servers     []string        `json:"servers"`
	Tools       []Tool          `json:"tools"`
}

// Parsed is a folder that has been read and checked: the agent, its instructions and skills, and the
// problems. Problems empty means it can be imported.
type Parsed struct {
	Folder   Folder
	Agent    Agent
	Schedule routines.ScheduleSpec
	Md       []byte
	Skills   []Skill
	Problems []Problem
}

// Check reads and validates one agent folder. The folder is read once; the result holds its bytes.
func Check(dir string) (Parsed, error) {
	f, err := ReadFolder(dir)
	if err != nil {
		return Parsed{}, err
	}
	return CheckFolder(f), nil
}

// CheckFolder validates a folder that is already read. It does not touch the disk.
func CheckFolder(f Folder) Parsed {
	p := Parsed{Folder: f, Problems: append([]Problem{}, f.Problems...)}
	add := func(path, reason, text string) {
		p.Problems = append(p.Problems, Problem{Path: path, Reason: reason, Text: text})
	}
	var total int
	var skillNames []string
	for _, file := range f.Files {
		top := strings.SplitN(file.Path, "/", 2)[0]
		switch {
		case file.Path == "agent.json", file.Path == "agent.md":
		case strings.HasPrefix(file.Path, "skills/"):
			parts := strings.Split(file.Path, "/")
			if len(parts) != 3 || parts[2] != "SKILL.md" || !skillNameRE.MatchString(parts[1]) || len(parts[1]) > 64 {
				add(file.Path, "skill_path", "a skill is skills/<name>/SKILL.md with a lowercase name: "+file.Path)
				continue
			}
			skillNames = append(skillNames, parts[1])
			total += len(file.Data)
		case strings.HasPrefix(file.Path, "tools/"):
		default:
			add(file.Path, "unexpected", "an agent folder holds only agent.json, agent.md, skills/ and tools/: "+top)
		}
		if file.Binary && !strings.HasPrefix(file.Path, "tools/") {
			add(file.Path, "binary", "this file is not text: "+file.Path)
		}
	}
	if _, ok := f.File("agent.json"); !ok {
		add("agent.json", "missing", "agent.json is missing")
	}
	md, ok := f.File("agent.md")
	if !ok {
		add("agent.md", "missing", "agent.md is missing")
	} else {
		p.Md = md.Data
		if strings.TrimSpace(string(md.Data)) == "" {
			add("agent.md", "empty", "agent.md is empty")
		}
	}
	if len(skillNames) > MaxSkills {
		add("skills", "too_many", fmt.Sprintf("at most %d skills are allowed", MaxSkills))
	}
	if total > MaxSkillsBytes {
		add("skills", "too_large", "the skills may be at most 256 KiB in all")
	}
	for _, file := range f.Files {
		if strings.HasPrefix(file.Path, "skills/") {
			parts := strings.Split(file.Path, "/")
			if len(parts) == 3 && parts[2] == "SKILL.md" && skillNameRE.MatchString(parts[1]) {
				p.Skills = append(p.Skills, Skill{Name: parts[1], Content: file.Data})
			}
		}
	}
	if j, ok := f.File("agent.json"); ok {
		a, sched, errs := parseAgent(j.Data)
		p.Agent, p.Schedule = a, sched
		for _, e := range errs {
			add("agent.json", "agent_json", e.Error())
		}
		p.Problems = append(p.Problems, toolProblems(f, a)...)
	}
	return p
}

// toolProblems checks the tools against the folder: a folder per tool, an entry file inside it, and no
// tool folder without a tool.
func toolProblems(f Folder, a Agent) []Problem {
	var out []Problem
	names := map[string]bool{}
	for _, t := range a.Tools {
		names[t.Name] = true
		prefix := "tools/" + t.Name + "/"
		if !hasPrefix(f, prefix) {
			out = append(out, Problem{Path: "tools/" + t.Name, Reason: "tool_missing", Text: "the tool " + t.Name + " has no folder"})
			continue
		}
		if _, ok := f.File(prefix + t.Entry); !ok {
			out = append(out, Problem{Path: prefix + t.Entry, Reason: "tool_entry", Text: "the entry file of tool " + t.Name + " is missing"})
		}
	}
	seen := map[string]bool{}
	for _, file := range f.Files {
		if !strings.HasPrefix(file.Path, "tools/") {
			continue
		}
		parts := strings.SplitN(file.Path, "/", 3)
		if len(parts) < 3 {
			out = append(out, Problem{Path: file.Path, Reason: "tool_path", Text: "a tool file must lie in tools/<name>/: " + file.Path})
			continue
		}
		if !names[parts[1]] && !seen[parts[1]] {
			seen[parts[1]] = true
			out = append(out, Problem{Path: "tools/" + parts[1], Reason: "tool_unlisted", Text: "tools/" + parts[1] + " is not listed in agent.json"})
		}
	}
	return out
}

func hasPrefix(f Folder, prefix string) bool {
	for _, file := range f.Files {
		if strings.HasPrefix(file.Path, prefix) {
			return true
		}
	}
	return false
}

// parseAgent decodes agent.json. Unknown keys, duplicate keys and trailing data are refused. Every
// problem is returned, so the owner sees them all.
func parseAgent(raw []byte) (Agent, routines.ScheduleSpec, []error) {
	var errs []error
	if err := noDuplicateKeys(raw); err != nil {
		return Agent{}, routines.ScheduleSpec{}, []error{err}
	}
	var a Agent
	if err := strictDecode(raw, &a); err != nil {
		return Agent{}, routines.ScheduleSpec{}, []error{err}
	}
	if err := routines.ValidateName(a.Name); err != nil {
		errs = append(errs, err)
	}
	if err := routines.ValidateDescription(a.Description); err != nil {
		errs = append(errs, err)
	}
	var sched routines.ScheduleSpec
	if len(a.Schedule) == 0 || string(bytes.TrimSpace(a.Schedule)) == "null" {
		errs = append(errs, errors.New("schedule is required"))
	} else if s, err := routines.ParseSchedule(a.Schedule); err != nil {
		errs = append(errs, err)
	} else {
		sched = s
	}
	if a.Timezone != "" {
		if err := checkZone(a.Timezone); err != nil {
			errs = append(errs, err)
		}
	}
	if len(a.Servers) > MaxServers {
		errs = append(errs, fmt.Errorf("servers: at most %d", MaxServers))
	}
	seenServer := map[string]bool{}
	for _, s := range a.Servers {
		if s == "" || len(s) > 64 || !utf8.ValidString(s) || strings.IndexFunc(s, unicode.IsControl) >= 0 {
			errs = append(errs, errors.New("servers: each name must be 1 to 64 printable characters"))
			continue
		}
		if seenServer[s] {
			errs = append(errs, errors.New("servers: a name is listed twice"))
		}
		seenServer[s] = true
	}
	if len(a.Tools) > MaxTools {
		errs = append(errs, fmt.Errorf("tools: at most %d", MaxTools))
	}
	seenTool := map[string]bool{}
	for _, t := range a.Tools {
		if !toolNameRE.MatchString(t.Name) || len(t.Name) > 32 {
			errs = append(errs, errors.New("tools: a tool name is lowercase kebab-case, at most 32 bytes"))
		}
		if seenTool[t.Name] {
			errs = append(errs, errors.New("tools: a tool name is listed twice"))
		}
		seenTool[t.Name] = true
		if t.Command != "node" && t.Command != "python3" {
			errs = append(errs, fmt.Errorf("tools: %s: command must be node or python3", t.Name))
		}
		if !plainEntry(t.Entry) {
			errs = append(errs, fmt.Errorf("tools: %s: entry must be one file name in the tool folder", t.Name))
		}
		if len(t.AllowedDomains) > MaxDomains {
			errs = append(errs, fmt.Errorf("tools: %s: at most %d domains", t.Name, MaxDomains))
		}
		for _, d := range t.AllowedDomains {
			if !domainRE.MatchString(d) || len(d) > 253 {
				errs = append(errs, fmt.Errorf("tools: %s: a domain must be a plain host name", t.Name))
				break
			}
		}
	}
	return a, sched, errs
}

func checkZone(name string) error {
	if name == "Local" {
		return errors.New("timezone: use an IANA name")
	}
	if _, err := time.LoadLocation(name); err != nil {
		return errors.New("timezone: not a known IANA name")
	}
	return nil
}

// plainEntry is one file name with no folder part, a dot-free start, and no control characters.
func plainEntry(e string) bool {
	return e != "" && len(e) <= 100 && nameRE.MatchString(e) && !strings.HasPrefix(e, ".")
}

// noDuplicateKeys refuses an object that repeats a key anywhere in the value.
func noDuplicateKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := walkValue(dec); err != nil {
		return err
	}
	if _, err := dec.Token(); err == nil {
		return errors.New("trailing data after the value")
	}
	return nil
}

func walkValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return errors.New("not valid JSON")
	}
	switch tok {
	case json.Delim('{'):
		seen := map[string]bool{}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return errors.New("not valid JSON")
			}
			key, _ := kt.(string)
			if seen[key] {
				return fmt.Errorf("a key is repeated: %s", key)
			}
			seen[key] = true
			if err := walkValue(dec); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	case json.Delim('['):
		for dec.More() {
			if err := walkValue(dec); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	}
	return nil
}

// strictDecode decodes one JSON object into v. Unknown keys are refused, and nothing may follow.
func strictDecode(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("agent.json: not valid for this file (%s)", describeDecodeError(err))
	}
	if dec.More() {
		return errors.New("agent.json: trailing data after the value")
	}
	return nil
}

func describeDecodeError(err error) string {
	msg := err.Error()
	if strings.HasPrefix(msg, "json: unknown field") {
		return "an unknown key"
	}
	return "a field has the wrong type or the file is not JSON"
}
