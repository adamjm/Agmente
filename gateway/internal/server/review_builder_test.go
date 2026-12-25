package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"acpcode/gateway/internal/store"
)

// New hosts for the same code are a new program for the owner: the tool's rules start again (FR-55).
func TestChangedHostsResetToolRules(t *testing.T) {
	s, _, root := builderFix(t)
	writeAgent(t, root, "", mailFiles())
	importMail(t, s)
	ctx := context.Background()
	id := mailTool(t, s).ID
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.store.UpsertTools(ctx, id, []store.ToolInput{{Name: "mail-reader", Title: "Mail", InputSchema: "{}", SchemaHash: "h1"}}, now, "test"); err != nil {
		t.Fatal(err)
	}
	rev, err := s.store.SourceRevision(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := s.store.SetToolRules(ctx, id, rev, []store.RuleChange{{Name: "mail-reader", Rule: store.RuleRuns, ReviewedHash: "h1", Reversible: &yes}}, now, "test"); err != nil {
		t.Fatal(err)
	}
	importMail(t, s) // nothing changed: the rule stays
	if tools, _ := s.store.ListTools(ctx, id); len(tools) != 1 || tools[0].Rule != store.RuleRuns {
		t.Fatalf("an unchanged import changed the rule: %+v", tools)
	}
	writeAgent(t, root, "", map[string]string{"morning-mail/agent.json": strings.Replace(builderAgentJSON, "mail.example.com", "other.example.net", 1)})
	importMail(t, s)
	tools, err := s.store.ListTools(ctx, id)
	if err != nil || len(tools) != 1 || tools[0].Rule != store.RuleOff || tools[0].Reversible {
		t.Fatalf("after new hosts: %+v %v, want off and not reversible", tools, err)
	}
}

// A compiled file is loaded in place of the source the owner reads, so the folder is refused.
func TestCompiledFilesAreRefused(t *testing.T) {
	for _, name := range []string{"morning-mail/tools/mail-reader/__pycache__/helper.cpython-313.pyc", "morning-mail/tools/mail-reader/helper.so", "morning-mail/tools/mail-reader/Helper.PYC"} {
		s, _, root := builderFix(t)
		files := mailFiles()
		files[name] = "x"
		writeAgent(t, root, "", files)
		hash := checkHash(t, s, "morning-mail")
		if _, rerr := callBuilder(t, s, "_acpcode/builder/import", `{"slug":"morning-mail","hash":"`+hash+`"}`); rerr == nil {
			t.Errorf("%s was imported", name)
		}
	}
}

// A tool folder is one MCP server, and its tools have names of their own: changed code resets the
// rule of every tool of the server, whatever it is called (FR-55, D-165).
func TestChangedCodeResetsEveryToolOfTheServer(t *testing.T) {
	s, _, root := builderFix(t)
	writeAgent(t, root, "", mailFiles())
	importMail(t, s)
	ctx := context.Background()
	id := mailTool(t, s).ID
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.store.UpsertTools(ctx, id, []store.ToolInput{
		{Name: "list_messages", Title: "List", InputSchema: "{}", SchemaHash: "h1"},
		{Name: "read_message", Title: "Read", InputSchema: "{}", SchemaHash: "h2"},
	}, now, "test"); err != nil {
		t.Fatal(err)
	}
	rev, err := s.store.SourceRevision(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := s.store.SetToolRules(ctx, id, rev, []store.RuleChange{
		{Name: "list_messages", Rule: store.RuleRuns, ReviewedHash: "h1", Reversible: &yes},
		{Name: "read_message", Rule: store.RuleAsks, ReviewedHash: "h2"},
	}, now, "test"); err != nil {
		t.Fatal(err)
	}
	// The last import did not reach its final record: the entry still says which code it runs.
	recs, err := s.loadImports()
	if err != nil {
		t.Fatal(err)
	}
	rec := recs.Agents["morning-mail"]
	rec.Tools = nil
	recs.Agents["morning-mail"] = rec
	if err := s.saveImports(recs); err != nil {
		t.Fatal(err)
	}
	changeMailCode(t, root, "// reads mail, changed\n")
	importMail(t, s)
	tools, err := s.store.ListTools(ctx, id)
	if err != nil || len(tools) != 2 {
		t.Fatalf("tools: %+v %v", tools, err)
	}
	for _, tl := range tools {
		if tl.Rule != store.RuleOff || tl.Reversible {
			t.Errorf("after changed code, %s has rule %q, reversible %v; want off and not reversible", tl.Name, tl.Rule, tl.Reversible)
		}
	}
}

// Importing changed files keeps what the owner set on the routine: its narrowing and its runner.
func TestImportKeepsTheOwnersNarrowingAndRunner(t *testing.T) {
	s, _, root := builderFix(t)
	writeAgent(t, root, "", mailFiles())
	id := importMail(t, s)["routineId"].(string)
	ctx := context.Background()
	r, err := s.store.GetRoutine(ctx, id)
	if err != nil || r == nil {
		t.Fatal(err)
	}
	key := mailTool(t, s).ID + "/list_messages"
	r.Narrow = map[string]string{key: "off", strings.Repeat("0", 32) + "/gone": "off"}
	r.Runner = "assistant-shell"
	if err := s.store.PutRoutine(ctx, *r); err != nil {
		t.Fatal(err)
	}
	writeAgent(t, root, "", map[string]string{"morning-mail/agent.md": "Read the mail and list it."})
	importMail(t, s)
	r, err = s.store.GetRoutine(ctx, id)
	if err != nil || r.CurrentVersion != 2 {
		t.Fatalf("routine: %+v %v", r, err)
	}
	if len(r.Narrow) != 1 || r.Narrow[key] != "off" || r.Runner != "assistant-shell" {
		t.Fatalf("after import: narrow %v runner %q", r.Narrow, r.Runner)
	}
}

// "Change with an agent" changes the routine it was opened from: the copy names the routine's servers,
// and its import is the routine's next version, not a second routine.
func TestCopyOfARoutineImportsAsItsNextVersion(t *testing.T) {
	s, _, root := builderFix(t)
	writeAgent(t, root, "", mailFiles())
	id := importMail(t, s)["routineId"].(string)
	res, rerr := callBuilder(t, s, "_acpcode/builder/prepare", `{"routineId":"`+id+`","goal":"Also list tasks"}`)
	if rerr != nil {
		t.Fatalf("prepare: %+v", rerr)
	}
	slug := res.(map[string]any)["slug"].(string)
	writeAgent(t, root, slug, map[string]string{"agent.md": "Read the mail, summarise it and list the tasks."})
	check, rerr := callBuilder(t, s, "_acpcode/builder/check", `{"slug":"`+slug+`"}`)
	if rerr != nil {
		t.Fatalf("check: %+v", rerr)
	}
	m := check.(map[string]any)
	servers := m["servers"].([]map[string]any)
	if len(servers) != 1 || servers[0]["name"] != "mail-reader" || servers[0]["found"] != true {
		t.Fatalf("servers: %v", servers)
	}
	if _, ok := m["changes"]; ok {
		t.Error("a folder that was never imported has no changes since an import")
	}
	out, rerr := callBuilder(t, s, "_acpcode/builder/import", `{"slug":"`+slug+`","hash":"`+m["hash"].(string)+`"}`)
	if rerr != nil {
		t.Fatalf("import: %+v", rerr)
	}
	if got := out.(map[string]any); got["routineId"] != id || got["version"].(int64) != 2 {
		t.Fatalf("import: %+v, want version 2 of %s", got, id)
	}
	list, err := s.store.ListRoutines(context.Background())
	if err != nil || len(list) != 1 {
		t.Fatalf("routines: %d %v, want 1", len(list), err)
	}
}
