package proxy

import (
	"context"
	"encoding/json"
	"testing"
)

// A gateway tool attached to a run session is listed beside the upstream tools and its calls run
// only the handler: the upstream server is not called.
func TestAttachedToolListedAndRunsOnlyTheHandler(t *testing.T) {
	h, up, _, _, token := runSetup(t, nil, 5)
	var got []string
	if err := h.p.AttachTool("r1", LocalTool{Name: "gateway_note", Description: "note", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(_ context.Context, args json.RawMessage) (string, error) {
			got = append(got, string(args))
			return "noted", nil
		}); err != nil {
		t.Fatal(err)
	}
	res, perr := h.rpc(t, token, "tools/list", `{}`)
	if perr != nil {
		t.Fatalf("tools/list: %v", perr)
	}
	names := toolNames(t, res)
	hasNote, hasUpstream := false, false
	for _, n := range names {
		if n == "gateway_note" {
			hasNote = true
		}
		if n == "mail_list_items" {
			hasUpstream = true
		}
	}
	if !hasNote || !hasUpstream {
		t.Fatalf("tools = %v, want gateway_note and the upstream tools", names)
	}
	res, perr = h.rpc(t, token, "tools/call", `{"name":"gateway_note","arguments":{"itemId":"t1"}}`)
	if perr != nil || res["isError"] == true {
		t.Fatalf("gateway_note call: res=%v perr=%v", res, perr)
	}
	if len(got) != 1 || got[0] != `{"itemId":"t1"}` {
		t.Fatalf("handler saw %v", got)
	}
	if up.callCount() != 0 {
		t.Fatalf("upstream was called %d times for a gateway tool", up.callCount())
	}
}

// A run session with no attached tool does not list gateway_note, and a call of that name is refused
// without running anything.
func TestNoteToolAbsentWithoutAttach(t *testing.T) {
	h, _, _, _, token := runSetup(t, nil, 5)
	res, _ := h.rpc(t, token, "tools/list", `{}`)
	for _, n := range toolNames(t, res) {
		if n == "gateway_note" {
			t.Fatal("gateway_note is listed without an attach")
		}
	}
	res, _ = h.rpc(t, token, "tools/call", `{"name":"gateway_note","arguments":{}}`)
	if res["isError"] != true {
		t.Fatalf("an unattached gateway_note call was not refused: %v", res)
	}
}

// A session takes one gateway tool, and only a live key can take one.
func TestAttachToolRefusals(t *testing.T) {
	h, _, _, _, _ := runSetup(t, nil, 5)
	noop := func(context.Context, json.RawMessage) (string, error) { return "", nil }
	tool := LocalTool{Name: "gateway_note"}
	if err := h.p.AttachTool("no-such-key", tool, noop); err == nil {
		t.Fatal("attach to a key with no session succeeded")
	}
	if err := h.p.AttachTool("r1", tool, noop); err != nil {
		t.Fatal(err)
	}
	if err := h.p.AttachTool("r1", tool, noop); err == nil {
		t.Fatal("a second gateway tool was accepted for one session")
	}
	if err := h.p.AttachTool("r1", LocalTool{Name: "bad name"}, noop); err == nil {
		t.Fatal("an invalid tool name was accepted")
	}
	if err := h.p.AttachTool("r1", LocalTool{Name: "gateway_note2"}, nil); err == nil {
		t.Fatal("a nil handler was accepted")
	}
}
