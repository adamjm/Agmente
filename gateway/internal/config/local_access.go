package config

// Localhost access for an agent under the srt runner (D-175).
//
// runner.allowLocalBinding opens every loopback port, so every service on the Mac, to the agent. A
// version 2 config gives an agent only the ports it uses instead (AgentRunner.PortsOnly). Which
// agents is decided here, not in the file, so a person cannot widen it by editing a config.

import "path/filepath"

// PortsOnly says whether the version 2 loader limits the agent with this command to its own ports.
// Bob and Claude Code keep every port until their own probe passes (D-175). omp passed, and an agent
// the gateway does not know gets the narrow setting.
func PortsOnly(command []string) bool {
	if len(command) == 0 {
		return true
	}
	switch filepath.Base(command[0]) {
	case "bob", "claude-agent-acp":
		return false
	}
	return true
}

// ProxyPort is the loopback port of the MCP proxy, or 0 when none is configured: the productivity
// block's proxyPort when that block is present, else mcpProxyPort (D-168).
func (c *Config) ProxyPort() int {
	if c.Productivity != nil {
		return c.Productivity.ProxyPort
	}
	return c.MCPProxyPort
}
