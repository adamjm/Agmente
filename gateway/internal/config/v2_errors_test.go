package config

// Errors of a version 2 file name what the person wrote (simplify-build-plan 2.2): a reader who
// never saw the old format must find the key in their own file.

import (
	"regexp"
	"strings"
	"testing"
)

var oldNames = regexp.MustCompile(`runners\b|projects\.roots|envPassthrough|allowedDomains|allowRead|defaultRunner|assistant-shell|(^|[^.a-zA-Z])stateDir|listen\.port|mcpProxyPort|runner\.`)

func TestV2ErrorsNameWhatWasWritten(t *testing.T) {
	base := func(agents, more string) string {
		return `{"version": 2, "projects": "{DIR}/projects", "agents": ` + agents + more + `}`
	}
	adv := func(a string) string { return base(`{"bob": {}}`, `, "advanced": `+a) }
	cases := map[string]struct{ body, want string }{
		"misspelt top key":   {base(`{"bob": {}}`, `, "adress": "x"`), "adress is not a key"},
		"address with https": {base(`{"bob": {}}`, `, "address": "https://x.example.com"`), "address must be host"},
		"misspelt agent":     {base(`{"bbo": {}}`, ``), "it knows bob, claude and assistant"},
		"no model":           {base(`{"assistant": {}}`, ``), "agents.assistant.model is required"},
		"unknown agent key":  {base(`{"bob": {"host": ["a.example.com"]}}`, ``), "agents.bob.host is not"},
		"bare localhost":     {base(`{"bob": {"hosts": ["localhost"]}}`, ``), "agents.bob.hosts[0]"},
		"model not a URL":    {base(`{"assistant": {"model": "ftp://x"}}`, ``), "agents.assistant.model must be an http"},
		"model by IP":        {base(`{"assistant": {"model": "http://10.0.0.2:8000/v1"}}`, ``), "agents.assistant.model must name a host"},
		"unknown limit":      {adv(`{"limits": {"maxAgents": 2}}`), "advanced.limits.maxAgents"},
		"low total":          {adv(`{"limits": {"maxAgentsTotal": 2}}`), "advanced.limits.maxAgentsTotal"},
		"connector origin":   {adv(`{"connector": {"enabled": true}}`), "advanced.connector.publicOrigin"},
		"git key":            {adv(`{"git": {"host": []}}`), "advanced.git.host"},
		"push":               {adv(`{"push": {"keyFile": "k"}}`), "advanced.push.keyFile"},
		"limits not object":  {adv(`{"limits": 4}`), "advanced.limits must be an object"},
		"more projects":      {adv(`{"moreProjects": ["relative"]}`), "advanced.moreProjects[0]"},
		"second root":        {adv(`{"moreProjects": ["/"]}`), "advanced.moreProjects[0]"},
		"same ports":         {adv(`{"ports": {"listen": 8790}}`), "advanced.ports.proxy"},
		"builder":            {adv(`{"builder": {"path": "/tmp/x"}}`), "advanced.builder.path"},
		"time zone": {base(`{"assistant": {"model": "http://localhost:1/v1"}}`, `, "advanced": {"productivity": {"timezone": "Mars"}}`),
			"advanced.productivity.timezone"},
		"workspace missing": {base(`{"assistant": {"model": "http://localhost:1/v1"}}`, `, "advanced": {"productivity": {"workspace": "{DIR}/projects/nope"}}`),
			"advanced.productivity.workspace"},
		"state inside projects": {adv(`{"stateDir": "{DIR}/projects/state"}`), "advanced.stateDir"},
		"missing secrets":       {base(`{"claude": {"secrets": "{DIR}/nope.env"}}`, ``), "agents.claude.secrets"},
		"unused container":      {adv(`{"container": {"colour": 1}}`), "advanced.container.colour"},
		"unused productivity":   {adv(`{"productivity": {}}`), "only when agents lists the assistant"},
		"host on container":     {base(`{"bob": {"isolation": "container", "hosts": ["a.example.com"]}}`, ``), "agents.bob.hosts"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			p := writeV2(t, tc.body)
			_, err := Load(p)
			if err == nil {
				t.Fatal("accepted")
			}
			msg := strings.ReplaceAll(err.Error(), strings.TrimSuffix(p, "/config.json"), "D")
			if !strings.Contains(msg, tc.want) {
				t.Errorf("want %q in: %s", tc.want, msg)
			}
			if old := oldNames.FindString(msg); old != "" {
				t.Errorf("names the old key %q: %s", old, msg)
			}
			lines := strings.Split(msg, "\n")
			seen := map[string]bool{}
			for _, l := range lines {
				if seen[l] {
					t.Errorf("repeated: %s", msg)
				}
				seen[l] = true
			}
		})
	}
}

// An unknown key is refused at every depth of a version 2 file, so a misspelt setting never runs
// with its default in silence.
func TestV2RefusesUnknownKeysAtEveryDepth(t *testing.T) {
	full := func(adv string) string {
		return `{"version": 2, "projects": "{DIR}/projects", "agents": {"bob": {}, "assistant": {"model": "http://localhost:1/v1"}}, "advanced": ` + adv + `}`
	}
	for key, adv := range map[string]string{
		"advanced.zzz":                  `{"zzz": 1}`,
		"advanced.ports.zzz":            `{"ports": {"zzz": 1}}`,
		"advanced.limits.zzz":           `{"limits": {"zzz": 1}}`,
		"advanced.git.zzz":              `{"git": {"zzz": 1}}`,
		"advanced.push.zzz":             `{"push": {"zzz": 1}}`,
		"advanced.builder.zzz":          `{"builder": {"zzz": 1}}`,
		"advanced.connector.zzz":        `{"connector": {"zzz": 1}}`,
		"advanced.connector.limits.zzz": `{"connector": {"limits": {"zzz": 1}}}`,
		"advanced.productivity.zzz":     `{"productivity": {"zzz": 1}}`,
		"advanced.productivity.runner":  `{"productivity": {"runner": "bob"}}`,
		"advanced.agents.zzz":           `{"agents": {"zzz": {}}}`,
		"advanced.agents.bob.zzz":       `{"agents": {"bob": {"zzz": 1}}}`,
		"advanced.container.zzz":        `{"container": {"zzz": 1}}`,
		"advanced.moreProjects":         `{"moreProjects": "x"}`,
		"advanced.testHost":             `{"testHost": "yes"}`,
	} {
		_, err := Load(writeV2(t, full(adv)))
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s: want a refusal naming it, got %v", key, err)
		}
	}
}
