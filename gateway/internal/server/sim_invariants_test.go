package server

import (
	"strings"
	"testing"

	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/store"
)

func simEventSeq(data []byte) (int64, []byte, bool) {
	v, err := jsonv.Parse(data)
	if err != nil {
		return 0, nil, false
	}
	method, _ := v.Get("method").StringValue()
	if method != "_acpcode/event" {
		return 0, nil, false
	}
	params := v.Get("params")
	seq, ok := params.Get("seq").Int()
	if !ok || seq <= 0 {
		return 0, nil, false
	}
	return seq, params.Get("message").Marshal(), true
}

func (w *simWorld) check(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	head, err := w.db.HeadSeq(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	var count, last int64
	if err := w.db.EventsAfter(ctx, "s1", 0, head, func(e store.Event) error {
		count++
		if e.Seq != last+1 {
			t.Errorf("session s1 sequence gap: got %d after %d", e.Seq, last)
		}
		last = e.Seq
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if count != head {
		t.Errorf("session s1 event count = %d; head seq = %d", count, head)
	}
	for _, phone := range w.phones {
		for _, frame := range phone.conn.sentFrames() {
			seq, message, ok := simEventSeq(frame.data)
			if !ok {
				continue
			}
			if seq > head {
				t.Errorf("phone received seq %d beyond store head %d", seq, head)
				continue
			}
			found := false
			if err := w.db.EventsAfter(ctx, "s1", seq-1, seq, func(e store.Event) error {
				if e.Seq == seq && string(e.Message) == string(message) {
					found = true
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if !found {
				t.Errorf("phone event seq %d is missing from the store", seq)
			}
		}
	}
	audit := w.audit.String()
	if strings.Contains(audit, "hello") || strings.Contains(audit, "sim-token-sentinel") {
		t.Errorf("audit contains prompt text or a token: %s", audit)
	}
}
