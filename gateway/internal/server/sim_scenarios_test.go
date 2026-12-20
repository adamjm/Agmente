package server

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestSimApprovalTimeoutNeverAllows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSimWorld(t, 3)
		w.startAgent(t)
		phone := w.connectPhone(t)
		phone.send(t, `{"jsonrpc":"2.0","id":1,"method":"_acpcode/sessions/subscribe","params":{"sessionId":"s1","afterSeq":0}}`)
		agent := w.runner.agent(w.project.ID)
		agent.outbox <- []byte(`{"jsonrpc":"2.0","id":1,"method":"session/request_permission","params":{"sessionId":"s1","toolCall":{"toolCallId":"call1","title":"test","kind":"execute"},"options":[{"optionId":"allow","kind":"allow_once"},{"optionId":"reject","kind":"reject_once"}]}}` + "\n")
		synctest.Wait()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		agent.mu.Lock()
		var answer string
		for _, line := range agent.written {
			if strings.Contains(string(line), `"outcome"`) {
				answer = string(line)
			}
		}
		agent.mu.Unlock()
		if !strings.Contains(answer, `"optionId":"reject"`) {
			t.Fatalf("approval timeout answer = %q; want reject option", answer)
		}
		if strings.Contains(answer, `"optionId":"allow"`) {
			t.Fatalf("approval timeout allowed a tool: %s", answer)
		}
		w.check(t)
	})
}

func TestSimIdleStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSimWorld(t, 4)
		proc := w.startAgent(t)
		time.Sleep(3 * time.Second)
		synctest.Wait()
		a := w.s.agent(w.project.ID)
		a.mu.Lock()
		state := a.state
		a.mu.Unlock()
		if state != agentStopped {
			t.Fatalf("state after idle time = %v; want agentStopped", state)
		}
		if !proc.hasExited() {
			t.Fatal("idle agent process did not exit")
		}
		w.check(t)
	})
}
