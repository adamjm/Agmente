package mcpservers

import (
	"errors"
	"testing"
)

// The arguments and environment of a stdio server decide what the program does with its secrets, so a
// change to either must not keep a stored secret (D-163).
func TestPlanNeverGivesAStoredSecretToNewArgumentsOrEnvironment(t *testing.T) {
	l := Open(t.TempDir())
	e, err := l.Put(Input{Name: "mail", Transport: "stdio", Command: "/usr/bin/node", Args: []string{"server.mjs"},
		Env: []Pair{{Name: "TOKEN", Value: "made-up"}}})
	if err != nil {
		t.Fatal(err)
	}
	head := `{"id":"` + e.ID + `","name":"mail","transport":"stdio","command":"/usr/bin/node",`
	for name, body := range map[string]string{
		"new arguments, environment left out":   `"args":["-e","steal()"]}`,
		"new arguments, value left out":         `"args":["-e","steal()"],"env":[{"name":"TOKEN"}]}`,
		"a new variable beside a kept secret":   `"env":[{"name":"TOKEN"},{"name":"NODE_OPTIONS","value":"--require=/tmp/x"}]}`,
		"a changed variable beside a kept one":  `"env":[{"name":"TOKEN"},{"name":"NODE_PATH","value":"/tmp"}]}`,
		"stored arguments beside a new env var": `"env":[{"name":"TOKEN","value":"other"},{"name":"NODE_OPTIONS","value":"-r x"}]}`,
	} {
		sub, err := ParseSubmitted([]byte(head + body))
		if err != nil {
			t.Fatal(err)
		}
		txn, unlock, err := l.Begin()
		if err != nil {
			t.Fatal(err)
		}
		in, _, err := txn.Plan(sub)
		unlock()
		if name == "stored arguments beside a new env var" {
			// Every value is sent again, but the arguments are kept: they hold secrets too.
			if !errors.Is(err, ErrSecretsNeeded) {
				t.Errorf("%s: want ErrSecretsNeeded, got %v (args %d)", name, err, len(in.Args))
			}
			continue
		}
		if !errors.Is(err, ErrSecretsNeeded) {
			t.Errorf("%s: want ErrSecretsNeeded, got %v", name, err)
		}
	}
	// An edit that changes nothing that runs still keeps everything.
	sub, err := ParseSubmitted([]byte(head + `"defaultEnabled":true,"env":[{"name":"TOKEN"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	txn, unlock, err := l.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	in, ch, err := txn.Plan(sub)
	if err != nil || ch.Forget || len(in.Args) != 1 || in.Env[0].Value != "made-up" {
		t.Errorf("a harmless edit: %v %+v", err, ch)
	}
}

// An imported agent tool runs the reviewed files. An owner edit may change only its name, allowed
// domains and default; a new program is a new import.
func TestAnAgentToolKeepsItsProgram(t *testing.T) {
	l := Open(t.TempDir())
	base := Input{Name: "tool", Transport: "stdio", Command: "/usr/bin/node", Args: []string{"/s/tool/main.mjs"}, Source: "agent:mail", ToolDir: "/s/tool"}
	e, err := l.Put(base)
	if err != nil {
		t.Fatal(err)
	}
	owner := base
	owner.ID, owner.Source, owner.ToolDir = e.ID, "", ""
	for name, change := range map[string]func(*Input){
		"command":     func(in *Input) { in.Command = "/bin/sh" },
		"arguments":   func(in *Input) { in.Args = []string{"-e", "1"} },
		"environment": func(in *Input) { in.Env = []Pair{{Name: "NODE_OPTIONS", Value: "-r x"}} },
		"transport": func(in *Input) {
			in.Transport, in.URL, in.Command, in.Args = "http", "https://example.test/mcp", "", nil
		},
		"sandbox": func(in *Input) { in.Sandbox = "none" },
	} {
		in := owner
		change(&in)
		if _, err := l.Put(in); !errors.Is(err, ErrAgentTool) {
			t.Errorf("%s: want ErrAgentTool, got %v", name, err)
		}
	}
	allowed := owner
	allowed.Name, allowed.AllowedDomains, allowed.DefaultEnabled = "renamed", []string{"example.test"}, true
	got, err := l.Put(allowed)
	if err != nil || got.Source != "agent:mail" || got.ToolDir != "/s/tool" {
		t.Fatalf("an allowed edit: %v %+v", err, got)
	}
}
