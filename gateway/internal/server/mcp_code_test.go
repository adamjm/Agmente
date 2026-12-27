package server

import (
	"testing"

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
)

// Only a runner that can reach the gateway's loopback gets the proxy; a container keeps the entries.
// Each runner reads its own block (D-167): a runner with its own srt block is not judged by the shared one.
func TestRunnerReachesLoopback(t *testing.T) {
	cases := []struct {
		name   string
		shared config.Runner
		own    map[string]config.Runner // runner id -> its own block
		id     string
		want   bool
	}{
		{"host", config.Runner{Kind: "host"}, nil, "default", true},
		{"srt without local binding", config.Runner{Kind: "srt"}, nil, "default", false},
		{"srt with local binding", config.Runner{Kind: "srt", AllowLocalBinding: true}, nil, "default", true},
		{"podman keeps the entries", config.Runner{Kind: "podman"}, nil, "default", false},
		{"apple keeps the entries", config.Runner{Kind: "apple"}, nil, "default", false},
		{"own srt block with local binding, shared without", config.Runner{Kind: "srt"}, map[string]config.Runner{"claude": {Kind: "srt", AllowLocalBinding: true}}, "claude", true},
		{"own srt block without local binding, shared with", config.Runner{Kind: "srt", AllowLocalBinding: true}, map[string]config.Runner{"claude": {Kind: "srt"}}, "claude", false},
		{"own podman block, shared host", config.Runner{Kind: "host"}, map[string]config.Runner{"box": {Kind: "podman"}}, "box", false},
		{"srt, ports only", config.Runner{Kind: "srt"}, map[string]config.Runner{"omp": {Kind: "srt"}}, "omp", true},
		{"podman, ports only", config.Runner{Kind: "podman"}, map[string]config.Runner{"omp": {Kind: "podman"}}, "omp", false},
	}
	for _, c := range cases {
		cfg := &config.Config{Runner: c.shared}
		for id, r := range c.own {
			cfg.Runners = append(cfg.Runners, config.AgentRunner{ID: id, Runner: r, PortsOnly: id == "omp"})
		}
		s := &Server{cfg: cfg}
		if got := s.runnerReachesLoopback(c.id); got != c.want {
			t.Fatalf("%s: runnerReachesLoopback = %v, want %v", c.name, got, c.want)
		}
	}
}

// A phone list that names an entry "gw" is recognised by name only.
func TestHasNamedEntry(t *testing.T) {
	list, err := jsonv.Parse([]byte(`[{"name":"gw","type":"http","url":"http://127.0.0.1:9/mcp","headers":[]}]`))
	if err != nil {
		t.Fatal(err)
	}
	if !hasNamedEntry(list, proxyServerName) {
		t.Fatal("an entry named gw was not found")
	}
	other, _ := jsonv.Parse([]byte(`[{"name":"docs","type":"http","url":"http://127.0.0.1:9/mcp","headers":[]}]`))
	if hasNamedEntry(other, proxyServerName) {
		t.Fatal("a differently named entry was found")
	}
	if hasNamedEntry(nil, proxyServerName) {
		t.Fatal("a missing list has an entry")
	}
}
