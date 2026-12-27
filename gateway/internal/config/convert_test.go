package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/ompmodel"
)

const convSecret = "unit-test-value-convert"

// convSetup makes the folders and files the old examples name, with the placeholders of the
// examples swapped for paths under a temp folder. It returns the old file's text and the folder.
func convSetup(t *testing.T, fixture string) (old []byte, dir string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	for _, d := range []string{"projects/workspace", "state"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	secrets := filepath.Join(dir, "claude.env")
	body := "ANTHROPIC_BASE_URL=https://model-gateway.example.com\nANTHROPIC_AUTH_TOKEN=" + convSecret + "\nANTHROPIC_MODEL=m\n"
	if err := os.WriteFile(secrets, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	src := strings.NewReplacer(
		"/Users/you/acpcode/claude.env", secrets,
		"/Users/you/acpcode/projects", filepath.Join(dir, "projects"),
		"/Users/you/acpcode/state", filepath.Join(dir, "state"),
		"/srv/acpcode/projects", filepath.Join(dir, "projects"),
		"/var/lib/acpcode/state", filepath.Join(dir, "state"),
	).Replace(string(data))
	return []byte(src), dir
}

// convOptions are the values setup would ask for, for the examples.
func convOptions(dir string) ConvertOptions {
	return ConvertOptions{
		ConfigPath: filepath.Join(dir, "config.json"),
		Created:    "2026-12-27T00:00:00Z",
		Address:    "gateway.example.com:8443",
		ModelURL:   "https://model-gateway.example.com/v1",
		ProgramPaths: map[string]string{"bob": "/opt/homebrew/bin/bob", "omp": "/opt/homebrew/bin/omp", "claude-agent-acp": "/opt/homebrew/bin/claude-agent-acp", "srt": "/opt/homebrew/bin/srt",
			"podman": "/usr/bin/podman", "container": "/opt/homebrew/bin/container"},
	}
}

// writeNew saves the converted texts the way setup will: the config, programs and devices.
func writeNew(t *testing.T, dir string, c Conversion) string {
	t.Helper()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, c.Config, 0o600); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, ProgramsFile), c.Programs, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "devices.json"), c.Devices, 0o600); err != nil {
		t.Fatal(err)
	}
	return cfgPath
}

func sortedCopy(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

// TestConvertFixturesKeepWhatTheGatewayRuns converts each old example and loads both files. Every
// field that decides what an agent may do must match. The differences that are allowed are the ones
// the conversion notes: an agent that now reaches its own ports rather than every port, a disabled
// connector's settings, and a limit nothing uses.
func TestConvertFixturesKeepWhatTheGatewayRuns(t *testing.T) {
	cases := map[string]struct{ notes []string }{
		"old-mac-srt.json":   {[]string{"assistant reaches only its own ports", "files block", "connector is off", "maxAgentsPerIdentity"}},
		"old-example.json":   {[]string{"files block", "bare name"}},
		"old-mac-apple.json": {[]string{"connector is off"}},
	}
	for fixture, tc := range cases {
		t.Run(fixture, func(t *testing.T) {
			old, dir := convSetup(t, fixture)
			oldPath := filepath.Join(dir, "old.json")
			if err := os.WriteFile(oldPath, old, 0o600); err != nil {
				t.Fatal(err)
			}
			oldCfg, err := Load(oldPath)
			if err != nil {
				t.Fatalf("the old fixture does not load: %v", err)
			}
			opt := convOptions(dir)
			opt.Address = ""
			if oldCfg.TrustProxy {
				opt.Address = "gateway.example.com:8443"
			}
			conv, err := Convert(old, opt)
			if err != nil {
				t.Fatalf("convert: %v", err)
			}
			t.Logf("%s\n%s\n%v", conv.Config, conv.Programs, conv.Notes)
			newCfg, err := Load(writeNew(t, dir, conv))
			if err != nil {
				t.Fatalf("the converted file does not load: %v\n%s", err, conv.Config)
			}
			compareConfigs(t, oldCfg, newCfg)
			for _, want := range tc.notes {
				if fixture == "old-example.json" && want == "bare name" {
					continue // a container finds a bare name in its image
				}
				if !slices.ContainsFunc(conv.Notes, func(n string) bool { return strings.Contains(n, want) }) {
					t.Errorf("no note mentions %q: %v", want, conv.Notes)
				}
			}
		})
	}
}

// compareConfigs checks what the gateway would run. Runners are matched by id; the assistant's shell
// runner is the gateway's own and has no old counterpart of its own.
func compareConfigs(t *testing.T, old, got *Config) {
	t.Helper()
	if resolvedPrefix(old.StateDir) != resolvedPrefix(got.StateDir) || !slices.Equal(old.Roots, got.Roots) {
		t.Errorf("folders: old %v %q, new %v %q", old.Roots, old.StateDir, got.Roots, got.StateDir)
	}
	if old.ListenPort != got.ListenPort || old.TrustProxy != got.TrustProxy {
		t.Errorf("listen %d/%v vs %d/%v", old.ListenPort, old.TrustProxy, got.ListenPort, got.TrustProxy)
	}
	// With no proxy port in the old file, version 2 gives its fixed one (noted).
	if old.ProxyPort() != got.ProxyPort() && !(old.ProxyPort() == 0 && got.ProxyPort() == defaultV2Proxy) {
		t.Errorf("proxy port %d vs %d", old.ProxyPort(), got.ProxyPort())
	}
	// maxAgentsPerIdentity is not used (D-025).
	o, g := old.Limits, got.Limits
	o.MaxAgentsPerIdentity, g.MaxAgentsPerIdentity = 0, 0
	if o != g {
		t.Errorf("limits differ: %+v vs %+v", old.Limits, got.Limits)
	}
	if old.Connector.Enabled || got.Connector.Enabled {
		if !equalConnector(old.Connector, got.Connector) {
			t.Errorf("connector differs: %+v vs %+v", old.Connector, got.Connector)
		}
	}
	if !slices.Equal(old.GitHosts, got.GitHosts) {
		t.Errorf("git hosts %v vs %v", old.GitHosts, got.GitHosts)
	}
	if got.DefaultRunner != old.DefaultRunner {
		t.Errorf("default runner %q vs %q", old.DefaultRunner, got.DefaultRunner)
	}
	if (old.Push == nil) != (got.Push == nil) {
		t.Errorf("push block present in one and not the other")
	}
	tokens := func(c *Config) []string {
		var out []string
		for _, tk := range c.Tokens {
			out = append(out, tk.ID+"/"+tk.Identity+"/"+tk.SHA256+"/"+tk.Scope)
		}
		return out
	}
	if !slices.Equal(tokens(old), tokens(got)) {
		t.Errorf("tokens (devices) differ: %v vs %v", tokens(old), tokens(got))
	}
	if (old.Productivity == nil) != (got.Productivity == nil) {
		t.Fatalf("productivity on in one file only")
	}
	if p, q := old.Productivity, got.Productivity; p != nil {
		if p.Workspace != q.Workspace || p.Timezone != q.Timezone || p.Runner != q.Runner || p.ShellRunner != q.ShellRunner ||
			p.WorkingStart != q.WorkingStart || p.WorkingEnd != q.WorkingEnd || p.EarlyBefore != q.EarlyBefore ||
			p.RefreshSeconds != q.RefreshSeconds || p.ProposalRetentionDays != q.ProposalRetentionDays {
			t.Errorf("productivity differs: %+v vs %+v", p, q)
		}
	}
	for _, o := range old.Runners {
		if o.ID == assistantShellID {
			continue
		}
		n, ok := got.Agent(o.ID)
		if !ok {
			t.Errorf("runner %s is missing from the new file", o.ID)
			continue
		}
		if o.Runner.Kind != n.Runner.Kind {
			t.Errorf("%s: kind %s vs %s", o.ID, o.Runner.Kind, n.Runner.Kind)
		}
		if filepath.Base(o.Command[0]) != filepath.Base(n.Command[0]) || !slices.Equal(o.Command[1:], n.Command[1:]) {
			t.Errorf("%s: command %v vs %v", o.ID, o.Command, n.Command)
		}
		// HOME is always set by the gateway; LANG may be added by a known agent (noted).
		envs := func(in []string) []string {
			return slices.DeleteFunc(sortedCopy(in), func(v string) bool {
				return v == "HOME" || (v == "LANG" && !slices.Contains(o.EnvPassthrough, "LANG"))
			})
		}
		if !slices.Equal(envs(o.EnvPassthrough), envs(n.EnvPassthrough)) {
			t.Errorf("%s: variables %v vs %v", o.ID, o.EnvPassthrough, n.EnvPassthrough)
		}
		if o.SecretsFile != n.SecretsFile {
			t.Errorf("%s: secrets %q vs %q", o.ID, o.SecretsFile, n.SecretsFile)
		}
		if o.Runner.Kind == "srt" {
			// Where the old file opened every local port, version 2 names the ones it needs.
			hosts := func(in []string) []string {
				return slices.DeleteFunc(sortedCopy(in), func(h string) bool {
					return o.Runner.AllowLocalBinding && (h == "localhost" || strings.HasPrefix(h, "localhost:"))
				})
			}
			if !slices.Equal(hosts(o.AllowedDomains), hosts(n.AllowedDomains)) {
				t.Errorf("%s: hosts %v vs %v", o.ID, o.AllowedDomains, n.AllowedDomains)
			}
			if !slices.Equal(sortedCopy(o.AllowRead), sortedCopy(n.AllowRead)) {
				t.Errorf("%s: readable paths %v vs %v", o.ID, o.AllowRead, n.AllowRead)
			}
			// Local ports: the old file gave every port when allowLocalBinding was on. The new
			// file gives Bob and Claude Code every port too, and the others only their own.
			if o.Runner.AllowLocalBinding && !(n.Runner.AllowLocalBinding || n.PortsOnly) {
				t.Errorf("%s: local access dropped entirely", o.ID)
			}
			if n.Runner.AllowLocalBinding && !o.Runner.AllowLocalBinding {
				t.Errorf("%s: gained every local port", o.ID)
			}
		}
		if o.Runner.Kind == "apple" || o.Runner.Kind == "podman" {
			if o.Image != n.Image || o.Runner.DNS != n.Runner.DNS || o.Runner.ContainerUID != n.Runner.ContainerUID || o.Runner.ContainerGID != n.Runner.ContainerGID {
				t.Errorf("%s: container %q %+v vs %q %+v", o.ID, o.Image, o.Runner, n.Image, n.Runner)
			}
		}
	}
}

func equalConnector(a, b Connector) bool {
	return a.Enabled == b.Enabled && a.Port == b.Port && a.PublicOrigin == b.PublicOrigin &&
		slices.Equal(a.AllowedOrigins, b.AllowedOrigins) && a.PairingTimeoutSeconds == b.PairingTimeoutSeconds &&
		a.Limits == b.Limits
}

// TestConvertNamesWhatCannotBeSaid: each refusal names the key, and nothing is written.
func TestConvertNamesWhatCannotBeSaid(t *testing.T) {
	cases := map[string]struct{ body, want string }{
		"unknown key": {`{"listen": {"host": "127.0.0.1", "port": 8788}, "foo": 1, "projects": {"roots": ["/srv/a"]}, "stateDir": "/srv/s", "runner": {"kind": "host", "allowHost": true},
			"tokens": [{"id": "p", "identity": "owner", "sha256": "` + strings.Repeat("a", 64) + `"}],
			"agent": {"command": ["/bin/cat"], "envPassthrough": ["PATH", "HOME"]}}`, "foo"},
		"bob with other arguments": {`{"listen": {"host": "127.0.0.1", "port": 8788}, "projects": {"roots": ["/srv/a"]}, "stateDir": "/srv/s", "tokens": [{"id": "p", "identity": "owner", "sha256": "` + strings.Repeat("a", 64) + `"}],
			"runners": {"bob": {"command": ["/opt/homebrew/bin/bob", "acp"], "envPassthrough": ["PATH", "HOME"]}},
			"runner": {"kind": "srt", "srt": "/opt/homebrew/bin/srt", "allowLocalBinding": true, "allowedDomains": ["bob.ibm.com"]}}`, "arguments"},
		"trustProxy without an address": {`{"listen": {"host": "127.0.0.1", "port": 8788}, "trustProxy": true, "projects": {"roots": ["/srv/a"]}, "stateDir": "/srv/s", "runner": {"kind": "host", "allowHost": true},
			"tokens": [{"id": "p", "identity": "owner", "sha256": "` + strings.Repeat("a", 64) + `"}],
			"agent": {"command": ["/bin/cat"], "envPassthrough": ["PATH", "HOME"]}}`, "address"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			opt := convOptions(dir)
			opt.Address = ""
			opt.ProgramPaths = map[string]string{}
			_, err := Convert([]byte(tc.body), opt)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want a refusal naming %q, got %v", tc.want, err)
			}
		})
	}
}

// TestConvertUnknownRunnerKeepsItsVariables: an agent the gateway does not know keeps its command,
// and the variables it is given beyond PATH and HOME go into advanced.
func TestConvertUnknownRunnerKeepsItsVariables(t *testing.T) {
	old := `{"listen": {"host": "127.0.0.1", "port": 8788}, "projects": {"roots": ["/srv/a"]}, "stateDir": "/srv/s",
		"tokens": [{"id": "p", "identity": "owner", "sha256": "` + strings.Repeat("b", 64) + `"}],
		"agent": {"command": ["/opt/tools/research-acp", "--serve"], "envPassthrough": ["PATH", "HOME", "OPENAI_API_KEY"],
			"allowedDomains": ["api.openai.com"]},
		"runner": {"kind": "srt", "srt": "/opt/homebrew/bin/srt", "allowLocalBinding": false, "allowedDomains": ["api.openai.com"]}}`
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	old = strings.NewReplacer("/srv/s", filepath.Join(dir, "state"), "/srv/a", filepath.Join(dir, "projects")).Replace(old)
	opt := convOptions(dir)
	opt.Address = ""
	conv, err := Convert([]byte(old), opt)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	if !strings.Contains(string(conv.Config), "OPENAI_API_KEY") {
		t.Fatalf("the variable is missing from the new file:\n%s", conv.Config)
	}
	got, err := Load(writeNew(t, dir, conv))
	if err != nil {
		t.Fatalf("the converted file does not load: %v\n%s", err, conv.Config)
	}
	r, ok := got.Agent("default")
	if !ok || !slices.Contains(r.EnvPassthrough, "OPENAI_API_KEY") || r.PortsOnly != true {
		t.Fatalf("agent %+v", r)
	}
}

// TestConvertTheOwnersShape: three omp runners under one shared srt block, the model server saved
// by setup. The same commands, hosts, folders, variables and default agent come out.
func TestConvertTheOwnersShape(t *testing.T) {
	old, dir := convSetup(t, "old-owner.json")
	if err := ompmodel.Save(filepath.Join(dir, "state"), ompmodel.Settings{
		BaseURL: "http://localhost:4000/v1", KeyEnv: "OPENAI_API_KEY", Models: []string{"m1"}, Default: "m1",
	}); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(dir, "old.json")
	if err := os.WriteFile(oldPath, old, 0o600); err != nil {
		t.Fatal(err)
	}
	oldCfg, err := Load(oldPath)
	if err != nil {
		t.Fatalf("the old fixture does not load: %v", err)
	}
	conv, err := Convert(old, ConvertOptions{ConfigPath: filepath.Join(dir, "config.json"), Created: "2026-12-27T00:00:00Z"})
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	t.Logf("%s\n%s\n%s\n%v", conv.Config, conv.Programs, conv.Devices, conv.Notes)
	newCfg, err := Load(writeNew(t, dir, conv))
	if err != nil {
		t.Fatalf("the converted file does not load: %v\n%s", err, conv.Config)
	}
	compareConfigs(t, oldCfg, newCfg)
	omp, _ := newCfg.Agent("omp")
	if !omp.PortsOnly || !slices.Contains(omp.AllowedDomains, "localhost:4000") {
		t.Errorf("the coding omp agent must keep its model server: %+v", omp)
	}
	a, _ := newCfg.Agent("assistant")
	shell, ok := newCfg.Agent("assistant-shell")
	if !ok || !slices.Equal(a.Command, shell.Command) || !slices.Equal(sortedCopy(a.AllowedDomains), sortedCopy(shell.AllowedDomains)) {
		t.Errorf("the shell runner: %+v vs %+v", a, shell)
	}
	for _, want := range []string{"omp reaches only its own ports", "assistant reaches only its own ports", "omp keeps localhost:4000"} {
		if !slices.ContainsFunc(conv.Notes, func(n string) bool { return strings.Contains(n, want) }) {
			t.Errorf("no note says %q: %v", want, conv.Notes)
		}
	}
}

// TestConvertWritesOnlyWhatDiffers: advanced holds only what is not the default.
func TestConvertWritesOnlyWhatDiffers(t *testing.T) {
	old, dir := convSetup(t, "old-mac-srt.json")
	conv, err := Convert(old, convOptions(dir))
	if err != nil {
		t.Fatal(err)
	}
	v, err := jsonv.Parse(conv.Config)
	if err != nil {
		t.Fatal(err)
	}
	adv := v.Get("advanced")
	if adv == nil {
		t.Fatal("no advanced block")
	}
	want := []string{"productivity", "limits"}
	if !slices.Equal(adv.Keys, want) {
		t.Errorf("advanced keys %v, want %v", adv.Keys, want)
	}
	if k := adv.Get("limits").Keys; !slices.Equal(k, []string{"maxAgentsTotal"}) {
		t.Errorf("limits carried %v, want only maxAgentsTotal", k)
	}
	if a := v.Get("agents").Keys; !slices.Equal(a, []string{"bob", "claude", "assistant"}) {
		t.Errorf("agents %v", a)
	}
}

// TestConvertBobWithoutLocalBindingIsANote: version 2 gives Bob local ports (D-175), so this is a
// note, never a refusal (simplify-build-plan 2.3).
func TestConvertBobWithoutLocalBindingIsANote(t *testing.T) {
	old := oldSrtConfig(t, `"runners": {"bob": {"command": ["/opt/homebrew/bin/bob", "acp", "--accept-license", "--log-level", "warn"],
		"envPassthrough": ["PATH", "LANG", "BOB_API_KEY"], "allowedDomains": ["api.us-east.bob.ibm.com", "bob.ibm.com", "iam.cloud.ibm.com"]}}`, "")
	conv, err := Convert(old.body, old.opt)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	if !slices.ContainsFunc(conv.Notes, func(n string) bool { return strings.Contains(n, "bob can now reach every port") }) {
		t.Fatalf("no note: %v", conv.Notes)
	}
}

// TestConvertDefaultWorkspaceThroughALink: a workspace written through a symlinked or
// differently-cased projects folder is still the default one, and is not written.
func TestConvertDefaultWorkspaceThroughALink(t *testing.T) {
	old, dir := convSetup(t, "old-owner.json")
	if err := ompmodel.Save(filepath.Join(dir, "state"), ompmodel.Settings{BaseURL: "http://localhost:4000/v1", Models: []string{"m"}, Default: "m"}); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "plink")
	if err := os.Symlink(filepath.Join(dir, "projects"), link); err != nil {
		t.Fatal(err)
	}
	body := strings.ReplaceAll(string(old), `"roots": ["`+filepath.Join(dir, "projects")+`"]`, `"roots": ["`+link+`"]`)
	conv, err := Convert([]byte(body), ConvertOptions{ConfigPath: filepath.Join(dir, "config.json")})
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	if strings.Contains(string(conv.Config), `"workspace"`) {
		t.Fatalf("the default workspace was written:\n%s", conv.Config)
	}
}

type oldFile struct {
	body []byte
	opt  ConvertOptions
}

// oldSrtConfig is a small old file under srt in a temp folder: runners is the agent part, extra is
// more top-level keys (with a leading comma).
func oldSrtConfig(t *testing.T, runners, extra string) oldFile {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{"projects", "state"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	body := `{"listen": {"host": "127.0.0.1", "port": 8788}, "tokens": [{"id": "p", "identity": "owner", "sha256": "` + strings.Repeat("a", 64) + `"}],
		"projects": {"roots": ["` + filepath.Join(dir, "projects") + `"]}, "stateDir": "` + filepath.Join(dir, "state") + `",
		"runner": {"kind": "srt", "srt": "/opt/homebrew/bin/srt", "allowedDomains": ["bob.ibm.com"]}, ` + runners + extra + `}`
	return oldFile{[]byte(body), ConvertOptions{ConfigPath: filepath.Join(dir, "config.json")}}
}

// A version 1 file whose default agent is the shell runner converts to the productivity runner as
// the default, with a note (D-179).
func TestConvertReplacesAShellDefaultRunner(t *testing.T) {
	old, dir := convSetup(t, "old-owner.json")
	if err := ompmodel.Save(filepath.Join(dir, "state"), ompmodel.Settings{
		BaseURL: "http://localhost:4000/v1", KeyEnv: "OPENAI_API_KEY", Models: []string{"m1"}, Default: "m1",
	}); err != nil {
		t.Fatal(err)
	}
	old = []byte(strings.Replace(string(old), `"defaultRunner": "omp"`, `"defaultRunner": "assistant-shell"`, 1))
	conv, err := Convert(old, ConvertOptions{ConfigPath: filepath.Join(dir, "config.json"), Created: "2026-12-27T00:00:00Z"})
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	newCfg, err := Load(writeNew(t, dir, conv))
	if err != nil {
		t.Fatalf("the converted file does not load: %v\n%s", err, conv.Config)
	}
	if newCfg.DefaultRunner != "assistant" || newCfg.ShellDefaultNote != "" {
		t.Fatalf("converted default %q, note %q; want assistant with nothing left to replace", newCfg.DefaultRunner, newCfg.ShellDefaultNote)
	}
	if !slices.ContainsFunc(conv.Notes, func(n string) bool { return strings.Contains(n, `defaultRunner "assistant-shell"`) }) {
		t.Errorf("no note says the default changed: %v", conv.Notes)
	}
}
