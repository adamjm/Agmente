package config

// The agents the version 2 file knows (simplify-build-plan 2.2). For each one the gateway knows the
// program it runs, the arguments, the variables it may receive and the hosts it reaches, so a short
// entry such as `"bob": {}` is enough. The values are the ones the example configs of version 1 used
// (config.mac-srt.example.json before it was removed); conversion checks that they still match.

import (
	"errors"
	"net/url"
	"strings"
)

// knownAgent is one agent the gateway knows by id.
type knownAgent struct {
	program string   // the key in programs.json (prodsetup's program names)
	args    []string // the arguments after the program
	env     []string // the variables the agent may receive, from the gateway's environment
	hosts   []string // hosts the agent always reaches; claude's host comes from its secrets file
	name    string   // shown in the app
}

// knownAgents are the ids a version 2 file may use without a command.
var knownAgents = map[string]knownAgent{
	"bob": {
		program: "bob",
		args:    []string{"acp", "--accept-license", "--log-level", "warn"},
		env:     []string{"PATH", "LANG", "BOB_API_KEY"},
		hosts:   []string{"api.us-east.bob.ibm.com", "bob.ibm.com", "iam.cloud.ibm.com"},
		name:    "Bob",
	},
	"claude": {
		program: "claude-agent-acp",
		env: []string{"PATH", "HOME", "ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_MODEL",
			"CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS", "CLAUDE_CODE_EXECUTABLE"},
		name: "Claude Code",
	},
	"assistant": {
		program: "omp",
		args:    []string{"acp"},
		env:     []string{"PATH", "HOME", "LANG"},
		name:    "Assistant",
	},
}

// assistantShellID is the second omp runner the assistant makes (no shell in the first one).
const assistantShellID = "assistant-shell"

// claudeDefaultHost is the host Claude Code reaches when its secrets file names no base URL.
const claudeDefaultHost = "api.anthropic.com"

// hostFromURL turns a model or base URL into a host entry for allowedDomains. A loopback address
// becomes localhost:PORT, the only form srt matches for a local port (D-175). A port is kept only
// when the URL names one. The address is returned as text; it is not shown to anyone.
func hostFromURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("must be an http or https address, for example http://localhost:8000/v1")
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if IsLoopbackAddress(host) {
		if port == "" {
			port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
		}
		return "localhost:" + port, nil
	}
	if port != "" {
		return host + ":" + port, nil
	}
	return host, nil
}

// checkHostEntry checks one hosts entry the person wrote. A host name, or localhost:PORT. A bare
// localhost would open every port on the Mac, so it is refused (D-175), as are IP addresses, which
// srt reads as addresses rather than names (parseSRTDomains).
func checkHostEntry(s string) error {
	host, port, hasPort := strings.Cut(s, ":")
	if host == "localhost" {
		if !hasPort {
			return errors.New("a bare localhost is not allowed: write localhost:PORT with the port the service listens on")
		}
		if port == "" || strings.Trim(port, "0123456789") != "" {
			return errors.New("localhost needs a numeric port, for example localhost:8000")
		}
		return nil
	}
	if !srtDomainPattern.MatchString(s) || allDigitsTLD(host) {
		return errors.New("must be a lowercase host name, for example model.example.com, or localhost:PORT")
	}
	return nil
}
