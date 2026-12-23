// Package overlay writes the omp --config overlay that the workspace runner passes to the agent.
// The overlay sets the approval mode, denies the built-in tools the workspace does not use and
// allows the proxy tools. It cannot refuse a tool it does not name, so it must be used with the
// flags from Args. The file is written by the gateway; the sandbox must keep the agent from
// writing it (this package cannot enforce that).
package overlay

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// FileName is the overlay's name inside the directory given to Write.
const FileName = "omp-overlay.yml"

// maxProxyName is the longest proxy tool name the model may see (the mcp__gw_ form, at most 64).
const maxProxyName = 64

// builtins lists every omp built-in tool name in the installed sources of 19.8.11 and 18.2.3
// (tools/builtin-names.ts, the hidden tools, the staged-action and report commands, the vibe tools,
// the eval helpers), and a few older names. Each is denied by name, except bash and write in the
// shell runner. A name that is not listed is NOT refused by the overlay: a tool that declares the
// "read" tier runs without a prompt under always-ask. Only the Args flags keep such tools out.
var builtins = []string{
	"read", "bash", "edit", "ast_grep", "ast_edit", "ask", "debug", "eval", "github", "gitlab",
	"glob", "grep", "find", "lsp", "checkpoint", "rewind", "context_notes", "new_context",
	"security_scan", "task", "hub", "wait", "todo", "web_search", "write", "memory_edit", "retain",
	"recall", "reflect", "learn", "manage_skill",
	"yield", "goal", "think", "video_read",
	"resolve", "reject", "propose", "report_issue",
	"generate_image", "tts", "vibe_spawn", "vibe_send", "vibe_wait", "vibe_kill", "vibe_list",
	"browser", "computer", "act", "web_search_exa",
	"delete", "move", "ls", "fetch", "search", "todo_write",
}

// switchedOff holds the settings that take built-ins out of the offered set and stop a project
// config from turning them on. bash.patterns is emptied because a project "allow" rule there
// overrides the "prompt" policy for bash. mcp.* stops a project adding its own MCP server.
const switchedOff = `mcp:
  acpServers: []
  enableProjectConfig: false
eval:
  py: false
  js: false
lsp:
  enabled: false
debug:
  enabled: false
todo:
  enabled: false
glob:
  enabled: false
grep:
  enabled: false
find:
  enabled: false
github:
  enabled: false
gitlab:
  enabled: false
astGrep:
  enabled: false
astEdit:
  enabled: false
web_search:
  enabled: false
security:
  enabled: false
ask:
  enabled: false
checkpoint:
  enabled: false
autolearn:
  enabled: false
memory:
  backend: off
task:
  maxRecursionDepth: 0
goal:
  enabled: false
generate_image:
  enabled: false
speechgen:
  enabled: false
fetch:
  enabled: false
browser:
  enabled: false
computer:
  enabled: false
dev:
  autoqa: false
`

// Args returns the omp command-line flags the runner must pass with the overlay at path.
// --no-tools is what closes the tool set: without it, omp also loads tools and extensions from the
// project folder, and those run without a prompt. MCP tools from session/new are still offered.
func Args(shell bool, path string) []string {
	args := []string{"--no-tools"}
	if shell {
		args = append(args, "--tools", "bash,write")
	}
	return append(args, "--config", path)
}

// proxyName is the only form a proxy tool name may take.
var proxyName = regexp.MustCompile(`^mcp__gw_[a-z0-9_]+$`)

// Builtins returns the built-in names the overlay names, in order. The caller must not change it.
func Builtins() []string {
	out := make([]string, len(builtins))
	copy(out, builtins)
	return out
}

// Content returns the overlay YAML. shell selects the runner that has the shell on: bash and write
// then ask (prompt), and every other built-in is denied. Without it, every built-in is denied. Each
// proxy tool is allowed. Proxy names must be the mcp__gw_ form, at most 64 characters, and unique.
func Content(shell bool, proxyTools []string) ([]byte, error) {
	seen := map[string]bool{}
	names := make([]string, 0, len(proxyTools))
	for _, n := range proxyTools {
		if len(n) > maxProxyName || !proxyName.MatchString(n) {
			return nil, fmt.Errorf("proxy tool name %q is not in the mcp__gw_ form", n)
		}
		if seen[n] {
			return nil, fmt.Errorf("proxy tool %q is listed twice", n)
		}
		seen[n] = true
		names = append(names, n)
	}
	// Sorted, so the same set always gives the same file.
	sort.Strings(names)

	var b strings.Builder
	b.WriteString("# Written by the gateway at agent start. The agent cannot write this file.\n")
	b.WriteString("tools:\n")
	b.WriteString("  approvalMode: always-ask\n")
	b.WriteString("  commands: false\n")
	b.WriteString("  xdev: false\n")
	b.WriteString("  approval:\n")
	for _, n := range names {
		fmt.Fprintf(&b, "    %s: allow\n", n)
	}
	for _, n := range builtins {
		v := "deny"
		if shell && (n == "bash" || n == "write") {
			v = "prompt"
		}
		fmt.Fprintf(&b, "    %s: %s\n", n, v)
	}
	b.WriteString("bash:\n")
	fmt.Fprintf(&b, "  enabled: %t\n", shell)
	b.WriteString("  patterns: []\n")
	b.WriteString(switchedOff)
	return []byte(b.String()), nil
}

// Write replaces dir/omp-overlay.yml with content, atomically: a temp file in dir is created with
// O_EXCL and mode 0600, fsynced and renamed over the target. A symlink, a folder or any other
// non-regular file at the target is refused, and nothing is written through it. Returns the path.
func Write(dir string, content []byte) (string, error) {
	path := filepath.Join(dir, FileName)
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("overlay path is a symbolic link")
		}
		if !info.Mode().IsRegular() {
			return "", errors.New("overlay path is not a regular file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return "", err
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".%s.%s.tmp", FileName, hex.EncodeToString(suffix)))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	done := false
	defer func() {
		if !done {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		return "", err
	}
	if _, err := f.Write(content); err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	done = true
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return path, nil
}
