package server

import (
	"encoding/json"
	"testing"
	"time"
)

// testSocket is a client whose queue the test reads. No writer runs, so nothing leaves the test.
func testSocket() *client {
	return &client{out: make(chan []byte, 64), done: make(chan struct{}), drained: make(chan struct{}, 1), limit: 1 << 20}
}

func drain(c *client) []string {
	var out []string
	for {
		select {
		case b := <-c.out:
			out = append(out, string(b))
		default:
			return out
		}
	}
}

// TestChangedMessageShape: the notification names the kind and nothing else.
func TestChangedMessageShape(t *testing.T) {
	want := `{"jsonrpc":"2.0","method":"_acpcode/productivity/changed","params":{"what":"rules"}}`
	if got := string(changedMessage("rules")); got != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
}

// TestChangedCoalesces: a burst gives the first change at once and one more at the gap, never one per
// change.
func TestChangedCoalesces(t *testing.T) {
	n := newChangeNotifier(80 * time.Millisecond)
	c := testSocket()
	n.subscribe(c)
	for i := 0; i < 50; i++ {
		n.note("routines")
	}
	time.Sleep(200 * time.Millisecond)
	got := drain(c)
	if len(got) < 1 || len(got) > 2 {
		t.Fatalf("a burst of 50 changes gave %d messages, want 1 or 2", len(got))
	}
}

// TestChangedOnlySubscribers: a socket that never read the productivity state is not told.
func TestChangedOnlySubscribers(t *testing.T) {
	n := newChangeNotifier(10 * time.Millisecond)
	in, out := testSocket(), testSocket()
	n.subscribe(in)
	n.note("proposals")
	time.Sleep(60 * time.Millisecond)
	if len(drain(in)) != 1 {
		t.Fatal("subscriber was not told")
	}
	if len(drain(out)) != 0 {
		t.Fatal("non-subscriber was told")
	}
}

// TestChangedDropsClosedSockets: a closed socket is removed and gets nothing.
func TestChangedDropsClosedSockets(t *testing.T) {
	n := newChangeNotifier(10 * time.Millisecond)
	c := testSocket()
	n.subscribe(c)
	close(c.done)
	n.note("rules")
	time.Sleep(60 * time.Millisecond)
	if len(drain(c)) != 0 {
		t.Fatal("closed socket was sent a message")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.subs) != 0 {
		t.Fatalf("closed socket kept: %d subscribers", len(n.subs))
	}
}

// TestChangedHasNoContent: every kind produces a message with only the what key.
func TestChangedHasNoContent(t *testing.T) {
	for _, what := range []string{"items", "proposals", "routines", "rules"} {
		var m struct {
			Params map[string]any `json:"params"`
		}
		if err := json.Unmarshal(changedMessage(what), &m); err != nil {
			t.Fatal(err)
		}
		if len(m.Params) != 1 || m.Params["what"] != what {
			t.Fatalf("%s: params %v", what, m.Params)
		}
	}
}
