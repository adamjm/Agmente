package proxy

import (
	"encoding/json"
	"testing"

	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/toolrules"
)

// runSetup mints a run with the given narrowing and write cap over one read and one change tool.
func runSetup(t *testing.T, narrow map[string]string, maxWrites int) (*harness, *fakeUp, *fakeCat, []Server, string) {
	t.Helper()
	read := liveTool(t, "list_items", "list items")
	change := liveTool(t, "write_item", "writes")
	up := &fakeUp{tools: []mcpclient.Tool{read, change}, result: json.RawMessage(`{"content":[{"type":"text","text":"ok"}]}`)}
	cat := newCat()
	cat.set("m1", "list_items", reviewed(t, read, toolrules.ClassRead, toolrules.RuleRuns))
	cat.set("m1", "write_item", reviewed(t, change, toolrules.ClassChange, toolrules.RuleRuns))
	h := newHarnessWith(t, cat, Options{Queue: &fakeQueue{}})
	servers := []Server{{ID: "m1", Name: "mail", Upstream: up}}
	return h, up, cat, servers, h.p.MintRun("r1", servers, toolrules.ModeRun, narrow, maxWrites)
}

// NFR-19: writes that a run forwards are capped; reads are not counted, and a new token for the same
// key keeps the count and the cap.
func TestRunCapsForwardedWrites(t *testing.T) {
	h, up, _, servers, token := runSetup(t, nil, 2)
	call := func(token, name string) bool {
		res, _ := h.rpc(t, token, "tools/call", `{"name":"`+name+`","arguments":{}}`)
		return res["isError"] != true
	}
	if !call(token, "mail_write_item") || !call(token, "mail_list_items") || !call(token, "mail_write_item") {
		t.Fatal("calls under the cap were refused")
	}
	again := h.p.Mint("r1", servers)
	if call(again, "mail_write_item") {
		t.Fatal("a third write ran")
	}
	if !call(again, "mail_list_items") || up.callCount() != 4 {
		t.Fatalf("upstream calls = %d, want 4", up.callCount())
	}
}

// FR-60: narrowing applies, an empty or odd value is off, and a later loosening of the owner's rule
// does not reach the run.
func TestRunNarrowingAndSnapshot(t *testing.T) {
	for _, value := range []string{"off", "", "nonsense"} {
		h, up, _, _, token := runSetup(t, map[string]string{"m1/write_item": value}, 5)
		if got := listed(t, h, token); len(got) != 1 || got[0] != "mail_list_items" {
			t.Fatalf("narrow %q listed %v", value, got)
		}
		h.rpc(t, token, "tools/call", `{"name":"mail_write_item","arguments":{}}`)
		if up.callCount() != 0 {
			t.Fatalf("narrow %q: the call ran", value)
		}
	}

	read := liveTool(t, "list_items", "list items")
	up := &fakeUp{tools: []mcpclient.Tool{read}, result: json.RawMessage(`{"content":[]}`)}
	cat := newCat()
	cat.set("m1", "list_items", reviewed(t, read, toolrules.ClassRead, toolrules.RuleOff))
	h := newHarnessWith(t, cat, Options{Queue: &fakeQueue{}})
	token := h.p.MintRun("r2", []Server{{ID: "m1", Name: "mail", Upstream: up}}, toolrules.ModeRehearsal, nil, 5)
	cat.set("m1", "list_items", reviewed(t, read, toolrules.ClassRead, toolrules.RuleRuns))
	if got := listed(t, h, token); len(got) != 0 {
		t.Fatalf("a loosened rule reached the run: %v", got)
	}
}
