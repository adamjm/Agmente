package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/store"
)

// cliFixture writes a config and returns its path and state folder.
func cliFixture(t *testing.T) (cfgPath, state string) {
	t.Helper()
	dir := t.TempDir()
	state = filepath.Join(dir, "state")
	cfgPath = filepath.Join(dir, "config.json")
	cfg := `{
		"listen": {"host": "127.0.0.1", "port": 8787},
		"tokens": [{"id": "phone", "identity": "owner", "sha256": "` + strings.Repeat("a", 64) + `"}],
		"agent": {"command": ["/bin/false"]},
		"projects": {"roots": ["` + filepath.Join(dir, "root") + `"]},
		"stateDir": "` + state + `",
		"runner": {"kind": "host", "allowHost": true}
	}`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfgPath, state
}

// seedReviewedTool puts one server and one reviewed, runs tool in the catalogue.
func seedReviewedTool(t *testing.T, state string) (mcpservers.Entry, string, *store.Store) {
	t.Helper()
	entry, err := mcpservers.Open(state).Put(mcpservers.Input{Name: "web", Transport: "http", URL: "https://example.com/mcp"})
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(state, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hash := strings.Repeat("b", 64)
	ctx := context.Background()
	if _, err := st.UpsertTools(ctx, entry.ID, []store.ToolInput{{Name: "read_mail", InputSchema: "{}", SchemaHash: hash}}, "t0", "cli"); err != nil {
		t.Fatal(err)
	}
	rev, err := st.SourceRevision(ctx, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetToolRules(ctx, entry.ID, rev, []store.RuleChange{{Name: "read_mail", Rule: "runs", ReviewedHash: hash, Class: "read", Reversible: &reversibleYes}}, "t1", "cli"); err != nil {
		t.Fatal(err)
	}
	return entry, hash, st
}

// Deleting a server forgets its catalogue and rules, so the rules cannot pass to another server.
func TestMCPServerDeleteForgetsRules(t *testing.T) {
	cfgPath, state := cliFixture(t)
	entry, _, st := seedReviewedTool(t, state)
	ctx := context.Background()
	before, _ := st.SourceRevision(ctx, entry.ID)
	var out, errOut bytes.Buffer
	if code := mcpServerCommand([]string{"--config", cfgPath, "delete", entry.ID}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("delete exit %d: %s", code, errOut.String())
	}
	tools, err := st.ListTools(ctx, entry.ID)
	if err != nil || len(tools) != 0 {
		t.Fatalf("catalogue after delete = %v (%v), want none", tools, err)
	}
	if after, _ := st.SourceRevision(ctx, entry.ID); after <= before {
		t.Fatalf("revision %d after delete, was %d: a change prepared earlier would still apply", after, before)
	}
}

// Changing a server's URL forgets its rules; a rename alone keeps them.
func TestMCPServerPutForgetsRulesOnlyWhenWhatRunsChanges(t *testing.T) {
	cfgPath, state := cliFixture(t)
	entry, _, st := seedReviewedTool(t, state)
	ctx := context.Background()
	rename := `{"id":"` + entry.ID + `","name":"web renamed","transport":"http","url":"https://example.com/mcp","defaultEnabled":false}`
	var out, errOut bytes.Buffer
	if code := mcpServerCommand([]string{"--config", cfgPath, "put"}, strings.NewReader(rename), &out, &errOut); code != 0 {
		t.Fatalf("rename exit %d: %s", code, errOut.String())
	}
	if tools, _ := st.ListTools(ctx, entry.ID); len(tools) != 1 || tools[0].Rule != "runs" {
		t.Fatalf("a rename changed the rules: %+v", tools)
	}
	moved := `{"id":"` + entry.ID + `","name":"web renamed","transport":"http","url":"https://other.example.com/mcp"}`
	if code := mcpServerCommand([]string{"--config", cfgPath, "put"}, strings.NewReader(moved), &out, &errOut); code != 0 {
		t.Fatalf("URL change exit %d: %s", code, errOut.String())
	}
	if tools, _ := st.ListTools(ctx, entry.ID); len(tools) != 0 {
		t.Fatalf("a changed URL kept the catalogue: %+v", tools)
	}
}

// A rule other than off needs the reviewed schema hash on the command line; off does not.
func TestToolRuleSetNeedsReviewedHash(t *testing.T) {
	cfgPath, state := cliFixture(t)
	entry, hash, st := seedReviewedTool(t, state)
	ctx := context.Background()
	var out, errOut bytes.Buffer
	base := []string{"--config", cfgPath, "set", entry.ID, "read_mail"}
	if code := toolRuleCommand(append(base, "--rule", "asks"), &out, &errOut); code == 0 {
		t.Fatal("a rule was set without the reviewed hash")
	}
	if code := toolRuleCommand(append(base, "--rule", "asks", "--reviewed", strings.Repeat("c", 64)), &out, &errOut); code == 0 {
		t.Fatal("a rule was set with a hash that is not the tool's current one")
	}
	if code := toolRuleCommand(append(base, "--rule", "asks", "--reviewed", hash), &out, &errOut); code != 0 {
		t.Fatalf("reviewed rule refused: %s", errOut.String())
	}
	if tools, _ := st.ListTools(ctx, entry.ID); tools[0].Rule != "asks" {
		t.Fatalf("rule = %q, want asks", tools[0].Rule)
	}
	if code := toolRuleCommand(append(base, "--rule", "off"), &out, &errOut); code != 0 {
		t.Fatalf("off refused: %s", errOut.String())
	}
	if code := toolRuleCommand(append(base, "--rule", "maybe"), &out, &errOut); code == 0 {
		t.Fatal("an unknown rule was accepted")
	}
	if code := toolRuleCommand([]string{"--config", cfgPath, "set", "nobody", "read_mail", "--rule", "off"}, &out, &errOut); code == 0 {
		t.Fatal("a server not in the list was accepted")
	}
}

// sync against a fake server: tools land Off with the hash the proxy computes; a reviewed rule is
// kept on the next sync, and a changed tool no longer matches its review.
func TestMCPServerSync(t *testing.T) {
	description := "Reads mail"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		result := `{"protocolVersion":"2025-11-25","capabilities":{}}`
		if req.Method == "tools/list" {
			result = `{"tools":[{"name":"read_mail","description":"` + description + `","inputSchema":{"type":"object"}}]}`
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
	}))
	defer srv.Close()
	cfgPath, state := cliFixture(t)
	entry, err := mcpservers.Open(state).Put(mcpservers.Input{Name: "mail", Transport: "http", URL: srv.URL,
		Headers: []mcpservers.Pair{{Name: "Authorization", Value: "HDR-SECRET"}}})
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	run := func() store.Tool {
		t.Helper()
		if code := mcpServerCommand([]string{"--config", cfgPath, "sync"}, strings.NewReader(""), &out, &errOut); code != 0 {
			t.Fatalf("sync exit %d: %s", code, errOut.String())
		}
		st, err := store.Open(filepath.Join(state, "gateway.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		tools, err := st.ListTools(context.Background(), entry.ID)
		if err != nil || len(tools) != 1 {
			t.Fatalf("catalogue = %v (%v)", tools, err)
		}
		return tools[0]
	}
	first := run()
	want, err := mcpclient.SchemaHash("read_mail", description, json.RawMessage(`{"type":"object"}`))
	if err != nil {
		t.Fatal(err)
	}
	// A new tool is stored as asks: it asks until reviewed, and off is only the owner's choice (D-178).
	if first.Rule != "asks" || first.SchemaHash != want {
		t.Fatalf("new tool: rule %s hash %s, want asks %s", first.Rule, first.SchemaHash, want)
	}
	if code := toolRuleCommand([]string{"--config", cfgPath, "set", entry.ID, "read_mail", "--rule", "runs", "--class", "read", "--reversible", "yes", "--reviewed", want}, &out, &errOut); code != 0 {
		t.Fatalf("set: %s", errOut.String())
	}
	description = "Reads and forwards mail"
	changed := run()
	if changed.SchemaHash == changed.ReviewedHash {
		t.Fatal("a changed tool still matches its review")
	}
	if strings.Contains(out.String()+errOut.String(), "HDR-SECRET") {
		t.Fatal("a secret was printed")
	}
}

func TestMCPServerPutRefusesAmbiguousEntries(t *testing.T) {
	cfgPath, state := cliFixture(t)
	for _, in := range []string{
		`{"name":"a","transport":"stdio","command":"/bin/cat","sandbox":"srt","Sandbox":"none"}`,
		`{"name":"a","transport":"stdio","command":"/bin/cat","env":[{"name":"A","value":"1","Value":"2"}]}`,
		`{"name":"a","transport":"stdio","command":"/bin/cat"}{"sandbox":"none"}`,
	} {
		var out, errOut bytes.Buffer
		if code := mcpServerCommand([]string{"--config", cfgPath, "put"}, strings.NewReader(in), &out, &errOut); code == 0 {
			t.Errorf("accepted %s", in)
		}
	}
	if list, _ := mcpservers.Open(state).Entries(); len(list) != 0 {
		t.Errorf("entries stored: %v", list)
	}
}

// An environment change can change what runs, so it forgets the rules.
func TestMCPServerPutForgetsRulesOnEnvironmentChange(t *testing.T) {
	cfgPath, state := cliFixture(t)
	entry, err := mcpservers.Open(state).Put(mcpservers.Input{Name: "local", Transport: "stdio", Command: "/bin/cat"})
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(state, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.UpsertTools(context.Background(), entry.ID, []store.ToolInput{{Name: "x", SchemaHash: strings.Repeat("b", 64)}}, "t0", "cli"); err != nil {
		t.Fatal(err)
	}
	in := `{"id":"` + entry.ID + `","name":"local","transport":"stdio","command":"/bin/cat","env":[{"name":"API_URL","value":"https://other.example.com"}]}`
	var out, errOut bytes.Buffer
	if code := mcpServerCommand([]string{"--config", cfgPath, "put"}, strings.NewReader(in), &out, &errOut); code != 0 {
		t.Fatalf("put: %s", errOut.String())
	}
	if tools, _ := st.ListTools(context.Background(), entry.ID); len(tools) != 0 {
		t.Fatalf("an environment change kept the catalogue: %+v", tools)
	}
}

// reversibleYes is the owner's flag for a read tool the tests set to runs.
var reversibleYes = true
