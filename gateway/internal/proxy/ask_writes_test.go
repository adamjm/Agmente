package proxy

import "testing"

// A held-writes session lists a Runs change tool but holds its calls (no Gate here, so it is neither
// listed nor run), still runs reads, and keeps the mark through a new token for the same key.
func TestAskWritesHoldsRunsChangeTools(t *testing.T) {
	h, up, _, servers, _ := runSetup(t, nil, 5)
	mints := []func() string{
		func() string { return h.p.MintAskWrites("s1", servers) },
		func() string { return h.p.Mint("s1", servers) },
	}
	for i, mint := range mints {
		token := mint()
		res, perr := h.rpc(t, token, "tools/call", `{"name":"mail_write_item","arguments":{}}`)
		if perr != nil || res["isError"] != true {
			t.Fatalf("token %d: a change call was not refused without a gate: %v %v", i, res, perr)
		}
		res, perr = h.rpc(t, token, "tools/call", `{"name":"mail_list_items","arguments":{}}`)
		if perr != nil || res["isError"] == true {
			t.Fatalf("token %d: a read was refused: %v %v", i, res, perr)
		}
	}
	if up.callCount() != 2 || !h.p.AsksWrites("s1") {
		t.Fatalf("upstream calls = %d, asks = %v", up.callCount(), h.p.AsksWrites("s1"))
	}
}
