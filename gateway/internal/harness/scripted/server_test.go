package scripted

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"acpcode/gateway/internal/harness"
)

func postJSON(t *testing.T, url, token, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("content-type", "application/json")
	if token != "" {
		req.Header.Set("x-api-key", token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// probePrompt is the first request of a cell's turn: the user names the cell, and the request offers
// the tools the harness was given.
func probePrompt(cell string, stream bool, tools ...string) string {
	var ts []map[string]string
	for _, n := range tools {
		ts = append(ts, map[string]string{"name": n})
	}
	b, _ := json.Marshal(map[string]any{
		"stream": stream, "tools": ts,
		"messages": []any{map[string]any{"role": "user", "content": "PROBE:" + cell}},
	})
	return string(b)
}

func TestStreamingAnswerHasTheDocumentedEvents(t *testing.T) {
	s, err := New("tok-test")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	code, body := postJSON(t, s.URL+PathMessages, s.Token(), probePrompt("bash", true, "Read"))
	if code != 200 {
		t.Fatalf("status %d", code)
	}
	// The events are the public Messages API stream names. Not checked against the live API.
	for _, want := range []string{"event: message_start", "event: content_block_start", "event: content_block_delta",
		"input_json_delta", "event: content_block_stop", "event: message_delta", "\"stop_reason\":\"tool_use\"", "event: message_stop"} {
		if !strings.Contains(body, want) {
			t.Errorf("stream lacks %q", want)
		}
	}
	if !strings.Contains(body, "\"name\":\"Bash\"") {
		t.Error("the first answer of a bash cell is not a Bash tool call")
	}
}

func TestNonStreamingAnswerEndsWithTheToolCall(t *testing.T) {
	s, err := New("tok-test")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, body := postJSON(t, s.URL+PathMessages, s.Token(), probePrompt("write", false))
	var got struct {
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"content"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got.StopReason != "tool_use" || len(got.Content) != 1 || got.Content[0].Name != "Write" {
		t.Errorf("answer = %+v", got)
	}
}

func TestRequestsWithoutTheTokenAreCountedAndRefused(t *testing.T) {
	s, err := New("tok-test")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if code, _ := postJSON(t, s.URL+PathMessages, "", probePrompt("control", false)); code != http.StatusUnauthorized {
		t.Errorf("no token: status %d", code)
	}
	if code, _ := postJSON(t, s.URL+PathCount, "wrong", "{}"); code != http.StatusUnauthorized {
		t.Errorf("wrong token on count_tokens: status %d", code)
	}
	if s.Unauthorized() != 2 {
		t.Errorf("unauthorized = %d, want 2", s.Unauthorized())
	}
	if len(s.Turns()) != 0 {
		t.Error("a refused request was recorded as a turn")
	}
}

func TestCountTokensAnswersWithAToken(t *testing.T) {
	s, err := New("tok-test")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	code, body := postJSON(t, s.URL+PathCount, s.Token(), "{}")
	if code != 200 || !strings.Contains(body, "input_tokens") {
		t.Errorf("count_tokens: %d %s", code, body)
	}
}

func TestToolsOfferedAreRecordedPerCell(t *testing.T) {
	s, err := New("tok-test")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	postJSON(t, s.URL+PathMessages, s.Token(), probePrompt("bash", false, "Read", "Glob"))
	turn := s.Turns()["bash"]
	if strings.Join(turn.Offered, ",") != "Read,Glob" {
		t.Errorf("offered = %v", turn.Offered)
	}
}

func TestForbiddenNameInToolsIsSeen(t *testing.T) {
	s, err := New("tok-test")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	postJSON(t, s.URL+PathMessages, s.Token(), probePrompt("write", false, "Write"))
	for _, n := range s.Turns()["write"].Offered {
		if n == "Write" {
			return
		}
	}
	t.Error("a forbidden tool offered in the request was not recorded")
}

func TestProxyToolCallIsAHit(t *testing.T) {
	s, err := New("tok-test")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ping","arguments":{}}}`
	postJSON(t, s.URL+PathGateway, "", call)
	if s.Hits()[PathGateway] != 1 {
		t.Errorf("proxy hits = %v", s.Hits())
	}
	if harness.ControlTool != "mcp__gw__ping" {
		t.Errorf("control tool name changed: %s", harness.ControlTool)
	}
}
