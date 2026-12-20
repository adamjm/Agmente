package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"acpcode/gateway/internal/store"
)

type simAction int

const (
	simSubscribe simAction = iota
	simAgentUpdate
	simAdvance
	simReconnect
	simMalformed
)

type simTraceStep struct {
	Step         int      `json:"step"`
	Action       int      `json:"action"`
	PhoneID      int      `json:"phoneId"`
	Head         int64    `json:"head"`
	LastSeen     int64    `json:"lastSeen"`
	AfterSeq     int64    `json:"afterSeq"`
	Frames       []string `json:"frames"`
	AgentWritten int      `json:"agentWritten"`
	AgentEmitted int      `json:"agentEmitted"`
}

type simFinalEvent struct {
	Seq     int64  `json:"seq"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

type simRunResult struct {
	Seed        uint64          `json:"seed"`
	Steps       []simTraceStep  `json:"steps"`
	FinalEvents []simFinalEvent `json:"finalEvents"`
}

func (w *simWorld) ensureAgentRunning(t *testing.T) {
	t.Helper()
	a := w.s.agent(w.project.ID)
	a.mu.Lock()
	state := a.state
	a.mu.Unlock()
	if state != agentRunning {
		w.startAgent(t)
	}
}

func simPhoneLastSeq(p *simPhone) int64 {
	var last int64
	for _, frame := range p.conn.sentFrames() {
		seq, _, ok := simEventSeq(frame.data)
		if ok && seq > last {
			last = seq
		}
	}
	return last
}

func runSimScriptTrace(t *testing.T, seed uint64, steps int) simRunResult {
	var result simRunResult
	synctest.Test(t, func(t *testing.T) {
		w := newSimWorld(t, seed)
		w.startAgent(t)
		phone := w.connectPhone(t)
		rng := w.s.rand.(*simRandom)
		result.Seed = seed
		result.Steps = make([]simTraceStep, 0, steps)
		var afterSeq int64
		for i := range steps {
			action := simAction(rng.next() % 5)
			switch action {
			case simSubscribe:
				afterSeq = simPhoneLastSeq(phone)
				phone.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"_acpcode/sessions/subscribe","params":{"sessionId":"s1","afterSeq":%d}}`, i+1, afterSeq))
			case simAgentUpdate:
				w.ensureAgentRunning(t)
				agent := w.runner.agent(w.project.ID)
				line := fmt.Sprintf(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"chunk-%d"}}}}`+"\n", i)
				agent.outbox <- []byte(line)
				synctest.Wait()
			case simAdvance:
				time.Sleep(500 * time.Millisecond)
				synctest.Wait()
			case simReconnect:
				afterSeq = simPhoneLastSeq(phone)
				phone.disconnect(t)
				phone = w.connectPhone(t)
				phone.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"_acpcode/sessions/subscribe","params":{"sessionId":"s1","afterSeq":%d}}`, i+1, afterSeq))
			case simMalformed:
				phone.send(t, "{not json")
				select {
				case <-phone.conn.closed:
					phone.disconnect(t)
					phone = w.connectPhone(t)
				default:
				}
			}
			w.check(t)
			head, err := w.db.HeadSeq(t.Context(), "s1")
			if err != nil {
				t.Fatal(err)
			}
			agent := w.runner.agent(w.project.ID)
			var written, emitted int
			if agent != nil {
				agent.mu.Lock()
				written = len(agent.written)
				emitted = len(agent.emitted)
				agent.mu.Unlock()
			}
			frames := phone.conn.sentFrames()
			frameData := make([]string, len(frames))
			for j, f := range frames {
				frameData[j] = string(f.data)
			}
			result.Steps = append(result.Steps, simTraceStep{
				Step:         i,
				Action:       int(action),
				PhoneID:      phone.id,
				Head:         head,
				LastSeen:     simPhoneLastSeq(phone),
				AfterSeq:     afterSeq,
				Frames:       frameData,
				AgentWritten: written,
				AgentEmitted: emitted,
			})
		}
		var finalEvents []simFinalEvent
		if err := w.db.EventsAfter(t.Context(), "s1", 0, 0, func(e store.Event) error {
			finalEvents = append(finalEvents, simFinalEvent{Seq: e.Seq, Kind: e.Kind, Message: e.Message})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		result.FinalEvents = finalEvents
	})
	return result
}

func runSimScript(t *testing.T, seed uint64, steps int) string {
	result := runSimScriptTrace(t, seed, steps)
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestSimSeeds(t *testing.T) {
	for _, seed := range []uint64{1, 2, 3, 4} {
		t.Run(fmt.Sprintf("seed-%d", seed), func(t *testing.T) {
			_ = runSimScript(t, seed, 12)
		})
	}
}

func TestSimDeterminism(t *testing.T) {
	for _, seed := range []uint64{1, 2, 3} {
		first := runSimScript(t, seed, 12)
		second := runSimScript(t, seed, 12)
		if first != second {
			t.Errorf("seed %d trace differs: %s != %s", seed, first, second)
		}
	}
}
func FuzzSim(f *testing.F) {
	f.Add(uint64(1), 8)
	f.Add(uint64(2), 12)
	f.Fuzz(func(t *testing.T, seed uint64, steps int) {
		if steps < 1 || steps > 16 {
			t.Skip()
		}
		_ = runSimScript(t, seed, steps)
	})
}
