package toolrules

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
)

// The proxy MCP server is named "gw". omp adds "mcp__gw_" to each name the
// proxy lists, after rewriting it (mcp/tool-names.ts in omp 18.2.3 and 19.8.11):
// lower case, every run of characters outside [a-z0-9] becomes one "_", "_" is
// trimmed from both ends, a leading "gw_" is dropped, and a full name over 64
// bytes is cut and hashed. A listed name must pass through all of that
// unchanged, or omp's name would differ from ours and two tools could merge.
const (
	proxyServer    = "gw"
	proxyPrefix    = "mcp__" + proxyServer + "_"
	maxProxyName   = 64
	maxListedName  = maxProxyName - len(proxyPrefix)
	proxyHashChars = 16 // 64 bits of SHA-256, enough for a list of at most 32 servers
)

var (
	// hashTail matches the suffix that an altered name ends with. A clean name
	// never ends with it, so the two forms cannot collide.
	hashTail    = regexp.MustCompile(`_[0-9a-f]{16}$`)
	cleanServer = regexp.MustCompile(`^[a-z0-9]+$`) // no "_", so the split is unambiguous
	cleanTool   = regexp.MustCompile(`^[a-z0-9]+(_[a-z0-9]+)*$`)
	otherRun    = regexp.MustCompile(`[^a-z0-9]+`)
)

// ListedName is the bare name the proxy puts in tools/list for a tool. It is
// "<server>_<tool>" when omp would leave that unchanged, the split is
// unambiguous and it is at most 56 bytes. Otherwise it is a shortened,
// rewritten form plus a hash of the exact inputs, so different inputs do not
// share a name and the same inputs always give the same name.
func ListedName(serverName, toolName string) string {
	base := serverName + "_" + toolName
	if serverName != proxyServer && cleanServer.MatchString(serverName) && cleanTool.MatchString(toolName) &&
		len(base) <= maxListedName && !hashTail.MatchString(base) {
		return base
	}
	// Length-prefixed so that no two pairs of inputs encode the same bytes.
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%s%d:%s", len(serverName), serverName, len(toolName), toolName)))
	suffix := hex.EncodeToString(sum[:])[:proxyHashChars]

	// ASCII-only lowering: any other byte is replaced by the pattern below.
	b := []byte(base)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	prefix := strings.Trim(otherRun.ReplaceAllString(string(b), "_"), "_")
	for prefix == proxyServer || strings.HasPrefix(prefix, proxyServer+"_") {
		prefix = strings.TrimPrefix(strings.TrimPrefix(prefix, proxyServer), "_")
	}
	if room := maxListedName - 1 - proxyHashChars; len(prefix) > room {
		prefix = strings.TrimRight(prefix[:room], "_")
	}
	if prefix == "" {
		return suffix
	}
	return prefix + "_" + suffix
}

// ProxyName is the name the agent sees, and the one an omp overlay must use:
// "mcp__gw_" followed by ListedName. It is at most 64 bytes.
func ProxyName(serverName, toolName string) string {
	return proxyPrefix + ListedName(serverName, toolName)
}
