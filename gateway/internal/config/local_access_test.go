package config

import "testing"

// The rule per agent is fixed in code (D-175): omp and an unknown agent get their own ports only;
// Bob and Claude Code keep every port until their probe passes.
func TestPortsOnlyByCommand(t *testing.T) {
	cases := []struct {
		command []string
		want    bool
	}{
		{[]string{"omp", "acp"}, true},
		{[]string{"/Users/x/bin/omp", "acp"}, true},
		{[]string{"bob", "acp", "--accept-license"}, false},
		{[]string{"/opt/homebrew/bin/bob", "acp"}, false},
		{[]string{"claude-agent-acp"}, false},
		{[]string{"some-new-agent", "--serve"}, true},
		{nil, true},
	}
	for _, c := range cases {
		if got := PortsOnly(c.command); got != c.want {
			t.Errorf("PortsOnly(%q) = %v, want %v", c.command, got, c.want)
		}
	}
}

// The proxy port is the productivity block's when present, else mcpProxyPort (D-168).
func TestProxyPortFollowsProductivityBlock(t *testing.T) {
	if got := (&Config{MCPProxyPort: 8790}).ProxyPort(); got != 8790 {
		t.Fatalf("mcpProxyPort: %d", got)
	}
	if got := (&Config{MCPProxyPort: 8790, Productivity: &Productivity{ProxyPort: 8791}}).ProxyPort(); got != 8791 {
		t.Fatalf("productivity block: %d", got)
	}
}
