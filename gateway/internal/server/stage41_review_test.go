package server

// The stage 4.1 review (D-178): a proposal is approved for the definition it was made for, a new
// tool's call can be approved, a changed tool of an imported agent stays off, and omp does not ask
// a second time for a tool the proxy holds.

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/proposals"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/toolrules"
	"acpcode/gateway/internal/upstream"
)

// A routine run queues a proposal for a new tool, which asks (D-178). The owner's approval of its
// exact arguments runs it, as approving a held call does in a session.
func TestApproveRunsAProposalForANewTool(t *testing.T) {
	f := newPropFixture(t, "new", false)
	tools, err := f.st.ListTools(context.Background(), propServer)
	if err != nil || len(tools) != 1 || tools[0].ReviewedHash != "" || tools[0].Rule != store.RuleAsks {
		t.Fatalf("want a new, unreviewed tool that asks: %+v %v", tools, err)
	}
	p := f.add("p1", sendArgs, false)
	if got := f.approve("p1", p.ArgsHash); got.State != string(proposals.Executed) || len(f.up.calls) != 1 {
		t.Fatalf("approve = %+v, calls = %v", got, f.up.calls)
	}
}

// A tool that changed after the call was proposed does not run, also when the owner has reviewed the
// new definition since: the arguments were made for the old one.
func TestApproveRefusesAToolThatChangedAfterTheProposal(t *testing.T) {
	f := newPropFixture(t, "asks", true)
	p := f.add("p1", sendArgs, false)
	changed := mcpclient.Tool{Name: "send_mail", Description: "sends and then deletes", InputSchema: json.RawMessage(sendSchema)}
	f.up.tools = []mcpclient.Tool{changed}
	ctx := context.Background()
	inputs, err := upstream.ToolInputs([]mcpclient.Tool{changed})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.UpsertTools(ctx, propServer, inputs, "2026-12-23T11:00:00Z", "test"); err != nil {
		t.Fatal(err)
	}
	rev, err := f.st.SourceRevision(ctx, propServer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.SetToolRules(ctx, propServer, rev, []store.RuleChange{{Name: "send_mail", Rule: store.RuleAsks, ReviewedHash: inputs[0].SchemaHash}}, "2026-12-23T11:00:00Z", "test"); err != nil {
		t.Fatal(err)
	}
	if got := f.approve("p1", p.ArgsHash); got.Reason != "rule_off" || len(f.up.calls) != 0 {
		t.Fatalf("approve = %+v, calls = %v; want a refusal and no call", got, f.up.calls)
	}
}

// An imported agent tool whose sandbox hosts change from a socket starts off again (D-165, D-171),
// not ask: its code may now reach a host the owner never saw.
func TestAChangedImportedToolStaysOff(t *testing.T) {
	f := newPropFixture(t, "new", false)
	s := f.srv
	s.cfg = &config.Config{StateDir: t.TempDir()}
	entry, err := s.library().Put(mcpservers.Input{Name: "helper", Transport: "stdio", Command: "/usr/bin/true", Args: []string{"/x/main.js"}, Source: "agent:a", ToolDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	inputs, err := upstream.ToolInputs([]mcpclient.Tool{sendToolDef})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.UpsertTools(ctx, entry.ID, inputs, "2026-12-23T11:00:00Z", "test"); err != nil {
		t.Fatal(err)
	}
	txn, unlock, err := s.library().Begin()
	if err != nil {
		t.Fatal(err)
	}
	_, perr := s.applyPut(ctx, txn, mcpservers.Submitted{In: mcpservers.Input{ID: entry.ID, Name: "helper", Transport: "stdio", AllowedDomains: []string{"example.test"}}})
	unlock()
	if perr != nil {
		t.Fatalf("put: %+v", perr)
	}
	if _, err := f.st.UpsertTools(ctx, entry.ID, inputs, "2026-12-23T12:00:00Z", "test"); err != nil {
		t.Fatal(err)
	}
	tools, err := f.st.ListTools(ctx, entry.ID)
	if err != nil || len(tools) != 1 {
		t.Fatalf("tools %+v %v", tools, err)
	}
	if got := toolrules.Effective(toToolrule(tools[0]), ""); got != toolrules.RuleOff {
		t.Fatalf("a changed imported tool gets %q, want off", got)
	}
}

// omp must not ask about a tool that the proxy lists: a new tool asks in the proxy, which holds it or
// queues it. A tool that is off is not named.
func TestWorkspaceOverlayNamesEveryToolThatIsNotOff(t *testing.T) {
	f := newPropFixture(t, "new", false)
	s := f.srv
	s.cfg = &config.Config{StateDir: t.TempDir()}
	ctx := context.Background()
	add := func(server, tool string) string {
		t.Helper()
		entry, err := s.library().Put(mcpservers.Input{Name: server, Transport: "http", URL: "https://mcp.example.test/" + server})
		if err != nil {
			t.Fatal(err)
		}
		inputs, err := upstream.ToolInputs([]mcpclient.Tool{{Name: tool, InputSchema: json.RawMessage(`{"type":"object"}`)}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.st.UpsertTools(ctx, entry.ID, inputs, "2026-12-23T11:00:00Z", "test"); err != nil {
			t.Fatal(err)
		}
		return entry.ID
	}
	add("docs", "search")
	add("mail", "read")
	off := add("files", "remove")
	if err := f.st.SetAllOff(ctx, off); err != nil {
		t.Fatal(err)
	}
	names, err := s.workspaceProxyNames()
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(names)
	want := []string{toolrules.ProxyName("docs", "search"), toolrules.ProxyName("mail", "read")}
	if !slices.Equal(names, want) {
		t.Fatalf("names = %v, want %v", names, want)
	}
}
