// Package config loads and validates the gateway config file (SPEC 6.3, FR-2, NFR-14).
// Error messages are part of the CLI contract: the wire tests match them.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"acpcode/gateway/internal/jsonv"
)

// Error lists every problem found in a config, so one run reports them all.
type Error struct{ Errors []string }

func (e *Error) Error() string {
	return "Invalid gateway config:\n- " + strings.Join(e.Errors, "\n- ")
}

// Token scopes (what a token may call; the server checks them per request). An entry with no scope
// is "full", so tokens written before scopes existed keep working. Any other value is refused here.
const (
	ScopeFull      = "full"      // every method the phone may call
	ScopeIntent    = "intent"    // the Shortcut's start and continue calls, and their reads (no session/load)
	ScopeConnector = "connector" // the connector's own prompt path only
)

// TokenScopes lists the accepted scope values.
var TokenScopes = []string{ScopeFull, ScopeIntent, ScopeConnector}

type Token struct {
	ID, Identity, SHA256 string
	// Scope is one of TokenScopes. Validate fills in ScopeFull when the entry has none.
	Scope string
}

type Limits struct {
	MaxMessageBytes int64 `json:"maxMessageBytes"`
	// MaxAgentsPerIdentity is accepted but no longer used: since D-025 agents run per project,
	// not per connection. Connections are capped by MaxConnectionsPerIdentity.

	MaxAgentsPerIdentity      int64 `json:"maxAgentsPerIdentity"`
	MaxAgentsTotal            int64 `json:"maxAgentsTotal"`
	MaxConnectionsPerIdentity int64 `json:"maxConnectionsPerIdentity"`
	AuthFailuresPerWindow     int64 `json:"authFailuresPerWindow"`
	AuthWindowSeconds         int64 `json:"authWindowSeconds"`
	LockoutSeconds            int64 `json:"lockoutSeconds"`
	ApprovalTimeoutSeconds    int64 `json:"approvalTimeoutSeconds"`
	IdleSeconds               int64 `json:"idleSeconds"`
	StallSeconds              int64 `json:"stallSeconds"` // a turn with no event for this long is flagged stalled (D-106)
	// EventRetentionDays removes sessions unused for this many days; 0 is off (phase 23, FR-93).
	EventRetentionDays int64 `json:"eventRetentionDays"`
}

// Runner says how a project's agent starts (D-025): "host" (tests and development only),
// "podman" or "apple" (one container per project, D-008), or "srt" (a process under the OS
// sandbox of Anthropic sandbox-runtime, D-122).
type Runner struct {
	Kind   string `json:"kind"`
	Podman string `json:"podman,omitempty"`
	// SRT is the absolute path of the `srt` command for kind "srt" (D-122). It must lie outside
	// every project root and the state folder, which the sandboxed agent can write.
	SRT string `json:"srt,omitempty"`
	// AllowedDomains are the hosts the agent may reach under kind "srt" (srt's allowedDomains
	// grammar: `host`, `*.host`, optional `:port`). Everything else is refused by the proxy.
	AllowedDomains []string `json:"allowedDomains,omitempty"`
	// AllowRead are extra absolute paths the agent may read under kind "srt", inside the
	// regions the gateway denies (the gateway user's home, the project roots, the state folder).
	AllowRead []string `json:"allowRead,omitempty"`
	// WeakerNetworkIsolation turns on srt's enableWeakerNetworkIsolation (macOS trustd access).
	WeakerNetworkIsolation bool `json:"weakerNetworkIsolation,omitempty"`
	// AllowLocalBinding turns on srt's network.allowLocalBinding for the agent only: it may then
	// connect to any port on localhost and bind any local port. Every service on the Mac's
	// loopback becomes reachable by the agent, so it is off by default. Git and push never get it.
	AllowLocalBinding bool `json:"allowLocalBinding,omitempty"`
	// Container is the Apple `container` CLI for kind "apple" (D-079). Absolute when set.
	Container string `json:"container,omitempty"`
	// DNS is the nameserver the Apple runner gives its containers (--dns), an IP address. Empty
	// means the default: on the Mac tested (D-079), that resolver did not answer, so Bob could not
	// reach its service. A set value sends lookups from the containers to that server unencrypted.
	DNS string `json:"dns,omitempty"`
	// ContainerUID and ContainerGID are the user inside the project image (D-051). The podman
	// runner maps the gateway's own user onto it (`--userns=keep-id`), so the container user owns
	// the project home, the snapshot folder and the project folder as the gateway user does. Zero
	// means DefaultContainerID.
	ContainerUID int `json:"containerUid,omitempty"`
	ContainerGID int `json:"containerGid,omitempty"`
}

// DefaultContainerID is the uid and gid of the user in deploy/bob-project.Containerfile.
const DefaultContainerID = 10001

// Push is the APNs delivery block (PLAN 3.11, D-053, D-055). It holds paths and ids only: the key
// itself stays in its file, which must not be readable by group or others. The URL overrides and
// caFile exist for tests; a real deployment leaves them out.
type Push struct {
	KeyFile       string
	KeyID         string
	TeamID        string
	Topic         string
	SandboxURL    string // optional; default https://api.sandbox.push.apple.com
	ProductionURL string // optional; default https://api.push.apple.com
	CAFile        string // test only: a CA that trusts a fake APNs server
}

type Config struct {
	Push       *Push // nil when the push block is absent: delivery is off
	Runner     Runner
	ListenHost string
	ListenPort int
	TrustProxy bool
	Tokens     []Token
	// Address is the host or host:port phones connect to, from a version 2 file's address key. It is
	// empty for a version 1 file, which has none; pair needs it to make a code (simplify 3).
	Address string
	// Runners are the agents this gateway can run, in config order. DefaultRunner is the id a
	// project gets when it names none. A project keeps the runner it was made with (store.Project).
	Runners       []AgentRunner
	DefaultRunner string
	Roots         []string
	StateDir      string
	Limits        Limits
	// SecretsFile is the absolute path of agent.secretsFile, "" when absent (PLAN 4.2). It holds
	// NAME=value lines; the gateway reads it at each agent start and never stores the values.
	SecretsFile string
	// SecretNames are the names in the file that the agent may receive (listed in envPassthrough).
	SecretNames []string
	// SecretsIgnored are names in the file that envPassthrough does not list. They are ignored and
	// logged by name only.
	SecretsIgnored []string
	// FileTokens are the tokens the config file holds (version 1 only). Tokens is the full list: these
	// plus the paired devices of the state folder (devices.json), which Load adds.
	FileTokens []Token
	// ShellDefaultNote is not empty when the file named the shell runner as defaultRunner and the
	// productivity runner was used instead (D-179). The gateway audits it; doctor and the dry run show it.
	ShellDefaultNote string
	// IgnoredKeys are keys of the old file that this build no longer uses. The gateway audits them.
	IgnoredKeys []string
	// Connector is the remote connector block (D-095). Enabled is false unless the block says so.
	Connector Connector
	// GitHosts are the hosts a git remote and a git credential may name (D-105). Default github.com.
	GitHosts []string
	// Productivity is the productivity area block; nil when absent (the area is off).
	Productivity *Productivity
	// MCPProxyPort is the loopback port of the MCP proxy for coding sessions (D-168, PLAN 24.2). 0
	// when absent. The productivity block's proxyPort takes its place when that block is present.
	MCPProxyPort int
	// Builder is the builder block (D-165); nil when absent.
	Builder *Builder
}

// limitKeys in the order of DEFAULT_LIMITS (SPEC NFR-3, NFR-4, NFR-5).
var limitKeys = []string{"maxMessageBytes", "maxAgentsPerIdentity", "maxAgentsTotal", "maxConnectionsPerIdentity", "authFailuresPerWindow", "authWindowSeconds", "lockoutSeconds", "approvalTimeoutSeconds", "idleSeconds", "stallSeconds"}

var defaultLimits = map[string]int64{
	"maxMessageBytes":           16 * 1024 * 1024, // NFR-3
	"maxAgentsPerIdentity":      4,                // NFR-4
	"maxAgentsTotal":            16,               // NFR-4
	"maxConnectionsPerIdentity": 8,                // D-025
	"authFailuresPerWindow":     10,               // NFR-5
	"authWindowSeconds":         60,               // NFR-5
	"lockoutSeconds":            600,              // NFR-5
	"approvalTimeoutSeconds":    43200,            // NFR-10: 12 h, then reject (D-031)
	"idleSeconds":               1800,             // NFR-10: idle close after 30 min (D-032)
	"stallSeconds":              600,              // D-106: a turn with no event for this long is flagged stalled
	"eventRetentionDays":        0,                // FR-93: off by default; 7 to 3650 when on
}

var (
	loopbackIPv4 = regexp.MustCompile(`^127\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$`)
	hex64        = regexp.MustCompile(`^[0-9a-f]{64}$`)
	safeID       = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	envName      = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
)

const safeIDText = `/^[A-Za-z0-9._-]{1,64}$/`

// IsLoopbackAddress is true for IPv4 127/8, IPv6 ::1, an IPv4-mapped 127/8, and "localhost".
func IsLoopbackAddress(address string) bool {
	a := strings.ToLower(strings.TrimSpace(address))
	if a == "localhost" || a == "::1" || a == "[::1]" {
		return true
	}
	a = strings.TrimPrefix(a, "::ffff:")
	return loopbackIPv4.MatchString(a)
}

// Validate checks a parsed version 1 config and returns a normalized copy, or an *Error. A version 2
// file needs its state folder, so it is read by Load.
func Validate(raw *jsonv.Value) (*Config, error) {
	if raw == nil || raw.Kind != jsonv.Object {
		return nil, &Error{[]string{"config must be a JSON object"}}
	}
	version, err := fileVersion(raw)
	if err != nil {
		return nil, &Error{[]string{err.Error()}}
	}
	if version == 2 {
		return nil, &Error{[]string{"this is a version 2 file: it is read with its own path (Load)"}}
	}
	return validate(raw, false, false)
}

// validate checks a version 1 tree, or the tree a version 2 file expands to (v2 = true). The two
// differ only where a version 2 file has no tokens of its own: its devices are read from the state
// folder by Load.
func validate(raw *jsonv.Value, v2, mayMake bool) (*Config, error) {
	var errs []string
	add := func(format string, args ...any) { errs = append(errs, fmt.Sprintf(format, args...)) }

	listen := raw.Get("listen")
	host, hostIsString := listen.Get("host").StringValue()
	if !hostIsString || !IsLoopbackAddress(host) {
		add("listen.host must be a loopback address (127.0.0.1, ::1 or localhost). Put Caddy in front for public access.")
	}
	port, portOK := listen.Get("port").Int()
	if !portOK || port < 0 || port > 65535 {
		add("listen.port must be an integer from 0 to 65535")
	}

	trustProxy := false
	if tp := raw.Get("trustProxy"); tp != nil {
		if tp.Kind != jsonv.Bool {
			add("trustProxy must be true or false")
		} else {
			trustProxy = tp.B
		}
	}

	var tokenValues []*jsonv.Value
	if t := raw.Get("tokens"); t != nil && t.Kind == jsonv.Array {
		tokenValues = t.Arr
	}
	if !v2 && len(tokenValues) == 0 {
		add("tokens must hold at least one entry")
	}
	seen := map[string]bool{}
	tokens := make([]Token, 0, len(tokenValues))
	for i, t := range tokenValues {
		if t.Kind != jsonv.Object && t.Kind != jsonv.Array {
			add("tokens[%d] must be an object", i)
			continue
		}
		id, _ := t.Get("id").StringValue()
		identity, _ := t.Get("identity").StringValue()
		sha, _ := t.Get("sha256").StringValue()
		if !safeID.MatchString(id) {
			add("tokens[%d].id must match %s", i, safeIDText)
		}
		if !safeID.MatchString(identity) {
			add("tokens[%d].identity must match %s", i, safeIDText)
		}
		if !hex64.MatchString(sha) {
			add("tokens[%d].sha256 must be 64 lowercase hex characters (store the hash, never the token)", i)
		}
		if t.Get("token") != nil || t.Get("secret") != nil {
			add("tokens[%d] must not contain a raw token (NFR-14)", i)
		}
		scope := ScopeFull
		if sv := t.Get("scope"); !sv.IsNull() {
			s, ok := sv.StringValue()
			if !ok || !slices.Contains(TokenScopes, s) {
				add("tokens[%d].scope must be \"full\", \"intent\" or \"connector\"", i)
			} else {
				scope = s
			}
		}
		if seen[id] {
			add("tokens[%d].id \"%s\" is a duplicate", i, id)
		}
		seen[id] = true
		tokens = append(tokens, Token{ID: id, Identity: identity, SHA256: sha, Scope: scope})
	}

	agents := parseAgents(raw, add)
	if v2 {
		// A version 2 agent that the gateway does not run with local ports gets the narrow setting
		// (D-175). The version 1 form keeps what runner.allowLocalBinding says.
		for i := range agents.specs {
			agents.specs[i].PortsOnly = PortsOnly(agents.specs[i].Command)
		}
	}
	secretsFile, secretNames, secretsIgnored := agents.secretsFile, agents.secretNames, agents.secretsIgnored

	var roots []string
	r := raw.Get("projects").Get("roots")
	if r == nil || r.Kind != jsonv.Array || len(r.Arr) == 0 {
		add("projects.roots must hold at least one absolute path")
	} else {
		for i, item := range r.Arr {
			s, ok := item.StringValue()
			if !ok || !filepath.IsAbs(s) {
				add("projects.roots[%d] must be an absolute path", i)
			}
			if ok && s == "/" {
				add("projects.roots[%d] must not be \"/\"", i)
			}
			if ok && filepath.IsAbs(s) {
				if msg := rootAboveHome(s); msg != "" {
					add("projects.roots[%d] %s", i, msg)
				}
			}
			roots = append(roots, s)
		}
	}

	stateDir, stateOK := raw.Get("stateDir").StringValue()
	if !stateOK || !filepath.IsAbs(stateDir) || filepath.Clean(stateDir) == "/" {
		add("stateDir must be an absolute path other than \"/\" (the gateway keeps its database and project homes there)")
	}

	pushCfg := validatePush(raw.Get("push"), add)

	sharedRV := raw.Get("runner")
	sharedAllowHost := sharedRV.Get("allowHost")
	allowHost := sharedAllowHost != nil && sharedAllowHost.Kind == jsonv.Bool && sharedAllowHost.B
	var plain []*agentSpec // the runners without a runner block of their own: they use the shared one
	for i := range agents.specs {
		if agents.specs[i].runnerRaw == nil {
			plain = append(plain, &agents.specs[i])
		}
	}
	runner := validateRunnerKind(sharedRV, "runner", plain, roots, stateDir, allowHost, agents, add)
	for i := range agents.specs {
		if agents.specs[i].runnerRaw == nil {
			agents.specs[i].Runner = runner
		}
	}
	agents.validateOwnBlocks(sharedRV, roots, stateDir, allowHost, add)

	limits := map[string]int64{}
	for k, v := range defaultLimits {
		limits[k] = v
	}
	rawLimits := raw.Get("limits")
	limitValue := func(key string) (*jsonv.Value, bool) {
		if rawLimits == nil || rawLimits.Kind != jsonv.Object {
			return nil, false
		}
		v, ok := rawLimits.Obj[key]
		return v, ok
	}
	limitsValid := true
	for _, key := range limitKeys {
		v, ok := limitValue(key)
		if !ok {
			continue
		}
		n, isInt := v.Int()
		if !isInt || n < 1 {
			add("limits.%s must be a positive integer", key)
			limitsValid = false
			continue
		}
		limits[key] = n
	}
	// eventRetentionDays is the one limit where 0 is a value (off), so it is read apart (FR-93).
	if v, ok := limitValue("eventRetentionDays"); ok {
		n, isInt := v.Int()
		if !isInt || (n != 0 && (n < 7 || n > 3650)) {
			add("limits.eventRetentionDays must be 0 (off) or from 7 to 3650")
		} else {
			limits["eventRetentionDays"] = n
		}
	}
	if rawLimits != nil && rawLimits.Kind == jsonv.Object {
		for _, key := range rawLimits.Keys {
			if _, known := defaultLimits[key]; !known {
				add("limits.%s is not a known limit", key)
			}
		}
	}
	if limitsValid && limits["maxAgentsPerIdentity"] > limits["maxAgentsTotal"] {
		add("limits.maxAgentsPerIdentity must not exceed limits.maxAgentsTotal")
	}

	// The files block (signed file URLs) is removed (simplify-build-plan 2.5). An old file may still
	// hold it: it is ignored, and the gateway audits that once at start.
	var ignored []string
	if !raw.Get("files").IsNull() {
		ignored = append(ignored, "files")
	}

	connectorCfg, connectorErrs := validateConnector(raw.Get("connector"))
	errs = append(errs, connectorErrs...)

	gitHosts := validateGit(raw.Get("git"), add)

	prodCfg, prodErrs := validateProductivity(raw.Get("productivity"), productivityCheck{
		runner:        runner,
		runners:       agents.runners(),
		roots:         roots,
		stateDir:      stateDir,
		listenPort:    port,
		connectorPort: connectorCfg.Port,
		mayMake:       mayMake,
	})
	errs = append(errs, prodErrs...)
	// The shell runner is reached through the productivity shell switch, never as the default agent
	// of a project (simplify 5, D-179). An older file may name it, and that gateway ran: an upgrade
	// must not stop it, so the productivity runner is used instead and the gateway says so. A version 2
	// file cannot name it (the id is reserved there).
	shellDefaultNote := ""
	if prodCfg != nil && agents.defaultRunner != "" && agents.defaultRunner == prodCfg.ShellRunner {
		shellDefaultNote = fmt.Sprintf("defaultRunner %q is the shell runner, which is only reached through the shell switch: %q is used instead", prodCfg.ShellRunner, prodCfg.Runner)
		agents.defaultRunner = prodCfg.Runner
	}

	mcpProxyPort := 0
	if mp := raw.Get("mcpProxyPort"); !mp.IsNull() {
		n, ok := mp.Int()
		if !ok || n < 1 || n > 65535 || n == port {
			errs = append(errs, "mcpProxyPort must be a port from 1 to 65535, other than listen.port")
		} else {
			mcpProxyPort = int(n)
		}
	}
	workspace := ""
	if prodCfg != nil {
		workspace = prodCfg.Workspace
	}
	builderCfg, builderErrs := validateBuilder(raw.Get("builder"), roots, workspace)
	errs = append(errs, builderErrs...)

	if len(errs) > 0 {
		return nil, &Error{errs}
	}
	return &Config{
		MCPProxyPort:     mcpProxyPort,
		Push:             pushCfg,
		Runner:           runner,
		ListenHost:       host,
		ListenPort:       int(port),
		TrustProxy:       trustProxy,
		Tokens:           tokens,
		FileTokens:       tokens,
		IgnoredKeys:      ignored,
		ShellDefaultNote: shellDefaultNote,
		Runners:          agents.runners(),
		DefaultRunner:    agents.defaultRunner,
		SecretsFile:      secretsFile,
		SecretNames:      secretNames,
		SecretsIgnored:   secretsIgnored,
		Connector:        connectorCfg,
		GitHosts:         gitHosts,
		Productivity:     prodCfg,
		Builder:          builderCfg,
		Roots:            roots,
		StateDir:         filepath.Clean(stateDir),
		Limits: Limits{
			MaxMessageBytes:           limits["maxMessageBytes"],
			MaxAgentsPerIdentity:      limits["maxAgentsPerIdentity"],
			MaxAgentsTotal:            limits["maxAgentsTotal"],
			MaxConnectionsPerIdentity: limits["maxConnectionsPerIdentity"],
			AuthFailuresPerWindow:     limits["authFailuresPerWindow"],
			AuthWindowSeconds:         limits["authWindowSeconds"],
			ApprovalTimeoutSeconds:    min(limits["approvalTimeoutSeconds"], math.MaxInt32),
			IdleSeconds:               min(limits["idleSeconds"], math.MaxInt32),
			StallSeconds:              min(limits["stallSeconds"], math.MaxInt32),
			LockoutSeconds:            min(limits["lockoutSeconds"], math.MaxInt32),
			EventRetentionDays:        limits["eventRetentionDays"],
		},
	}, nil
}

// rootAboveHome is the message when a project root is the home folder or a folder above it, or ""
// when the root is fine. The rule: no project root at or above $HOME (the owner's home folder holds
// files no project should reach). A root inside the home folder is allowed.
func rootAboveHome(root string) string {
	const rule = "is the home folder or a folder above it. Rule: no project root at or above $HOME; use a folder inside your home folder, such as ~/acpcode/projects"
	home, err := HomeFolder()
	if err != nil {
		return "cannot be checked against the home folder: " + err.Error()
	}
	if AtOrAboveHome(root, home) {
		return rule
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil && AtOrAboveHome(resolved, home) {
		return rule
	}
	return ""
}

// HomeFolder is the owner's home folder ($HOME) as an absolute, symlink-resolved path.
func HomeFolder() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(home)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved, nil
	}
	return abs, nil
}

// AtOrAboveHome is true when path is the home folder or a folder above it. home is an absolute,
// clean path. A path that is inside home is not at or above it.
func AtOrAboveHome(path, home string) bool {
	p := strings.TrimSuffix(filepath.Clean(path), "/")
	h := strings.TrimSuffix(filepath.Clean(home), "/")
	return p == "" || p == h || strings.HasPrefix(h, p+"/")
}

var (
	apnsKeyID = regexp.MustCompile(`^[A-Z0-9]{10}$`)
	apnsTopic = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,199}$`)
)

var pushKeys = map[string]bool{"keyFile": true, "keyId": true, "teamId": true, "topic": true, "sandboxURL": true, "productionURL": true, "caFile": true}

// validatePush checks the push block. A null or missing block means delivery is off (nil).
func validatePush(v *jsonv.Value, add func(string, ...any)) *Push {
	if v.IsNull() {
		return nil
	}
	if v.Kind != jsonv.Object {
		add("push must be an object (or left out to turn delivery off)")
		return nil
	}
	for _, k := range v.Keys {
		if !pushKeys[k] {
			add("push.%s is not a known key", k)
		}
	}
	str := func(key string) string {
		s, _ := v.Get(key).StringValue()
		return s
	}
	p := &Push{KeyFile: str("keyFile"), KeyID: str("keyId"), TeamID: str("teamId"), Topic: str("topic")}
	ok := true
	if !filepath.IsAbs(p.KeyFile) {
		add("push.keyFile must be an absolute path to the APNs .p8 key (the key itself never goes in the config)")
		ok = false
	}
	if !apnsKeyID.MatchString(p.KeyID) {
		add("push.keyId must be the 10-character APNs key id")
		ok = false
	}
	if !apnsKeyID.MatchString(p.TeamID) {
		add("push.teamId must be the 10-character Apple team id")
		ok = false
	}
	if !apnsTopic.MatchString(p.Topic) {
		add("push.topic must be the app's bundle id")
		ok = false
	}
	for _, item := range []struct {
		key string
		dst *string
	}{{"sandboxURL", &p.SandboxURL}, {"productionURL", &p.ProductionURL}} {
		if v.Get(item.key).IsNull() {
			continue
		}
		if !validHTTPSBase(str(item.key)) {
			add("push.%s must be an https URL with a host and no path, query or user", item.key)
			ok = false
			continue
		}
		*item.dst = str(item.key)
	}
	if !v.Get("caFile").IsNull() {
		p.CAFile = str("caFile")
		if !filepath.IsAbs(p.CAFile) {
			add("push.caFile must be an absolute path (test only)")
			ok = false
		}
	}
	if !ok {
		return nil
	}
	return p
}

// Connector is the remote connector block (D-095, contract C6). The public listener is separate
// from the phone's: it binds 127.0.0.1:Port and Caddy forwards to it without a client certificate.
type Connector struct {
	Enabled               bool
	Port                  int
	PublicOrigin          string   // https origin the client reaches through Caddy, no path
	AllowedOrigins        []string // Origin values a browser may send; a request with no Origin is always allowed
	PairingTimeoutSeconds int64
	Limits                ConnectorLimits
}

// ConnectorLimits are the connector's per-grant and per-gateway limits (C6).
type ConnectorLimits struct {
	MaxConcurrentTurns    int64
	PromptsPerHour        int64
	MaxPromptBytes        int64
	MaxResultChars        int64
	SendPromptWaitSeconds int64
}

// DefaultConnectorPort is the connector listener's port when the block does not name one.
const DefaultConnectorPort = 8789

var connectorKeys = map[string]bool{"enabled": true, "port": true, "publicOrigin": true, "allowedOrigins": true, "pairingTimeoutSeconds": true, "limits": true}

// connectorLimitRanges are the accepted values of each connector limit (C6). The defaults are set in
// validateConnector.
var connectorLimitRanges = []struct {
	key      string
	min, max int64
}{
	{"maxConcurrentTurns", 1, 16},
	{"promptsPerHour", 1, 1000},
	{"maxPromptBytes", 1, 65536},
	{"maxResultChars", 1000, 200000},
	{"sendPromptWaitSeconds", 1, 600},
}

const maxConnectorOrigins = 20

// validateConnector checks the connector block. A missing or null block is the default: off.
func validateConnector(v *jsonv.Value) (Connector, []string) {
	c := Connector{Port: DefaultConnectorPort, PairingTimeoutSeconds: 300}
	c.Limits = ConnectorLimits{MaxConcurrentTurns: 1, PromptsPerHour: 20, MaxPromptBytes: 8192, MaxResultChars: 20000, SendPromptWaitSeconds: 200}
	if v.IsNull() {
		return c, nil
	}
	if v.Kind != jsonv.Object {
		return c, []string{"connector must be an object (or left out to turn the connector off)"}
	}
	var errs []string
	for _, k := range v.Keys {
		if !connectorKeys[k] {
			errs = append(errs, fmt.Sprintf("connector.%s is not a known key", k))
		}
	}

	if e := v.Get("enabled"); !e.IsNull() {
		if e.Kind != jsonv.Bool {
			errs = append(errs, "connector.enabled must be true or false")
		} else {
			c.Enabled = e.B
		}
	}
	if p := v.Get("port"); !p.IsNull() {
		n, ok := p.Int()
		if !ok || n < 1 || n > 65535 {
			errs = append(errs, "connector.port must be an integer from 1 to 65535")
		} else {
			c.Port = int(n)
		}
	}
	if o := v.Get("publicOrigin"); !o.IsNull() {
		s, ok := o.StringValue()
		if !ok || !validHTTPSOrigin(s) {
			errs = append(errs, "connector.publicOrigin must be an https origin: https, a host, an optional port, and no path, query or fragment (for example https://name.example or https://name.example:8443)")
		} else {
			c.PublicOrigin = s
		}
	}
	if c.Enabled && c.PublicOrigin == "" {
		errs = append(errs, "connector.publicOrigin must be set when connector.enabled is true (the https address Claude reaches, D-095)")
	}
	if ao := v.Get("allowedOrigins"); !ao.IsNull() {
		if ao.Kind != jsonv.Array || len(ao.Arr) > maxConnectorOrigins {
			errs = append(errs, fmt.Sprintf("connector.allowedOrigins must be an array of at most %d https origins", maxConnectorOrigins))
		} else {
			for i, item := range ao.Arr {
				s, ok := item.StringValue()
				if !ok || !validHTTPSOrigin(s) {
					errs = append(errs, fmt.Sprintf("connector.allowedOrigins[%d] must be an https origin with a host and no path", i))
					continue
				}
				c.AllowedOrigins = append(c.AllowedOrigins, s)
			}
		}
	}
	if t := v.Get("pairingTimeoutSeconds"); !t.IsNull() {
		n, ok := t.Int()
		if !ok || n < 1 || n > 3600 {
			errs = append(errs, "connector.pairingTimeoutSeconds must be an integer from 1 to 3600")
		} else {
			c.PairingTimeoutSeconds = n
		}
	}

	lim := v.Get("limits")
	if !lim.IsNull() && lim.Kind != jsonv.Object {
		errs = append(errs, "connector.limits must be an object")
		lim = nil
	}
	if lim != nil {
		known := map[string]bool{}
		for _, r := range connectorLimitRanges {
			known[r.key] = true
		}
		for _, k := range lim.Keys {
			if !known[k] {
				errs = append(errs, fmt.Sprintf("connector.limits.%s is not a known limit", k))
			}
		}
	}
	values := map[string]*int64{
		"maxConcurrentTurns":    &c.Limits.MaxConcurrentTurns,
		"promptsPerHour":        &c.Limits.PromptsPerHour,
		"maxPromptBytes":        &c.Limits.MaxPromptBytes,
		"maxResultChars":        &c.Limits.MaxResultChars,
		"sendPromptWaitSeconds": &c.Limits.SendPromptWaitSeconds,
	}
	for _, r := range connectorLimitRanges {
		if lim == nil {
			break
		}
		v := lim.Get(r.key)
		if v.IsNull() {
			continue
		}
		n, ok := v.Int()
		if !ok || n < r.min || n > r.max {
			errs = append(errs, fmt.Sprintf("connector.limits.%s must be an integer from %d to %d", r.key, r.min, r.max))
			continue
		}
		*values[r.key] = n
	}
	return c, errs
}

func validHTTPSBase(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return u.Path == "" || u.Path == "/"
}

// validHTTPSOrigin accepts an https origin: a scheme, a host, an optional port from 1 to 65535, and
// nothing else. A path is refused, a trailing slash included, because the resource identifier is the
// origin plus /mcp and "https://name.example/" would make "https://name.example//mcp" (D-101).
func validHTTPSOrigin(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Path != "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Hostname() == "" {
		return false
	}
	if strings.HasSuffix(u.Host, ":") { // an empty port
		return false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 || strings.Trim(p, "0123456789") != "" {
			return false
		}
	}
	return true
}

// Load reads, parses and validates a config file of either version, then adds the paired devices of
// its state folder to Tokens (devices.go). A damaged devices file stops the load (K1).
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, &Error{[]string{fmt.Sprintf("cannot read %s: %s", path, errnoName(err))}}
	}
	raw, err := jsonv.Parse(data)
	if err != nil {
		return nil, &Error{[]string{fmt.Sprintf("%s is not valid JSON: %v", path, err)}}
	}
	if raw == nil || raw.Kind != jsonv.Object {
		return nil, &Error{[]string{"config must be a JSON object"}}
	}
	version, err := fileVersion(raw)
	if err != nil {
		return nil, &Error{[]string{err.Error()}}
	}
	var cfg *Config
	if version == 2 {
		cfg, err = loadV2(raw, path, programsFromState, false)
		if err == nil {
			cfg.Address, _ = raw.Get("address").StringValue()
		}
	} else {
		cfg, err = validate(raw, false, false)
	}
	if err != nil {
		return nil, err
	}
	if err := checkDevicesWritable(cfg); err != nil {
		return nil, &Error{[]string{err.Error()}}
	}
	tokens, err := TokensWithDevices(cfg.StateDir, cfg.FileTokens)
	if err != nil {
		return nil, &Error{[]string{err.Error()}}
	}
	cfg.Tokens = tokens
	return cfg, nil
}

func errnoName(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "ENOENT"
	case errors.Is(err, fs.ErrPermission):
		return "EACCES"
	default:
		var pe *fs.PathError
		if errors.As(err, &pe) {
			return pe.Err.Error()
		}
		return err.Error()
	}
}
