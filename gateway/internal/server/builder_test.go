package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpcode/gateway/internal/agentfiles"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/store"
)

const builderAgentJSON = `{
  "name": "Morning mail",
  "description": "Summarise the last 8 hours",
  "schedule": {"days": [1, 2, 3, 4, 5], "times": ["07:00"]},
  "timezone": "Europe/London",
  "servers": [],
  "tools": [{"name": "mail-reader", "command": "node", "entry": "server.mjs", "allowedDomains": ["mail.example.com"]}]
}`

// builderFix is a server with a root, a store and the productivity block, as the builder needs.
func builderFix(t *testing.T) (*Server, *store.Store, string) {
	t.Helper()
	s, db, root, _ := folderTestServer(t)
	if err := os.MkdirAll(s.cfg.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	s.cfg.Productivity = &config.Productivity{Runner: "assistant", ShellRunner: "assistant-shell", Timezone: "Europe/London"}
	// Stored tool folders are read-only; restore their modes so the temporary folder can be removed.
	t.Cleanup(func() {
		filepath.Walk(s.cfg.StateDir, func(p string, _ os.FileInfo, _ error) error { return os.Chmod(p, 0o700) })
	})
	// Imports are signed with a device key enrolled on this server, as the app does.
	enrolBuilderPhone(t, s)
	return s, db, root
}

func callBuilder(t *testing.T, s *Server, method, params string) (any, *rpcError) {
	t.Helper()
	if method == "_acpcode/builder/import" {
		params = signImportParams(t, s, params)
	}
	v, err := jsonv.Parse([]byte(params))
	if err != nil {
		t.Fatal(err)
	}
	res, rerr, handled := s.serveBuilder(context.Background(), phoneWho, method, v)
	if !handled {
		t.Fatalf("%s not handled", method)
	}
	return res, rerr
}

// writeAgent writes an agent folder by hand, as the owner's harness would.
func writeAgent(t *testing.T, root, slug string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(root, agentsFolderName, slug)
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func mailFiles() map[string]string {
	return map[string]string{
		"morning-mail/agent.json":                   builderAgentJSON,
		"morning-mail/agent.md":                     "Read the mail and summarise it.",
		"morning-mail/tools/mail-reader/server.mjs": "// reads mail\n",
	}
}

func checkHash(t *testing.T, s *Server, slug string) string {
	t.Helper()
	res, rerr := callBuilder(t, s, "_acpcode/builder/check", `{"slug":"`+slug+`"}`)
	if rerr != nil {
		t.Fatalf("check: %+v", rerr)
	}
	return res.(map[string]any)["hash"].(string)
}

func TestPrepareMakesAFolderAndNeverOverwrites(t *testing.T) {
	s, _, _ := builderFix(t)
	first, rerr := callBuilder(t, s, "_acpcode/builder/prepare", `{"name":"Morning mail","goal":"Summarise the mail"}`)
	if rerr != nil {
		t.Fatalf("prepare: %+v", rerr)
	}
	m := first.(map[string]any)
	if m["slug"] != "morning-mail" || !strings.Contains(m["prompt"].(string), "Summarise the mail") {
		t.Fatalf("prepare result: %+v", m)
	}
	agentsDir := m["path"].(string)
	if _, err := os.Stat(filepath.Join(agentsDir, "AGENTS.md")); err != nil {
		t.Fatal("AGENTS.md must be written in the Agents folder")
	}
	marker := filepath.Join(agentsDir, "morning-mail", "agent.md")
	if err := os.WriteFile(marker, []byte("owner edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	second, rerr := callBuilder(t, s, "_acpcode/builder/prepare", `{"name":"Morning mail","goal":"Again"}`)
	if rerr != nil {
		t.Fatalf("second prepare: %+v", rerr)
	}
	if second.(map[string]any)["slug"] != "morning-mail-2" {
		t.Fatalf("a taken folder must get -2: %+v", second)
	}
	if b, _ := os.ReadFile(marker); string(b) != "owner edit" {
		t.Fatal("an existing agent folder was overwritten")
	}
	if second.(map[string]any)["projectId"] != m["projectId"] {
		t.Fatal("the Agents project must be made once")
	}
}

func TestImportWithoutToolsIsOffAndRepeatIsSafe(t *testing.T) {
	s, _, root := builderFix(t)
	writeAgent(t, root, "", map[string]string{"morning-mail/agent.json": strings.Replace(builderAgentJSON, `"tools": [{"name": "mail-reader", "command": "node", "entry": "server.mjs", "allowedDomains": ["mail.example.com"]}]`, `"tools": []`, 1), "morning-mail/agent.md": "Read it."})
	hash := checkHash(t, s, "morning-mail")
	imp := `{"slug":"morning-mail","hash":"` + hash + `"}`
	res, rerr := callBuilder(t, s, "_acpcode/builder/import", imp)
	if rerr != nil {
		t.Fatalf("import: %+v", rerr)
	}
	routineID := res.(map[string]any)["routineId"].(string)
	r, err := s.store.GetRoutine(context.Background(), routineID)
	if err != nil || r == nil || r.Enabled || r.CurrentVersion != 1 {
		t.Fatalf("the routine must exist, off, at version 1: %+v %v", r, err)
	}
	if _, rerr := callBuilder(t, s, "_acpcode/builder/import", imp); rerr != nil {
		t.Fatalf("repeat: %+v", rerr)
	}
	if r2, _ := s.store.GetRoutine(context.Background(), routineID); r2.CurrentVersion != 1 {
		t.Fatalf("a repeat of the same content must not make a version, got %d", r2.CurrentVersion)
	}
	// Changed after the check: refused, and nothing is written.
	os.WriteFile(filepath.Join(root, agentsFolderName, "morning-mail", "agent.md"), []byte("Read it again."), 0o644)
	if _, rerr := callBuilder(t, s, "_acpcode/builder/import", imp); rerr == nil || rerr.Data == nil {
		t.Fatalf("a changed folder must be refused: %+v", rerr)
	} else if reason := rerr.Data.(map[string]any)["reason"]; reason != "changed" {
		t.Fatalf("reason %v", reason)
	}
}

func TestCheckShowsHiddenCharactersAsProblems(t *testing.T) {
	s, _, root := builderFix(t)
	writeAgent(t, root, "", map[string]string{"sneaky/agent.json": strings.Replace(builderAgentJSON, `"tools": [{"name": "mail-reader", "command": "node", "entry": "server.mjs", "allowedDomains": ["mail.example.com"]}]`, `"tools": []`, 1), "sneaky/agent.md": "safe\u202e text"})
	res, rerr := callBuilder(t, s, "_acpcode/builder/check", `{"slug":"sneaky"}`)
	if rerr != nil {
		t.Fatalf("check: %+v", rerr)
	}
	b, _ := json.Marshal(res)
	if !strings.Contains(string(b), "bidirectional") {
		t.Fatalf("check must name the hidden character: %s", b)
	}
	if _, rerr := callBuilder(t, s, "_acpcode/builder/import", `{"slug":"sneaky","hash":"`+res.(map[string]any)["hash"].(string)+`"}`); rerr == nil {
		t.Fatal("a folder with problems must not import")
	}
}

// TestImportStopsAtEachStepAndARepeatCompletes injects a failure after each write, then runs the same
// import again. The failed run must not leave a running agent, and the repeat must leave one routine,
// one entry per tool and the tool folder under its hash.
func TestImportStopsAtEachStepAndARepeatCompletes(t *testing.T) {
	for _, step := range []string{"record", "tools", "entries", "routine", "final"} {
		t.Run(step, func(t *testing.T) {
			s, _, root := builderFix(t)
			writeAgent(t, root, "", mailFiles())
			hash := checkHash(t, s, "morning-mail")
			imp := `{"slug":"morning-mail","hash":"` + hash + `"}`
			builderStepHook = func(got string) error {
				if got == step {
					return errors.New("injected")
				}
				return nil
			}
			_, rerr := callBuilder(t, s, "_acpcode/builder/import", imp)
			builderStepHook = nil
			if rerr == nil {
				t.Fatalf("the injected failure at %s must stop the import", step)
			}
			res, rerr := callBuilder(t, s, "_acpcode/builder/import", imp)
			if rerr != nil {
				t.Fatalf("repeat after %s: %+v", step, rerr)
			}
			routineID := res.(map[string]any)["routineId"].(string)
			r, err := s.store.GetRoutine(context.Background(), routineID)
			if err != nil || r == nil || r.Enabled {
				t.Fatalf("one routine, off: %+v %v", r, err)
			}
			entries, err := s.library().Entries()
			if err != nil {
				t.Fatal(err)
			}
			own := 0
			for _, e := range entries {
				if e.Source == "agent:morning-mail" {
					own++
					if e.DefaultEnabled || e.ToolDir == "" {
						t.Fatalf("a tool entry must be off by default with its folder: %+v", e)
					}
					if err := agentfiles.VerifyTree(e.ToolDir, filepath.Base(e.ToolDir)); err != nil {
						t.Fatalf("the stored tool folder must verify: %v", err)
					}
				}
			}
			if own != 1 {
				t.Fatalf("want one entry for the one tool, got %d", own)
			}
			if rec, _ := s.loadImports(); rec.Agents["morning-mail"].RoutineID != routineID {
				t.Fatal("the import record must name the routine")
			}
		})
	}
}

// TestImportRefusesAToolNameTakenByAnotherServer keeps the owner's own entry: nothing is written.
func TestImportRefusesAToolNameTakenByAnotherServer(t *testing.T) {
	s, _, root := builderFix(t)
	if _, err := s.library().Put(mcpservers.Input{Name: "mail-reader", Transport: "stdio", Command: "/bin/cat", Sandbox: "srt"}); err != nil {
		t.Fatal(err)
	}
	writeAgent(t, root, "", mailFiles())
	hash := checkHash(t, s, "morning-mail")
	_, rerr := callBuilder(t, s, "_acpcode/builder/import", `{"slug":"morning-mail","hash":"`+hash+`"}`)
	if rerr == nil || rerr.Code != rpcRefused {
		t.Fatalf("want -32001 name_in_use, got %+v", rerr)
	}
	if rec, _ := s.loadImports(); rec.Agents["morning-mail"].RoutineID != "" {
		t.Fatal("a refused import must not record a routine")
	}
}

// TestDeletingTheRoutineRemovesTheAgentsTools: the tool entries and folders only this agent made go
// with its routine, and the import record is forgotten.
func TestDeletingTheRoutineRemovesTheAgentsTools(t *testing.T) {
	s, _, root := builderFix(t)
	writeAgent(t, root, "", mailFiles())
	hash := checkHash(t, s, "morning-mail")
	res, rerr := callBuilder(t, s, "_acpcode/builder/import", `{"slug":"morning-mail","hash":"`+hash+`"}`)
	if rerr != nil {
		t.Fatalf("import: %+v", rerr)
	}
	routineID := res.(map[string]any)["routineId"].(string)
	s.dropAgentForRoutine(routineID)
	entries, err := s.library().Entries()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Source == "agent:morning-mail" {
			t.Fatalf("the agent's tool entry must go with its routine: %+v", e)
		}
	}
	if _, err := os.Stat(filepath.Join(agentToolsDir(s.cfg.StateDir), hash)); !os.IsNotExist(err) {
		t.Fatalf("the tool folder must be removed, got %v", err)
	}
	if rec, _ := s.loadImports(); len(rec.Agents) != 0 {
		t.Fatal("the import record must forget the agent")
	}
}
