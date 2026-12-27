package server

import (
	"strings"
	"testing"

	"acpcode/gateway/internal/audit"
)

// A phone's mcpServers is removed before routing, and only its size is audited (D-178). No name,
// address, header, command or value of an entry reaches the audit line.
func TestIgnorePhoneMCPRemovesTheListAndCountsIt(t *testing.T) {
	s, buf := testServer(t)
	params := parseJSON(t, `{"cwd":"/x","mcpServers":[`+
		`{"name":"docs","type":"http","url":"https://secret.example.test/mcp","headers":[{"name":"Authorization","value":"Bearer TOKENVALUE"}]},`+
		`{"name":"localtool","command":"CMDSECRET","args":["ARGSECRET"],"env":[]}]}`)
	if rerr := s.ignorePhoneMCP(audit.Who{}, "session/load", params); rerr != nil {
		t.Fatalf("refused: %+v", rerr)
	}
	if !params.Get("mcpServers").IsNull() {
		t.Fatalf("the phone's list was kept: %s", params.Marshal())
	}
	if got := buf.String(); !strings.Contains(got, `"mcp_phone_ignored"`) || !strings.Contains(got, "count=2") {
		t.Fatalf("no count line: %s", got)
	}
	for _, secret := range []string{"secret.example", "TOKENVALUE", "CMDSECRET", "ARGSECRET", "localtool", "docs"} {
		if strings.Contains(buf.String(), secret) {
			t.Fatalf("the audit line holds %q: %s", secret, buf.String())
		}
	}
}

// A list that is not an array is a broken request, and it is refused before any agent sees it.
func TestIgnorePhoneMCPRefusesANonListValue(t *testing.T) {
	s, _ := testServer(t)
	params := parseJSON(t, `{"cwd":"/x","mcpServers":"docs"}`)
	if rerr := s.ignorePhoneMCP(audit.Who{}, "session/new", params); rerr == nil || rerr.Code != rpcInvalidParams {
		t.Fatalf("a string list: %+v", rerr)
	}
}

// removeParam keeps the order of the other keys, and does nothing for a missing key.
func TestRemoveParamKeepsTheOtherKeys(t *testing.T) {
	p := parseJSON(t, `{"a":1,"mcpServers":[],"b":2}`)
	removeParam(p, "mcpServers")
	removeParam(p, "absent")
	if got := string(p.Marshal()); got != `{"a":1,"b":2}` {
		t.Fatalf("after removal: %s", got)
	}
}
