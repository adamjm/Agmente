package config

// Per-runner kind (D-167, FR-102). A runners.<id> entry may hold a "runner" object with its own
// kind and settings. The shared "runner" block is the default. The same checks run for every block:
// the shared one for the runners that have none, and each runner's own, merged with the shared block
// when the kind is the same (so absent keys come from it) and read alone when the kind differs.

import (
	"net"
	"path/filepath"
	"slices"

	"acpcode/gateway/internal/jsonv"
)

// runnerKeys are the keys a runner block may hold for each kind, besides "kind". allowHost is read
// from the shared block only.
var runnerKeys = map[string][]string{
	"host":   {},
	"podman": {"podman", "containerUid", "containerGid"},
	"apple":  {"container", "dns", "containerUid", "containerGid"},
	"srt":    {"srt", "allowedDomains", "allowRead", "weakerNetworkIsolation", "allowLocalBinding"},
}

// RunnerOf is the block a runner runs under: its own when it has one, else the shared block.
func (c *Config) RunnerOf(id string) Runner {
	if a, ok := c.Agent(id); ok && a.Runner.Kind != "" {
		return a.Runner
	}
	return c.Runner
}

// SandboxRunner is the srt block the sandbox of a stdio MCP server uses (D-147): the workspace's
// runner when it is srt, else the shared block when it is srt, else the first runner that is srt.
// With no srt block at all it is the shared block, as before.
func (c *Config) SandboxRunner() Runner {
	if c.Productivity != nil {
		if r := c.RunnerOf(c.Productivity.Runner); r.Kind == "srt" {
			return r
		}
	}
	if c.Runner.Kind == "srt" {
		return c.Runner
	}
	for _, a := range c.Runners {
		if a.Runner.Kind == "srt" {
			return a.Runner
		}
	}
	return c.Runner
}

// validateRunnerKind checks one runner block and returns it. prefix names the block in messages
// ("runner" for the shared block, "runners.<id>.runner" for a runner's own). specs are the runners
// that use the block: a podman or apple block needs an image for each (D-116), and an srt block
// needs domains for each (D-126). allowHost is whether runner.allowHost is true, which the host
// kind needs. roots and stateDir are the agent-writable regions.
func validateRunnerKind(rv *jsonv.Value, prefix string, specs []*agentSpec, roots []string, stateDir string, allowHost bool, agents agentParse, add func(string, ...any)) Runner {
	kind, _ := rv.Get("kind").StringValue()
	switch kind {
	case "host":
		if !allowHost {
			add("%s.kind \"host\" runs agents without a container; it needs runner.allowHost: true and is for tests and development only (D-008)", prefix)
		}
		return Runner{Kind: "host"}
	case "srt":
		return validateSRT(rv, prefix, roots, stateDir, specs, add)
	case "podman", "apple":
		for _, sp := range specs {
			image, ok := sp.imageRaw.StringValue()
			if !ok || image == "" || len(image) > 0 && image[0] == '-' {
				add("%s must name the project image, for example \"acpcode-bob:2.0.9\"", agents.imageLabel(sp.ID))
			}
			sp.Image = image
		}
		runner := Runner{Kind: kind}
		if kind == "apple" {
			runner.Container = "container"
			if p := rv.Get("container"); !p.IsNull() {
				s, ok := p.StringValue()
				if !ok || !filepath.IsAbs(s) {
					add("%s.container must be an absolute path to the Apple container binary", prefix)
				}
				runner.Container = s
			}
			if d := rv.Get("dns"); !d.IsNull() {
				s, ok := d.StringValue()
				if !ok || net.ParseIP(s) == nil {
					add("%s.dns must be an IP address of a nameserver, for example \"1.1.1.1\"", prefix)
				} else {
					runner.DNS = s
				}
			}
		} else {
			runner.Podman = "podman"
			if p := rv.Get("podman"); !p.IsNull() {
				s, ok := p.StringValue()
				if !ok || !filepath.IsAbs(s) {
					add("%s.podman must be an absolute path to the podman binary", prefix)
				}
				runner.Podman = s
			}
		}
		for _, id := range []struct {
			key string
			dst *int
		}{{"containerUid", &runner.ContainerUID}, {"containerGid", &runner.ContainerGID}} {
			v := rv.Get(id.key)
			if v.IsNull() {
				continue
			}
			n, ok := v.Int()
			if !ok || n < 1 || n > 65535 {
				add("%s.%s must be an integer from 1 to 65535 (the user inside the image; 0 would be root)", prefix, id.key)
				continue
			}
			*id.dst = int(n)
		}
		return runner
	}
	add("%s.kind must be \"podman\", \"apple\", \"srt\" or \"host\"", prefix)
	return Runner{}
}

// validateOwnBlocks checks the runner block of each runners entry that has one (D-167). The shared
// block is shared: its kind and keys are the defaults for a block of the same kind.
func (a agentParse) validateOwnBlocks(shared *jsonv.Value, roots []string, stateDir string, allowHost bool, add func(string, ...any)) {
	sharedKind, _ := shared.Get("kind").StringValue()
	for i := range a.specs {
		sp := &a.specs[i]
		own := sp.runnerRaw
		if own == nil {
			continue
		}
		prefix := "runners." + sp.ID + ".runner"
		kind := sharedKind
		if kv := own.Get("kind"); !kv.IsNull() {
			s, ok := kv.StringValue()
			if !ok {
				add("%s.kind must be \"podman\", \"apple\", \"srt\" or \"host\"", prefix)
				continue
			}
			kind = s
		}
		keys, known := runnerKeys[kind]
		if !known {
			add("%s.kind must be \"podman\", \"apple\", \"srt\" or \"host\"", prefix)
			continue
		}
		ok := true
		for _, k := range own.Keys {
			switch {
			case k == "kind":
			case k == "allowHost":
				add("%s.allowHost is set once, in the shared runner block", prefix)
				ok = false
			case (k == "allowedDomains" && sp.hasDomains) || (k == "allowRead" && sp.hasRead):
				add("%s.%s and runners.%s.%s: set it in one place", prefix, k, sp.ID, k)
				ok = false
			case !slices.Contains(keys, k):
				add("%s.%s is not a known key for runner.kind \"%s\"", prefix, k, kind)
				ok = false
			}
		}
		if !ok {
			continue
		}
		// The block to check: the shared block's keys when the kind is the same, then the runner's.
		merged := jsonv.Obj()
		if kind == sharedKind && shared != nil && shared.Kind == jsonv.Object {
			for _, k := range shared.Keys {
				if k != "kind" && k != "allowHost" {
					merged.Set(k, shared.Obj[k])
				}
			}
		}
		for _, k := range own.Keys {
			if k != "kind" {
				merged.Set(k, own.Obj[k])
			}
		}
		merged.Set("kind", jsonv.Str(kind))
		sp.Runner = validateRunnerKind(merged, prefix, []*agentSpec{sp}, roots, stateDir, allowHost, a, add)
	}
}
