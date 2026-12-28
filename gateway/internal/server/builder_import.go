package server

// The import of an agent folder (D-165, FR-98 to FR-100). The folder is read once and everything after
// that uses those bytes. Order of writes, so that a crash or a refused step never leaves a running or
// half-made agent:
//
//  1. the import record, with the routine's id chosen now (a retry reuses it);
//  2. each tool folder, written to a temporary name, flushed, renamed to its hash;
//  3. the tool entries of the MCP list (stdio, srt, Off, not on by default);
//  4. the routine version, off, which needs a rehearsal before it runs;
//  5. the record's final state, which a repeat import compares with.
//
// A failure at any step leaves the parts before it, none of which can run: the routine is off and
// its tools are Off. A repeat of the same import completes the rest.

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"acpcode/gateway/internal/agentfiles"
	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/routines"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/upstream"
)

// actionAgentImport is the signed action of an import that brings tools (D-161). Its content is the hash.
const actionAgentImport = "agent_import"

// builderStepHook is a test seam: a test sets it to fail at one step. It is nil in the gateway.
var builderStepHook func(step string) error

func runStep(step string) error {
	if builderStepHook == nil {
		return nil
	}
	return builderStepHook(step)
}

// importRecord is what the gateway remembers about an agent's last import. It holds names, ids,
// hashes and sizes only, never a file's text.
type importRecord struct {
	RoutineID string            `json:"routineId"`
	Hash      string            `json:"hash,omitempty"`
	Version   int64             `json:"version,omitempty"`
	Files     map[string]string `json:"files,omitempty"` // path to SHA-256, at the last import
	Tools     []importedTool    `json:"tools,omitempty"`
}

type importedTool struct {
	Name     string `json:"name"`
	EntryID  string `json:"entryId"`
	ToolHash string `json:"toolHash"`
}

type importsDoc struct {
	Version int                     `json:"version"`
	Agents  map[string]importRecord `json:"agents"`
}

func (s *Server) importsPath() string {
	return filepath.Join(s.cfg.StateDir, "builder", "imports.json")
}

// loadImports reads the import record. A missing file is an empty record.
func (s *Server) loadImports() (importsDoc, error) {
	doc := importsDoc{Version: 1, Agents: map[string]importRecord{}}
	fi, err := os.Lstat(s.importsPath())
	if errors.Is(err, fs.ErrNotExist) {
		return doc, nil
	}
	if err != nil || !fi.Mode().IsRegular() {
		return doc, errors.New("the import record is not a file")
	}
	data, err := os.ReadFile(s.importsPath())
	if err != nil {
		return doc, err
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return importsDoc{}, err
	}
	if doc.Agents == nil {
		doc.Agents = map[string]importRecord{}
	}
	return doc, nil
}

// saveImports writes the record through a temporary file, flushed and renamed.
func (s *Server) saveImports(doc importsDoc) error {
	dir := filepath.Dir(s.importsPath())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "imports-*.tmp")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(append(data, '\n'))
	serr := tmp.Sync()
	cerr := tmp.Close()
	if werr != nil || serr != nil || cerr != nil {
		os.Remove(tmp.Name())
		return errors.New("cannot write the import record")
	}
	if err := os.Rename(tmp.Name(), s.importsPath()); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return syncDir(dir)
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// builderImport answers _acpcode/builder/import {slug, hash, signature?}.
func (s *Server) builderImport(ctx context.Context, who audit.Who, params *jsonv.Value) (any, *rpcError) {
	slug, ok := params.Get("slug").StringValue()
	if !ok || !slugRE.MatchString(slug) || len(slug) > maxSlugBytes {
		return nil, invalidParams("slug is not a valid agent folder name")
	}
	hash, ok := params.Get("hash").StringValue()
	if !ok || !hashRE.MatchString(hash) {
		return nil, invalidParams("hash must be 64 lowercase hex digits")
	}
	refuse := func(reason string, rerr *rpcError) (any, *rpcError) {
		s.audit.Log("agent_import_refused", with(who, audit.Fields{Slug: slug, Reason: reason}))
		return nil, rerr
	}
	unlock, lerr := s.lockRoutines()
	if lerr != nil {
		return nil, lerr
	}
	defer unlock()
	builderMu.Lock()
	defer builderMu.Unlock()

	path, rerr := s.agentsPath()
	if rerr != nil {
		return nil, rerr
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return refuse("unreadable", &rpcError{Code: rpcInternal, Message: "cannot read the agent folder"})
	}
	defer root.Close()
	// The one read. Everything below uses p.
	p, rerr := s.readAgentFolder(root, slug)
	if rerr != nil {
		return refuse("unreadable", rerr)
	}
	if p.Folder.Hash != hash {
		return refuse("changed", &rpcError{Code: rpcRefused, Message: "the folder changed since it was checked", Data: map[string]any{"reason": "changed"}})
	}
	if len(p.Problems) > 0 {
		return refuse("invalid", &rpcError{Code: rpcInvalidParams, Message: "the folder does not pass the check", Data: map[string]any{"reason": "invalid", "problems": problemTexts(p)}})
	}
	if len(p.Agent.Tools) > 0 {
		if rerr := s.verifySignature(ctx, who, actionAgentImport, hash, params); rerr != nil {
			s.audit.Log("agent_import_refused", with(who, audit.Fields{Slug: slug, Reason: "signature"}))
			return nil, rerr
		}
	}
	plan, pe := s.planImport(ctx, slug, p)
	if pe != nil {
		return refuse(pe.reason(), pe.err)
	}
	result, aerr := s.applyImport(ctx, who, slug, p, plan)
	if aerr != nil {
		return refuse("failed", aerr)
	}
	return result, nil
}

func problemTexts(p agentfiles.Parsed) []string {
	out := []string{}
	for _, pr := range p.Problems {
		out = append(out, pr.Text)
	}
	return out
}

// importPlan is what the import will do, decided before any write.
type importPlan struct {
	routineID  string
	tz         string
	serverIDs  []string // gateway servers the agent names, then its tools' entries
	gatewayIDs []string
	toolFiles  map[string][]agentfiles.File // tool name to its files, relative to the tool folder
	program    map[string]string            // tool command to the program's absolute path
	prior      importRecord
	recs       importsDoc
}

// planImport resolves names, checks that no tool name is taken by someone else, and finds the
// programs. It writes nothing.
type importPlanError struct {
	why string
	err *rpcError
}

func (e *importPlanError) reason() string { return e.why }

func (s *Server) planImport(ctx context.Context, slug string, p agentfiles.Parsed) (importPlan, *importPlanError) {
	var plan importPlan
	recs, err := s.loadImports()
	if err != nil {
		return plan, &importPlanError{why: "record", err: &rpcError{Code: rpcInternal, Message: "cannot read the import record"}}
	}
	plan.recs = recs
	plan.prior = recs.Agents[slug]
	plan.toolFiles = map[string][]agentfiles.File{}
	plan.program = map[string]string{}
	entries, err := s.library().Entries()
	if err != nil {
		return plan, &importPlanError{why: "list", err: &rpcError{Code: rpcInternal, Message: "cannot read the MCP server list"}}
	}
	own := "agent:" + slug
	toolNames := map[string]bool{}
	for _, t := range p.Agent.Tools {
		toolNames[t.Name] = true
		for _, e := range entries {
			if e.Name == t.Name && e.Source != own {
				return plan, &importPlanError{why: "name_in_use", err: &rpcError{Code: rpcRefused, Message: "a tool name is already used by another server", Data: map[string]any{"reason": "name_in_use"}}}
			}
		}
		prefix := "tools/" + t.Name + "/"
		var files []agentfiles.File
		for _, f := range p.Folder.Files {
			if strings.HasPrefix(f.Path, prefix) {
				files = append(files, agentfiles.File{Path: strings.TrimPrefix(f.Path, prefix), Data: f.Data, Binary: f.Binary})
			}
		}
		plan.toolFiles[t.Name] = files
		if _, ok := plan.program[t.Command]; !ok {
			prog, err := s.agentProgram(t.Command)
			if err != nil {
				return plan, &importPlanError{why: "program", err: &rpcError{Code: rpcRefused, Message: "the " + t.Command + " program was not found", Data: map[string]any{"reason": "program"}}}
			}
			plan.program[t.Command] = prog
		}
	}
	for _, name := range p.Agent.Servers {
		if toolNames[name] {
			continue
		}
		found := false
		for _, e := range entries {
			if e.Name == name {
				plan.gatewayIDs = append(plan.gatewayIDs, e.ID)
				found = true
				break
			}
		}
		if !found {
			return plan, &importPlanError{why: "unknown_server", err: &rpcError{Code: rpcInvalidParams, Message: "a server name is not in the gateway's list", Data: map[string]any{"reason": "unknown_server"}}}
		}
	}
	plan.tz = s.agentTimezone(p.Agent)
	plan.routineID = plan.prior.RoutineID
	if err := checkOnceNotPast(p.Schedule, plan.tz, time.Now()); err != nil {
		return plan, &importPlanError{why: "schedule_past", err: &rpcError{Code: rpcInvalidParams, Message: "the date and time must be in the future", Data: map[string]any{"reason": "schedule_past"}}}
	}
	return plan, nil
}

// applyImport does the writes in the order the file comment gives. It returns the result.
func (s *Server) applyImport(ctx context.Context, who audit.Who, slug string, p agentfiles.Parsed, plan importPlan) (any, *rpcError) {
	fail := func(msg string) *rpcError { return &rpcError{Code: rpcInternal, Message: msg} }

	// 1. The record, with the routine id chosen now.
	if plan.routineID == "" {
		id, err := routines.NewID()
		if err != nil {
			return nil, fail("cannot make a routine id")
		}
		plan.routineID = id
	}
	rec := plan.prior
	rec.RoutineID = plan.routineID
	plan.recs.Agents[slug] = rec
	if err := s.saveImports(plan.recs); err != nil {
		return nil, fail("cannot write the import record")
	}
	if err := runStep("record"); err != nil {
		return nil, fail("import stopped")
	}

	// 2. Tool folders, each named by its hash.
	toolDirs := map[string]string{}
	toolHashes := map[string]string{}
	for _, t := range p.Agent.Tools {
		hash := agentfiles.HashFiles(plan.toolFiles[t.Name])
		dir, err := installToolFolder(s.cfg.StateDir, hash, plan.toolFiles[t.Name])
		if err != nil {
			return nil, fail("cannot store the tool " + t.Name)
		}
		toolDirs[t.Name] = dir
		toolHashes[t.Name] = hash
	}
	if err := runStep("tools"); err != nil {
		return nil, fail("import stopped")
	}

	// 3. Tool entries in the MCP list: stdio, sandboxed, Off by default, not on for a session. A tool
	// whose code changed loses its rules first, so the new code never starts under an old Runs.
	if err := s.resetChangedToolRules(slug, s.changedTools(slug, p.Agent.Tools, toolHashes)); err != nil {
		return nil, fail("cannot reset the tool rules")
	}
	lib := s.library()
	txn, unlock, err := lib.Begin()
	if err != nil {
		return nil, fail("cannot lock the MCP server list")
	}
	toolIDs := map[string]string{}
	var newTools []importedTool
	for _, t := range p.Agent.Tools {
		dir := toolDirs[t.Name]
		in := mcpservers.Input{
			Name: t.Name, Transport: "stdio", Command: plan.program[t.Command],
			Args:           []string{filepath.Join(dir, t.Entry)},
			AllowedDomains: t.AllowedDomains, DefaultEnabled: false,
			Source: "agent:" + slug, ToolDir: dir,
		}
		for _, e := range txn.List() {
			if e.Name == t.Name && e.Source == in.Source {
				in.ID = e.ID
			}
		}
		added := in.ID == ""
		entry, err := txn.Put(in)
		if err != nil {
			unlock()
			return nil, &rpcError{Code: rpcInvalidParams, Message: "a tool's settings are not valid", Data: map[string]any{"reason": "tool_settings"}}
		}
		if added { // a tool that was removed before keeps its off and send (D-178)
			if err := s.store.AdoptMarks(ctx, entry.ID, mcpservers.MarkKeys(entry, mcpservers.Secrets{Args: in.Args})...); err != nil {
				unlock()
				return nil, fail("cannot keep the tool rules")
			}
		}
		toolIDs[t.Name] = entry.ID
		newTools = append(newTools, importedTool{Name: t.Name, EntryID: entry.ID, ToolHash: toolHashes[t.Name]})
	}
	unlock()
	if err := runStep("entries"); err != nil {
		return nil, fail("import stopped")
	}

	// 4. The routine version, off.
	serverIDs := append([]string{}, plan.gatewayIDs...)
	for _, t := range p.Agent.Tools {
		serverIDs = append(serverIDs, toolIDs[t.Name])
	}
	version, rerr := s.writeImportedRoutine(ctx, who, plan.routineID, p, serverIDs, plan.tz)
	if rerr != nil {
		return nil, rerr
	}
	if err := runStep("routine"); err != nil {
		return nil, fail("import stopped")
	}

	// 5. The record's final state, and removal of tools the agent no longer has.
	files := map[string]string{}
	for _, f := range p.Folder.Files {
		files[f.Path] = sha256Hex(f.Data)
	}
	rec.Hash, rec.Version, rec.Files, rec.Tools = p.Folder.Hash, version, files, newTools
	plan.recs.Agents[slug] = rec
	if err := s.saveImports(plan.recs); err != nil {
		return nil, fail("cannot write the import record")
	}
	if err := runStep("final"); err != nil {
		return nil, fail("import stopped")
	}
	s.dropStaleTools(slug, plan.prior.Tools, newTools)
	s.dropOldToolHomes(plan.prior.Tools, newTools)

	s.audit.Log("agent_imported", with(who, audit.Fields{Slug: slug, Count: len(p.Agent.Tools), Version: int(version)}))
	out := map[string]any{"slug": slug, "routineId": plan.routineID, "version": version, "hash": p.Folder.Hash, "tools": []map[string]string{}}
	tools := []map[string]string{}
	for _, t := range newTools {
		tools = append(tools, map[string]string{"name": t.Name, "id": t.EntryID})
	}
	out["tools"] = tools
	return out, nil
}

// writeImportedRoutine creates the routine, or makes its next version when the files or the servers
// changed. The version is off. An import whose files and servers are unchanged writes nothing.
func (s *Server) writeImportedRoutine(ctx context.Context, who audit.Who, id string, p agentfiles.Parsed, serverIDs []string, tz string) (int64, *rpcError) {
	sched, err := json.Marshal(p.Schedule)
	if err != nil {
		return 0, &rpcError{Code: rpcInternal, Message: "cannot read the schedule"}
	}
	extras := make([]routines.NamedSkill, 0, len(p.Skills))
	for _, sk := range p.Skills {
		extras = append(extras, routines.NamedSkill{Name: sk.Name, Content: sk.Content})
	}
	if err := routines.ValidExtraSkills(extras); err != nil {
		return 0, &rpcError{Code: rpcInvalidParams, Message: "the skills are not valid", Data: map[string]any{"reason": "skills"}}
	}
	cur, err := s.store.GetRoutine(ctx, id)
	if err != nil {
		return 0, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
	}
	next := store.Routine{
		ID: id, Name: p.Agent.Name, Timezone: tz, Schedule: string(sched), ServerIDs: nonNilStrings(serverIDs),
		Narrow: map[string]string{}, Limits: limitsJSON(routines.DefaultLimits()), Enabled: false,
	}
	if cur == nil {
		if _, rerr := s.createRoutineWith(ctx, next, p.Md, nil, extras, who); rerr != nil {
			return 0, rerr
		}
		return 1, nil
	}
	digest := ""
	versions, err := s.store.RoutineVersions(ctx, id)
	if err != nil {
		return 0, &rpcError{Code: rpcInternal, Message: "cannot read routines"}
	}
	for _, v := range versions {
		if v.Version == cur.CurrentVersion {
			digest = v.SHA256
		}
	}
	want := routines.DigestSkills(p.Md, nil, extras)
	if digest == want && sameList(next.ServerIDs, cur.ServerIDs) && cur.Schedule == next.Schedule && cur.Name == next.Name {
		return cur.CurrentVersion, nil
	}
	next.Created, next.Updated = cur.Created, time.Now().UTC().Format(time.RFC3339Nano)
	// The owner's own choices for the routine stay: the folder does not hold them, and dropping a
	// narrowing would loosen a rule without a word (FR-60).
	next.Limits, next.Runner = cur.Limits, cur.Runner
	for key, rule := range cur.Narrow {
		if server, _, _ := strings.Cut(key, "/"); slices.Contains(next.ServerIDs, server) {
			next.Narrow[key] = rule
		}
	}
	if rerr := s.writeNewVersionSkills(ctx, next, cur.CurrentVersion+1, p.Md, nil, extras, next.Updated); rerr != nil {
		return 0, rerr
	}
	return cur.CurrentVersion + 1, nil
}

// bindAgentToRoutine records that the folder slug holds a copy of a routine, so its import makes the
// routine's next version and not a second routine beside it.
func (s *Server) bindAgentToRoutine(slug, routineID string) error {
	recs, err := s.loadImports()
	if err != nil {
		return err
	}
	recs.Agents[slug] = importRecord{RoutineID: routineID}
	return s.saveImports(recs)
}

// dropStaleTools removes the entries and folders of tools the agent no longer lists. Best effort: a
// failure is audited, and the next import tries again.
func (s *Server) dropStaleTools(slug string, old, now []importedTool) {
	keep := map[string]bool{}
	for _, t := range now {
		keep[t.EntryID] = true
	}
	for _, t := range old {
		if keep[t.EntryID] {
			continue
		}
		if err := s.removeAgentTool(t.EntryID, slug); err != nil {
			s.audit.Log("store_error", audit.Fields{Slug: slug, Reason: "tool_remove"})
		}
	}
}

// dropAgentForRoutine runs when a routine is deleted. If an agent made it, the agent's tool entries
// and folders go too, and its record is forgotten.
func (s *Server) dropAgentForRoutine(routineID string) {
	builderMu.Lock()
	defer builderMu.Unlock()
	recs, err := s.loadImports()
	if err != nil {
		return
	}
	for slug, rec := range recs.Agents {
		if rec.RoutineID != routineID {
			continue
		}
		for _, t := range rec.Tools {
			_ = s.removeAgentTool(t.EntryID, slug)
		}
		delete(recs.Agents, slug)
		_ = s.saveImports(recs)
	}
}

// removeAgentTool removes one tool entry the agent made, and its folder when no other entry uses it.
// An entry the agent did not make is left alone.
func (s *Server) removeAgentTool(entryID, slug string) error {
	lib := s.library()
	txn, unlock, err := lib.Begin()
	if err != nil {
		return err
	}
	var dir string
	for _, e := range txn.List() {
		if e.ID == entryID && e.Source == "agent:"+slug {
			dir = e.ToolDir
		}
	}
	if dir == "" {
		unlock()
		return nil
	}
	old, _ := txn.Full(entryID)
	if err := s.store.ForgetServer(context.Background(), entryID, mcpservers.MarkKeys(old.Entry, old.Secrets)...); err != nil {
		unlock()
		return err
	}
	if _, err := txn.Delete(entryID); err != nil {
		unlock()
		return err
	}
	unlock()
	shared := false
	entries, _ := lib.Entries()
	for _, e := range entries {
		if e.ToolDir == dir {
			shared = true
		}
	}
	if !shared {
		return removeToolFolder(s.cfg.StateDir, dir)
	}
	return nil
}

// resetChangedToolRules makes every tool of a changed server Off and not reversible before its new
// code can start: a rule the owner set on the old code does not carry over. A tool folder is one MCP
// server, and its tools have names of their own, so each catalogue row of the entry is reset. The
// entry's folder says which code its rules were set on, also when the last import did not finish.
func (s *Server) resetChangedToolRules(slug string, hashes map[string]string) error {
	ctx := context.Background()
	entries, err := s.library().Entries()
	if err != nil {
		return err
	}
	for _, e := range entries {
		next, ok := hashes[e.Name]
		if e.Source != "agent:"+slug || !ok || next == filepath.Base(e.ToolDir) {
			continue
		}
		tools, err := s.store.ListTools(ctx, e.ID)
		if err != nil {
			return err
		}
		off := false
		var changes []store.RuleChange
		for _, t := range tools {
			changes = append(changes, store.RuleChange{Name: t.Name, Rule: store.RuleOff, Reversible: &off})
		}
		if len(changes) == 0 {
			continue
		}
		rev, err := s.store.SourceRevision(ctx, e.ID)
		if err != nil {
			return err
		}
		if _, err := s.store.SetToolRules(ctx, e.ID, rev, changes, time.Now().UTC().Format(time.RFC3339), "agent_import"); err != nil {
			return err
		}
	}
	return nil
}

// changedTools is hashes with an empty hash for each tool whose entry runs differently although its
// code is the same: other hosts in its sandbox, or another entry file or interpreter. Its rules are
// reset like those of changed code (FR-55).
func (s *Server) changedTools(slug string, tools []agentfiles.Tool, hashes map[string]string) map[string]string {
	out := maps.Clone(hashes)
	entries, err := s.library().Entries()
	if err != nil {
		clear(out) // unknown: reset every tool
		for _, t := range tools {
			out[t.Name] = ""
		}
		return out
	}
	for _, t := range tools {
		for _, e := range entries {
			if e.Name != t.Name || e.Source != "agent:"+slug {
				continue
			}
			found, _, err := s.library().Resolve([]string{e.ID})
			if err != nil || len(found) != 1 || !slices.Equal(e.AllowedDomains, t.AllowedDomains) ||
				len(found[0].Secrets.Args) != 1 || filepath.Base(found[0].Secrets.Args[0]) != t.Entry ||
				!strings.HasPrefix(filepath.Base(e.Command), t.Command) {
				out[t.Name] = ""
			}
		}
	}
	return out
}

// dropOldToolHomes removes the HOME of each tool whose code changed or that was removed, so the
// next start of the entry gets a new, empty HOME.
func (s *Server) dropOldToolHomes(prior []importedTool, now []importedTool) {
	next := map[string]string{}
	for _, t := range now {
		next[t.Name] = t.ToolHash
	}
	for _, t := range prior {
		if t.ToolHash == "" || next[t.Name] == t.ToolHash {
			continue
		}
		dir := filepath.Join(s.cfg.StateDir, "mcp-home", upstream.HomeName(t.EntryID, filepath.Join(s.cfg.StateDir, "agent-tools", t.ToolHash)))
		_ = filepath.Walk(dir, func(p string, _ os.FileInfo, _ error) error { return os.Chmod(p, 0o700) })
		_ = os.RemoveAll(dir)
	}
}

// agentTimezone is the zone a routine runs in: the agent's own, else the productivity block's.
func (s *Server) agentTimezone(a agentfiles.Agent) string {
	if a.Timezone != "" || s.cfg.Productivity == nil {
		return a.Timezone
	}
	return s.cfg.Productivity.Timezone
}
