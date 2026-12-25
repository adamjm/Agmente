package push

import (
	"encoding/json"
	"strings"
	"testing"
)

// D-149: run pushes hold a fixed title and fixed text, and no routine name, subject or content.
func TestBuildRunPayloads(t *testing.T) {
	cases := []struct {
		event   Event
		pending int
		body    string
	}{
		{ActionsWaiting, 1, "1 action needs approval"},
		{ActionsWaiting, 3, "3 actions need approval"},
		{RunFailed, 0, "Routine didn't run"},
		{RunMissed, 0, "A routine missed its time"},
	}
	for _, c := range cases {
		out, err := BuildRun(c.event, c.pending)
		if err != nil {
			t.Fatalf("%s: %v", c.event, err)
		}
		if len(out) > MaxBytes {
			t.Errorf("%s is %d bytes, over %d", c.event, len(out), MaxBytes)
		}
		var got struct {
			Aps struct {
				Alert  struct{ Title, Body string } `json:"alert"`
				Thread string                       `json:"thread-id"`
			} `json:"aps"`
			Event string `json:"event"`
		}
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatal(err)
		}
		if got.Aps.Alert.Title != "Assistant" || got.Aps.Alert.Body != c.body || got.Event != string(c.event) {
			t.Errorf("%s = %+v", c.event, got)
		}
		if strings.Contains(string(out), "sessionId") {
			t.Errorf("%s carries a session id", c.event)
		}
	}
}

func TestBuildRunRefusesWhatItMustNot(t *testing.T) {
	if _, err := BuildRun(ActionsWaiting, 0); err == nil {
		t.Error("actions_waiting with no actions was built")
	}
	if _, err := BuildRun(TurnEnded, 1); err == nil {
		t.Error("a session event was built as a run event")
	}
	if _, err := BuildRun(Event("other"), 1); err == nil {
		t.Error("an unknown event was built")
	}
}
