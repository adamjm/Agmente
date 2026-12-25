package mcpservers

import (
	"errors"
	"testing"
)

// The phone does not know an imported tool's program. An edit that names none keeps it, so a new name,
// default or list of allowed hosts can be saved; new hosts still send the tools to Off.
func TestAnEditWithoutAProgramKeepsAnAgentTools(t *testing.T) {
	l := Open(t.TempDir())
	e, err := l.Put(Input{Name: "tool", Transport: "stdio", Command: "/usr/bin/node", Args: []string{"/s/tool/main.mjs"}, Source: "agent:mail", ToolDir: "/s/tool"})
	if err != nil {
		t.Fatal(err)
	}
	plan := func(entry string) (Input, Change, error) {
		t.Helper()
		sub, err := ParseSubmitted([]byte(entry))
		if err != nil {
			t.Fatal(err)
		}
		tx, done, err := l.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer done()
		in, ch, err := tx.Plan(sub)
		if err == nil {
			err = tx.CheckAgentTool(in)
		}
		return in, ch, err
	}
	in, ch, err := plan(`{"id":"` + e.ID + `","name":"renamed","transport":"stdio","env":[],"defaultEnabled":true}`)
	if err != nil || in.Command != "/usr/bin/node" || len(in.Args) != 1 || ch.Forget {
		t.Fatalf("a new name: %v %+v %+v", err, in, ch)
	}
	in, ch, err = plan(`{"id":"` + e.ID + `","name":"tool","transport":"stdio","allowedDomains":["example.test"]}`)
	if err != nil || in.Command != "/usr/bin/node" || !ch.Forget {
		t.Fatalf("new hosts: %v %+v %+v", err, in, ch)
	}
	if _, _, err = plan(`{"id":"` + e.ID + `","name":"tool","transport":"stdio","args":["-e","1"]}`); !errors.Is(err, ErrAgentTool) {
		t.Fatalf("new arguments: %v", err)
	}
	if _, _, err = plan(`{"id":"` + e.ID + `","name":"tool","transport":"stdio","command":"/bin/sh"}`); err == nil {
		t.Fatal("a new program was accepted")
	}
}
