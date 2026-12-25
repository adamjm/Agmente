package upstream

// The one exception to the state folder rule (D-165). A tool of an imported agent runs from its own
// read-only folder, <stateDir>/agent-tools/<sha256>, and nothing else in the state folder is
// readable to it. Every other stdio server keeps the rule as it was.

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"

	"acpcode/gateway/internal/agentfiles"
	"acpcode/gateway/internal/mcpclient"
	"acpcode/gateway/internal/mcpservers"
)

var toolHashRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// errToolChanged is the fixed refusal when a stored tool no longer matches its name. It never says
// which file changed.
var errToolChanged = mcpclient.ErrToolChanged

// agentToolDir checks that dir is exactly <stateDir>/agent-tools/<64 hex digits>.
func agentToolDir(dir, stateDir string) (string, error) {
	if stateDir == "" || !filepath.IsAbs(stateDir) || !filepath.IsAbs(dir) {
		return "", errors.New("the agent tool folder is not valid")
	}
	dir = filepath.Clean(dir)
	parent := filepath.Join(stateDir, "agent-tools")
	if filepath.Dir(dir) != parent || !toolHashRE.MatchString(filepath.Base(dir)) {
		return "", errors.New("the agent tool folder is not valid")
	}
	return dir, nil
}

// deniedRoots is resolvedRoots for a plan. For an agent tool, the state folder is replaced by its
// children, all but the tool's own folder, so only that folder stays readable to the tool.
func deniedRoots(entry mcpservers.Entry, opts Options) ([]string, error) {
	if entry.ToolDir == "" {
		return resolvedRoots(opts.DenyRoots, opts.StateDir), nil
	}
	tool, err := agentToolDir(entry.ToolDir, opts.StateDir)
	if err != nil {
		return nil, err
	}
	roots := append([]string{}, opts.DenyRoots...)
	kids, err := os.ReadDir(opts.StateDir)
	if err != nil {
		return nil, errors.New("the state folder cannot be read")
	}
	for _, k := range kids {
		p := filepath.Join(opts.StateDir, k.Name())
		if k.Name() != "agent-tools" {
			roots = append(roots, p)
			continue
		}
		tools, err := os.ReadDir(p)
		if err != nil {
			return nil, errors.New("the state folder cannot be read")
		}
		for _, t := range tools {
			if tp := filepath.Join(p, t.Name()); tp != tool {
				roots = append(roots, tp)
			}
		}
	}
	return resolvedRoots(roots, ""), nil
}

// verifyTool hashes the stored tool again and compares it with its name. It runs before each start.
func (p *plan) verifyTool() error {
	if p.toolDir == "" {
		return nil
	}
	if err := agentfiles.VerifyTree(p.toolDir, filepath.Base(p.toolDir)); err != nil {
		return errToolChanged
	}
	return nil
}

// HomeName is the folder name, under mcp-home, of a server's own HOME. A server that is not an agent
// tool keeps its entry id. An agent tool's home is keyed by its entry id and its code hash, so new
// code always starts in a new, empty HOME (builder import removes the old one).
func HomeName(id, toolDir string) string {
	if toolDir == "" {
		return id
	}
	return id + "-" + filepath.Base(toolDir)
}
