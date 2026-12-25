package server

// The agent builder's prepare, list and check methods (D-165, FR-98). An agent is written as files in
// a project named Agents by any harness, then read and checked here. The import, which is the only
// step that changes a routine or the MCP list, is in builder_import.go.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"acpcode/gateway/internal/agentfiles"
	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/routines"
	"acpcode/gateway/internal/store"
)

const (
	agentsFolderName  = "acpcode-agents"
	agentsProjectName = "Agents"
	maxGoalBytes      = 4096
	maxSlugBytes      = 40
)

// builderMu serialises the builder's own files (the import record, the Agents folder's files).
var builderMu sync.Mutex

var slugRE = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
var hashRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// serveBuilder answers the builder methods. It exists only with the productivity block, like the
// routines (the builder makes routines), and only for a full-scope token.
func (s *Server) serveBuilder(ctx context.Context, who audit.Who, method string, params *jsonv.Value) (any, *rpcError, bool) {
	switch method {
	case "_acpcode/builder/prepare", "_acpcode/builder/list", "_acpcode/builder/check", "_acpcode/builder/import":
	default:
		return nil, nil, false
	}
	if s.cfg.Productivity == nil {
		return nil, nil, false
	}
	if who.Scope != config.ScopeFull {
		return nil, forbidden(method), true
	}
	var (
		result any
		rerr   *rpcError
	)
	switch method {
	case "_acpcode/builder/prepare":
		result, rerr = s.builderPrepare(ctx, who, params)
	case "_acpcode/builder/list":
		result, rerr = s.builderList(ctx)
	case "_acpcode/builder/check":
		result, rerr = s.builderCheck(params)
	case "_acpcode/builder/import":
		result, rerr = s.builderImport(ctx, who, params)
	}
	return result, rerr, true
}

// agentsPath is the Agents project's folder: builder.path when set, else acpcode-agents under the
// first root. It is never a link.
func (s *Server) agentsPath() (string, *rpcError) {
	if s.cfg.Builder != nil && s.cfg.Builder.Path != "" {
		return s.cfg.Builder.Path, nil
	}
	if len(s.roots) == 0 {
		return "", &rpcError{Code: rpcRefused, Message: "no project root is configured", Data: map[string]any{"reason": "no_root"}}
	}
	return filepath.Join(s.roots[0], agentsFolderName), nil
}

// ensureAgentsProject returns the Agents project, making its folder, registering it and making it a
// git repository the first time. Later calls find it by its path.
func (s *Server) ensureAgentsProject(ctx context.Context) (*store.Project, *rpcError) {
	path, rerr := s.agentsPath()
	if rerr != nil {
		return nil, rerr
	}
	parent := filepath.Dir(path)
	realParent, err := realpath(parent)
	if err != nil || !isInsideRoots(realParent, s.roots) {
		return nil, invalidParams("the Agents folder must be inside a project root")
	}
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
			return nil, invalidParams("the Agents folder is not a folder")
		}
	} else if errors.Is(err, fs.ErrNotExist) {
		dir, err := os.OpenRoot(realParent)
		if err != nil {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot make the Agents folder"}
		}
		err = dir.Mkdir(filepath.Base(path), 0o755)
		dir.Close()
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot make the Agents folder"}
		}
	} else {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the Agents folder"}
	}
	real, err := realpath(path)
	if err != nil || !isInsideRoots(real, s.roots) {
		return nil, invalidParams("the Agents folder must be inside a project root")
	}
	if p, err := s.store.ProjectByPath(ctx, real); err == nil && p != nil {
		return p, nil
	} else if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read projects"}
	}
	p, rerr := s.registerProject(ctx, agentsProjectName, real, "", nil, nil, "")
	if rerr != nil {
		return nil, rerr
	}
	if _, rerr := s.gitInitFolder(ctx, *p, gitOptions{init: true}); rerr != nil {
		return nil, rerr
	}
	return p, nil
}

// builderPrepare answers _acpcode/builder/prepare {name?, goal, routineId?}. It makes the agent's
// folder with a scaffold (or a copy of a routine's current files), writes AGENTS.md and CLAUDE.md in
// the Agents folder, and returns the prompt for a new session in that project.
func (s *Server) builderPrepare(ctx context.Context, who audit.Who, params *jsonv.Value) (any, *rpcError) {
	goal, ok := params.Get("goal").StringValue()
	if !ok || strings.TrimSpace(goal) == "" || len(goal) > maxGoalBytes || !utf8.ValidString(goal) || hasBuilderControl(goal) {
		return nil, invalidParams("goal must be text of 1 to %d bytes, without control characters", maxGoalBytes)
	}
	base := "new-agent"
	if !params.Get("name").IsNull() {
		name, ok := params.Get("name").StringValue()
		if !ok || routines.ValidateName(name) != nil {
			return nil, invalidParams("name must be a short text")
		}
		base = slugFrom(name)
	}
	var source *store.Routine
	if !params.Get("routineId").IsNull() {
		id, ok := params.Get("routineId").StringValue()
		if !ok || !routines.ValidID(id) {
			return nil, invalidParams("routineId must be a routine id")
		}
		r, err := s.store.GetRoutine(ctx, id)
		if err != nil {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
		}
		if r == nil {
			return nil, routineInvalid("unknown routine", reasonUnknownRoutine)
		}
		source = r
	}
	builderMu.Lock()
	defer builderMu.Unlock()
	project, rerr := s.ensureAgentsProject(ctx)
	if rerr != nil {
		return nil, rerr
	}
	root, err := os.OpenRoot(project.Path)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot open the Agents folder"}
	}
	defer root.Close()
	slug, err := freeSlug(root, base)
	if err != nil {
		return nil, invalidParams("%s", err)
	}
	if source != nil {
		if err = s.copyRoutineToAgent(ctx, root, slug, *source); err == nil {
			err = s.bindAgentToRoutine(slug, source.ID)
		}
	} else {
		err = writeScaffold(root, slug, goal)
	}
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot write the agent folder"}
	}
	if err := writeAgentsDocs(root); err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot write AGENTS.md"}
	}
	reason := "new"
	if source != nil {
		reason = "routine"
	}
	s.audit.Log("agent_prepared", with(who, audit.Fields{Project: project.ID, Reason: reason, Slug: slug}))
	return map[string]any{
		"projectId": project.ID,
		"path":      project.Path,
		"slug":      slug,
		"prompt":    builderPrompt(slug, goal),
	}, nil
}

// builderPrompt is the first prompt of a builder session. The header is fixed; the goal is the owner's
// own text, placed after it.
func builderPrompt(slug, goal string) string {
	return "You are building one agent in the folder " + slug + "/ of this project. Read AGENTS.md first. " +
		"Write only inside " + slug + "/, to the rules in AGENTS.md. Do not run the agent and do not change any other folder. " +
		"When the folder is ready, say so and stop.\n\nThe owner's goal:\n" + goal + "\n"
}

// freeSlug returns base, or base-2, base-3 and so on, whose folder does not exist yet.
func freeSlug(root *os.Root, base string) (string, error) {
	if len(base) > maxSlugBytes {
		base = strings.TrimRight(base[:maxSlugBytes], "-")
	}
	if base == "" {
		base = "new-agent"
	}
	for i := 1; i < 100; i++ {
		cand := base
		if i > 1 {
			cand = base + "-" + strconv.Itoa(i)
		}
		if _, err := root.Lstat(cand); errors.Is(err, fs.ErrNotExist) {
			return cand, nil
		}
	}
	return "", errors.New("no free folder name")
}

// slugFrom makes a folder slug from a name: lowercase ASCII letters and digits, with single hyphens.
func slugFrom(name string) string {
	var b strings.Builder
	dash := true
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func hasBuilderControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return true
		}
	}
	return false
}

// writeScaffold makes <slug>/ with the files every agent folder has. The schedule is a placeholder
// the owner edits; the import refuses nothing about it until it is saved as a routine.
func writeScaffold(root *os.Root, slug, goal string) error {
	if err := root.Mkdir(slug, 0o755); err != nil {
		return err
	}
	agentJSON := `{
  "name": "` + slug + `",
  "description": "",
  "schedule": {"days": [1, 2, 3, 4, 5], "times": ["07:00"]},
  "servers": [],
  "tools": []
}
`
	files := map[string]string{
		slug + "/agent.json": agentJSON,
		slug + "/agent.md":   "# Goal\n\n" + goal + "\n",
	}
	for _, d := range []string{slug + "/skills", slug + "/tools"} {
		if err := root.Mkdir(d, 0o755); err != nil {
			return err
		}
	}
	for name, text := range files {
		if err := createNewFile(root, name, []byte(text)); err != nil {
			return err
		}
	}
	return nil
}

// copyRoutineToAgent makes <slug>/ from a routine's current files: agent.md, the schedule and name in
// agent.json, and each extra skill. Its servers are left out, because they are ids the agent cannot
// name; the owner adds them by name.
func (s *Server) copyRoutineToAgent(ctx context.Context, root *os.Root, slug string, r store.Routine) error {
	rs, err := routines.NewStore(s.cfg.StateDir)
	if err != nil {
		return err
	}
	defer rs.Close()
	digest := ""
	versions, err := s.store.RoutineVersions(ctx, r.ID)
	if err != nil {
		return err
	}
	for _, v := range versions {
		if v.Version == r.CurrentVersion {
			digest = v.SHA256
		}
	}
	agent, skill, extras, err := rs.ReadVersionSkills(r.ID, r.CurrentVersion, digest)
	if err != nil {
		return err
	}
	if err := root.Mkdir(slug, 0o755); err != nil {
		return err
	}
	for _, d := range []string{slug + "/skills", slug + "/tools"} {
		if err := root.Mkdir(d, 0o755); err != nil {
			return err
		}
	}
	var sched json.RawMessage = json.RawMessage(r.Schedule)
	if !json.Valid(sched) {
		sched = json.RawMessage(`{"days": [1, 2, 3, 4, 5], "times": ["07:00"]}`)
	}
	names, err := s.routineServerNames(r)
	if err != nil {
		return err
	}
	doc := map[string]any{"name": r.Name, "description": "", "schedule": sched, "servers": names, "tools": []any{}}
	if r.Timezone != "" {
		doc["timezone"] = r.Timezone
	}
	agentJSON, _ := json.MarshalIndent(doc, "", "  ")
	if err := createNewFile(root, slug+"/agent.json", append(agentJSON, '\n')); err != nil {
		return err
	}
	if err := createNewFile(root, slug+"/agent.md", agent); err != nil {
		return err
	}
	all := append([]routines.NamedSkill{}, extras...)
	if len(skill) > 0 {
		all = append(all, routines.NamedSkill{Name: "routine-skill", Content: skill})
	}
	for _, x := range all {
		dir := slug + "/skills/" + x.Name
		if err := root.Mkdir(dir, 0o755); err != nil {
			return err
		}
		if err := createNewFile(root, dir+"/SKILL.md", x.Content); err != nil {
			return err
		}
	}
	return nil
}

// routineServerNames are the names of the gateway servers a routine uses, as agent.json lists them. A
// server that is gone from the list is left out.
func (s *Server) routineServerNames(r store.Routine) ([]string, error) {
	entries, err := s.library().Entries()
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, id := range r.ServerIDs {
		for _, e := range entries {
			if e.ID == id {
				names = append(names, e.Name)
			}
		}
	}
	return names, nil
}

// createNewFile writes a new file (0644), refusing a name that exists in any form.
func createNewFile(root *os.Root, name string, data []byte) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// writeAgentsDocs writes AGENTS.md and CLAUDE.md in the Agents folder. A name that is a link is
// refused and nothing is replaced, so an agent cannot point these at another file.
func writeAgentsDocs(root *os.Root) error {
	for name, text := range map[string]string{"AGENTS.md": agentsDoc, "CLAUDE.md": claudeDoc} {
		if fi, err := root.Lstat(name); err == nil && (fi.Mode()&fs.ModeSymlink != 0 || !fi.Mode().IsRegular()) {
			return errors.New("a link is in the way")
		}
		if err := replaceFile(root, name, []byte(text)); err != nil {
			return err
		}
	}
	return nil
}

// replaceFile writes a file through a temporary name and renames it over the old one.
func replaceFile(root *os.Root, name string, data []byte) error {
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmp := name + ".tmp-" + hex.EncodeToString(rnd[:])
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	serr := f.Sync()
	cerr := f.Close()
	if werr != nil || serr != nil || cerr != nil {
		_ = root.Remove(tmp)
		return errors.New("write failed")
	}
	if err := root.Rename(tmp, name); err != nil {
		_ = root.Remove(tmp)
		return err
	}
	return nil
}

const agentsDoc = `# Agents folder

Each folder here (other than these two files) is one agent. Build it with these files only:

- agent.json: name, description, schedule, an optional "timezone" (an IANA name), "servers" (names of MCP
  servers the owner already has) and "tools". The schedule is one of four kinds:
  - weekly (no "kind"): {"days": [1..7], "times": ["HH:MM"]}, where 1 is Monday.
  - interval: {"kind": "interval", "days": [1..7], "everyMinutes": N, "from": "HH:MM", "to": "HH:MM"}.
  - monthly: {"kind": "monthly", "monthDays": [1..31], "times": ["HH:MM"]}.
  - once: {"kind": "once", "date": "YYYY-MM-DD", "time": "HH:MM"}. A date and time already past is refused.
  Keys that do not belong to the kind are refused.
- agent.md: the instructions the agent follows on every run.
- skills/<name>/SKILL.md: up to 8 skills, each a lowercase kebab-case name.
- tools/<name>/: the source of one MCP server (stdio). Only the standard library or vendored files.
  Name it in "tools" in agent.json with its command ("node" or "python3"), its entry file and its
  "allowedDomains" (plain host names).

Rules: no links, no hidden files, no node_modules or .git, no scripts outside tools/, no macros, and text files
in plain UTF-8 without hidden or control characters. A file is at most 64 KiB; the whole folder is at most 1 MiB.
Nothing you write runs until the owner imports it and approves it in the app.
`

const claudeDoc = `Read AGENTS.md in this folder first. It says how an agent folder is built.
`

// readAgentFolder reads one agent folder once and checks it. The slug is checked first.
func (s *Server) readAgentFolder(root *os.Root, slug string) (agentfiles.Parsed, *rpcError) {
	if !slugRE.MatchString(slug) || len(slug) > maxSlugBytes {
		return agentfiles.Parsed{}, invalidParams("slug is not a valid agent folder name")
	}
	fi, err := root.Lstat(slug)
	if err != nil {
		return agentfiles.Parsed{}, routineInvalid("unknown agent", "unknown_agent")
	}
	if fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
		return agentfiles.Parsed{}, routineInvalid("unknown agent", "unknown_agent")
	}
	// Opened inside the Agents folder's root: a folder swapped for a link since the Lstat cannot lead
	// the read outside it.
	sub, err := root.OpenRoot(slug)
	if err != nil {
		return agentfiles.Parsed{}, &rpcError{Code: rpcInternal, Message: "cannot read the agent folder"}
	}
	defer sub.Close()
	return agentfiles.CheckFolder(agentfiles.ReadRoot(sub)), nil
}

// builderList answers _acpcode/builder/list {}. It reads each folder in the Agents project and
// says whether it checks, its hash and the routine it was imported to.
func (s *Server) builderList(ctx context.Context) (any, *rpcError) {
	builderMu.Lock()
	defer builderMu.Unlock()
	path, rerr := s.agentsPath()
	if rerr != nil {
		return nil, rerr
	}
	out := []map[string]any{}
	root, err := os.OpenRoot(path)
	if err != nil {
		return map[string]any{"agents": out}, nil
	}
	defer root.Close()
	d, err := root.Open(".")
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the Agents folder"}
	}
	names, _ := d.Readdirnames(-1)
	d.Close()
	recs, err := s.loadImports()
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the import record"}
	}
	for _, name := range names {
		if !slugRE.MatchString(name) {
			continue
		}
		p, rerr := s.readAgentFolder(root, name)
		if rerr != nil {
			continue
		}
		row := map[string]any{"slug": name, "name": p.Agent.Name, "problemCount": len(p.Problems)}
		if p.Folder.Hash != "" {
			row["hash"] = p.Folder.Hash
		}
		if rec, ok := recs.Agents[name]; ok {
			if rec.Version > 0 { // 0: a copy of a routine, or an import that did not finish
				row["importedVersion"] = rec.Version
			}
			row["routineId"] = rec.RoutineID
		}
		out = append(out, row)
	}
	return map[string]any{"agents": out}, nil
}

// builderCheck answers _acpcode/builder/check {slug}: the whole folder as read now, its hash, what the
// gateway would import, and the changes since the last import. Text is returned in full; a file that
// is not text returns its size and SHA-256 only.
func (s *Server) builderCheck(params *jsonv.Value) (any, *rpcError) {
	builderMu.Lock()
	defer builderMu.Unlock()
	slug, ok := params.Get("slug").StringValue()
	if !ok {
		return nil, invalidParams("slug is required")
	}
	path, rerr := s.agentsPath()
	if rerr != nil {
		return nil, rerr
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, routineInvalid("unknown agent", "unknown_agent")
	}
	defer root.Close()
	p, rerr := s.readAgentFolder(root, slug)
	if rerr != nil {
		return nil, rerr
	}
	files := []map[string]any{}
	now := map[string]string{}
	for _, f := range p.Folder.Files {
		sum := sha256Hex(f.Data)
		now[f.Path] = sum
		row := map[string]any{"path": f.Path, "bytes": len(f.Data)}
		if f.Binary {
			row["binary"] = true
			row["sha256"] = sum
		} else {
			row["content"] = string(f.Data)
		}
		files = append(files, row)
	}
	problems := []string{}
	for _, pr := range p.Problems {
		problems = append(problems, pr.Text)
	}
	if err := checkOnceNotPast(p.Schedule, s.agentTimezone(p.Agent), time.Now()); err != nil {
		problems = append(problems, err.Error())
	}
	servers, rerr := s.checkServers(p.Agent)
	if rerr != nil {
		return nil, rerr
	}
	tools := []map[string]any{}
	for _, t := range p.Agent.Tools {
		tools = append(tools, map[string]any{"name": t.Name, "command": t.Command, "entry": t.Entry, "allowedDomains": nonNilStrings(t.AllowedDomains)})
	}
	out := map[string]any{
		"slug": slug, "hash": p.Folder.Hash, "name": p.Agent.Name, "description": p.Agent.Description,
		"schedule": p.Schedule, "servers": servers, "files": files, "tools": tools, "problems": problems,
	}
	recs, err := s.loadImports()
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the import record"}
	}
	if rec, ok := recs.Agents[slug]; ok && rec.Version > 0 {
		out["changes"] = diffFiles(rec.Files, now)
	}
	return out, nil
}

// checkServers says, for each server name the agent lists, whether the gateway has it. A name that is
// one of the agent's own tools is found once it is imported.
func (s *Server) checkServers(a agentfiles.Agent) ([]map[string]any, *rpcError) {
	entries, err := s.library().Entries()
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read the MCP server list"}
	}
	own := map[string]bool{}
	for _, t := range a.Tools {
		own[t.Name] = true
	}
	out := []map[string]any{}
	for _, name := range a.Servers {
		row := map[string]any{"name": name, "found": false}
		for _, e := range entries {
			if e.Name == name {
				row["id"] = e.ID
				row["found"] = true
			}
		}
		if own[name] {
			row["found"] = true
			row["tool"] = true
		}
		out = append(out, row)
	}
	return out, nil
}

// diffFiles lists what changed since the last import: paths added, removed and changed (by hash).
func diffFiles(old, now map[string]string) map[string][]string {
	out := map[string][]string{"added": {}, "removed": {}, "changed": {}}
	for p, h := range now {
		prev, ok := old[p]
		switch {
		case !ok:
			out["added"] = append(out["added"], p)
		case prev != h:
			out["changed"] = append(out["changed"], p)
		}
	}
	for p := range old {
		if _, ok := now[p]; !ok {
			out["removed"] = append(out["removed"], p)
		}
	}
	for _, k := range out {
		sort.Strings(k)
	}
	return out
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
