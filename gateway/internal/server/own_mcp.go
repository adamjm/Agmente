package server

// A project may have its own MCP servers in Bob's file <project>/.bob/mcp.json (D-178). Bob starts
// those itself, from the project folder, and the gateway does not read them for any other purpose.
// The app shows the project's ownMcp flag, so the owner knows that some servers are not the gateway's.
// The file is read with the rules of D-063: the folder is a real folder (no link), and the file is
// read with no link followed and a size cap (mcpconf). A missing or unreadable file means no servers.

import (
	"encoding/json"
	"os"
	"path/filepath"

	"acpcode/gateway/internal/mcpconf"
)

// projectHasOwnMCP says whether the project's own mcp.json lists at least one server. The key is
// mcpServers, the standard form Bob reads (F-16; verify against a live Bob file).
func projectHasOwnMCP(projectPath string) bool {
	if projectPath == "" {
		return false
	}
	bob := filepath.Join(projectPath, ".bob")
	fi, err := os.Lstat(bob)
	if err != nil || !fi.IsDir() {
		return false
	}
	data, err := mcpconf.Read(filepath.Join(bob, "mcp.json"))
	if err != nil {
		return false
	}
	var doc struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return false
	}
	return len(doc.MCPServers) > 0
}
