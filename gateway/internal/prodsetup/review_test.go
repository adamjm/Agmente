package prodsetup

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"acpcode/gateway/internal/ompmodel"
	"acpcode/gateway/internal/store"
)

// Tests for what the reviews of phase 28 found.

// withModel turns the flags of f.opts into a run against a server that lists one model, "m".
func (f *fx) withModel(url string, more ...func(*Options)) Options {
	f.env.HTTP = &http.Client{Transport: cannedList(`{"data":[{"id":"m"}]}`)}
	return f.opts(append([]func(*Options){func(o *Options) { o.NoModel, o.ModelURL = false, url }}, more...)...)
}

func (f *fx) must(o Options) string {
	f.t.Helper()
	out, err := f.run(o)
	if err != nil {
		f.t.Fatalf("setup: %v\n%s", err, out)
	}
	return out
}

func (f *fx) saved() ompmodel.Settings {
	f.t.Helper()
	s, _, err := ompmodel.Load(f.state)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

func (f *fx) status() (string, int) {
	var out, errOut bytes.Buffer
	code := Run(f.env, f.cfg, "status", Options{}, &out, &errOut)
	return out.String() + errOut.String(), code
}

func TestNewModelSettingsAreAskedForEvenWithoutAConfigChange(t *testing.T) {
	f := newFx(t, agentTmpl)
	f.must(f.withModel("http://localhost:8000/v1"))
	other := "http://localhost:8000/other/v1" // the same host and port, so the config stays as it is
	noAnswer := func(o *Options) { o.Yes, o.Confirm = false, nil }
	_, err := f.run(f.withModel(other, noAnswer))
	refusedWith(t, err, "--yes is needed")
	_, err = f.run(f.withModel(other, func(o *Options) { o.Yes, o.Confirm = false, func(string) bool { return false } }))
	refusedWith(t, err, "the answer was no")
	if got := f.saved().BaseURL; got != "http://localhost:8000/v1" {
		t.Fatalf("the settings changed without a yes: %s", got)
	}
	f.must(f.withModel(other))
	if got := f.saved().BaseURL; got != other {
		t.Fatalf("saved %s", got)
	}
}

func TestAConfigThatCannotBeWrittenLeavesTheOldModel(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores folder modes")
	}
	f := newFx(t, agentTmpl)
	f.must(f.withModel("http://localhost:8000/v1"))
	dir := filepath.Dir(f.cfg)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if _, err := f.run(f.withModel("http://other.example.test:9000/v1")); err == nil {
		t.Fatal("setup wrote into a read-only folder")
	}
	if got := f.saved().BaseURL; got != "http://localhost:8000/v1" {
		t.Fatalf("the settings name %s, which the config does not allow", got)
	}
}

func TestSettingsThatCannotBeSavedPutTheConfigBack(t *testing.T) {
	f := newFx(t, agentTmpl)
	if err := os.WriteFile(filepath.Join(f.state, "productivity"), []byte("in the way"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := f.read(f.cfg)
	_, err := f.run(f.withModel("http://localhost:8000/v1"))
	refusedWith(t, err, "The config is as it was")
	if !bytes.Equal(before, f.read(f.cfg)) {
		t.Fatal("the config was left changed")
	}
	if exists(filepath.Join(f.root, "productivity")) {
		t.Fatal("the workspace folder was left behind")
	}
}

// D-167: a runner may hold allowedDomains in its own runner block. A second list is refused by the config.
func TestDomainsInTheRunnersOwnBlockAreWidenedThere(t *testing.T) {
	f := newFx(t, agentTmpl)
	f.must(f.withModel("http://localhost:8000/v1"))
	text := string(f.read(f.cfg))
	v := parse(t, []byte(text))
	for _, id := range []string{"assistant", "assistant-shell"} {
		e := v.Get("runners").Get(id)
		e.Get("runner").Set("allowedDomains", e.Get("allowedDomains"))
		v.Get("runners").Set(id, withoutKey(e, "allowedDomains"))
	}
	data, err := render(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.cfg, data, 0o600); err != nil {
		t.Fatal(err)
	}
	f.must(f.withModel("http://models.example.test:9000/v1"))
	e := parse(t, f.read(f.cfg)).Get("runners").Get("assistant")
	own := e.Get("runner").Get("allowedDomains")
	if !e.Get("allowedDomains").IsNull() || !hasItem(own, "localhost:8000") || !hasItem(own, "models.example.test:9000") {
		t.Fatalf("top level null: %v, own list: %v", e.Get("allowedDomains").IsNull(), own)
	}
	if out, _ := f.status(); strings.Contains(out, "may not reach") {
		t.Fatalf("status does not read the own list:\n%s", out)
	}
}

func TestStatusChecksThatTheAssistantCanUseItsModel(t *testing.T) {
	f := newFx(t, agentTmpl)
	f.must(f.opts())
	out, _ := f.status()
	if !strings.Contains(out, "no model server is set. Run productivity setup --model-url") || strings.Contains(out, "--no-model") {
		t.Fatalf("after --no-model:\n%s", out)
	}
	// Settings for a server the runners may not reach, with a key they do not get.
	if err := ompmodel.Save(f.state, ompmodel.Settings{BaseURL: "https://far.example.test/v1", KeyEnv: "FAR_KEY", Default: "m"}); err != nil {
		t.Fatal(err)
	}
	out, code := f.status()
	for _, want := range []string{"todo runner assistant may not reach", "todo runner assistant-shell may not reach", "does not get the key variable FAR_KEY"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if code != 1 {
		t.Errorf("exit %d", code)
	}
}

func TestStatusNamesWhatTheAgentPutInTheWay(t *testing.T) {
	f := newFx(t, agentTmpl)
	f.must(f.withModel("http://localhost:8000/v1"))
	st, err := store.Open(filepath.Join(f.state, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	ws := store.Project{ID: "ws1", Name: "P", Path: filepath.Join(f.root, "productivity"), Runner: "assistant", Kind: store.KindProductivity, Created: "2026-01-01T00:00:00.000Z"}
	if err := st.CreateProject(t.Context(), ws); err != nil {
		t.Fatal(err)
	}
	st.Close()
	home := filepath.Join(f.state, "homes", "ws1")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(home, ".omp"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, code := f.status()
	if code != 1 || !strings.Contains(out, ".omp is not a folder") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

func TestReaches(t *testing.T) {
	for _, c := range []struct {
		domains []string
		base    string
		want    bool
	}{
		{[]string{"localhost:8000"}, "http://localhost:8000/v1", true},
		{[]string{"localhost"}, "http://localhost:8000/v1", true},
		{[]string{"localhost:9000"}, "http://localhost:8000/v1", false},
		{[]string{"*.example.test"}, "https://a.example.test/v1", true},
		{[]string{"*.example.test"}, "https://badexample.test/v1", false},
		{[]string{"a.example.test:443"}, "https://a.example.test/v1", true},
		{nil, "https://a.example.test/v1", false},
	} {
		if got := reaches(c.domains, c.base); got != c.want {
			t.Errorf("%v %s: %v", c.domains, c.base, got)
		}
	}
}

func TestHTTPSUnderThisMacsNameIsRefused(t *testing.T) {
	f := newFx(t, agentTmpl)
	f.hostname = "adam-mac-studio"
	_, err := parseModelURL(f.env, "https://adam-mac-studio.local:8443/v1")
	refusedWith(t, err, "only as localhost")
	if a, err := parseModelURL(f.env, "https://localhost:8443/v1"); err != nil || a.base != "https://localhost:8443/v1" {
		t.Fatalf("https on localhost: %v %v", a, err)
	}
}

func TestTheSandboxNeverReadsPersonalFolders(t *testing.T) {
	f := newFx(t, agentTmpl)
	g := guardFor(f.state, []string{f.root})
	for _, rel := range []string{"Documents", ".ssh", ".ssh/keys", ".config", "Library", ".local", ".aws"} {
		dir := filepath.Join(f.home, rel)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if g.refused(dir) == "" {
			t.Errorf("%s was allowed", rel)
		}
	}
	for _, rel := range []string{".local/bin", ".local/lib", "Library/pnpm", "Documents/tools/omp", ".bun"} {
		dir := filepath.Join(f.home, rel)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if why := g.refused(dir); why != "" {
			t.Errorf("%s was refused: %s", rel, why)
		}
	}
}

func TestAProgramInAProjectNeedsAnExplicitYes(t *testing.T) {
	f := newFx(t, agentTmpl)
	app := filepath.Join(f.home, "work", "app")
	omp := filepath.Join(app, "node_modules", ".bin", "omp")
	writeExec(t, omp, "#!/usr/bin/env perl\n")
	if err := os.WriteFile(filepath.Join(app, ".env"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	use := func(o *Options) { o.OMP = omp }
	_, err := f.run(f.opts(use))
	refusedWith(t, err, "which holds .env")
	f.must(f.opts(use, func(o *Options) { o.AllowRead = []string{app} }))
}

func TestDryRunRefusesASecretsFileInsideARoot(t *testing.T) {
	f := newFx(t, agentTmpl)
	secrets := filepath.Join(f.root, "keys.env")
	if err := os.WriteFile(secrets, []byte("MODEL_KEY=x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := f.run(f.opts(func(o *Options) { o.DryRun, o.SecretsFile, o.ModelKeyEnv = true, secrets, "MODEL_KEY" }))
	refusedWith(t, err, "project roots")
}

func TestFlagsThatWouldBeIgnoredAreSaid(t *testing.T) {
	f := newFx(t, agentTmpl)
	var out, errOut bytes.Buffer
	if code := Run(f.env, f.cfg, "setup", Options{Model: "m", Yes: true}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "--model needs --model-url") {
		t.Fatalf("exit %d, %s", code, errOut.String())
	}
	f.must(f.withModel("http://localhost:8000/v1", func(o *Options) { o.ModelKeyEnv = "MODEL_KEY" }))
	if text := f.must(f.opts(func(o *Options) { o.Timezone = "Europe/Paris" })); !strings.Contains(text, "not applied: ") || !strings.Contains(text, "--timezone") {
		t.Errorf("already on, with setup flags:\n%s", text)
	}
	if text := f.must(f.withModel("http://localhost:8000/v1")); !strings.Contains(text, "Add --model-key-env MODEL_KEY") {
		t.Errorf("the key variable was dropped without a word:\n%s", text)
	}
}

func TestAStrayDefaultRunnerInTheAgentFormIsReplaced(t *testing.T) {
	f := newFx(t, strings.Replace(agentTmpl, `{"listen"`, `{"defaultRunner":"old","listen"`, 1))
	f.must(f.opts())
	if got, _ := parse(t, f.read(f.cfg)).Get("defaultRunner").StringValue(); got != "default" {
		t.Fatalf("defaultRunner %q", got)
	}
}

func TestARepositoryBesideOrBelowNodeModulesIsNotOpened(t *testing.T) {
	for _, private := range []string{".git", ".env.local", "client/.git", "client/.env"} {
		f := newFx(t, agentTmpl)
		dev := filepath.Join(f.home, "Developer")
		omp := filepath.Join(dev, "node_modules", ".bin", "omp")
		writeExec(t, omp, "#!/usr/bin/env perl\n")
		if err := os.MkdirAll(filepath.Join(dev, private), 0o700); err != nil {
			t.Fatal(err)
		}
		_, err := f.run(f.opts(func(o *Options) { o.OMP = omp }))
		refusedWith(t, err, "which holds "+private)
	}
}

func TestAComputedFolderThatIsRefusedDoesNotSuggestAllowRead(t *testing.T) {
	f := newFx(t, agentTmpl)
	omp := filepath.Join(f.home, "node_modules", ".bin", "omp")
	writeExec(t, omp, "#!/usr/bin/env perl\n")
	_, err := f.run(f.opts(func(o *Options) { o.OMP = omp }))
	refusedWith(t, err, "Install omp in a folder of its own")
	if strings.Contains(err.Error(), "--allow-read") {
		t.Fatalf("the way forward does not work: %v", err)
	}
}

func TestShimsAreRefused(t *testing.T) {
	for _, c := range []struct{ rel, body, want string }{
		{".asdf/shims/omp", "#!/usr/bin/env perl\n", "version manager's shim"},
		{".volta/bin/omp", "#!/usr/bin/env perl\n", "version manager's shim"},
		{"Library/pnpm/omp", "#!/bin/sh\nexec bun x\n", "shell script"},
	} {
		f := newFx(t, agentTmpl)
		omp := filepath.Join(f.home, c.rel)
		writeExec(t, omp, c.body)
		_, err := f.run(f.opts(func(o *Options) { o.OMP = omp }))
		refusedWith(t, err, c.want)
	}
}

// removeBlock turns Productivity off as MAC-SETUP 24 says: the block goes, the runners stay.
func (f *fx) removeBlock() {
	f.t.Helper()
	data, err := render(withoutKey(parse(f.t, f.read(f.cfg)), "productivity"))
	if err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(f.cfg, data, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func TestTurningOnAgainKeepsTheRunnersAndTheSavedModel(t *testing.T) {
	f := newFx(t, agentTmpl)
	f.must(f.withModel("http://models.example.test:9000/v1", func(o *Options) { o.ModelKeyEnv = "MODEL_KEY" }))
	f.removeBlock()
	_, err := f.run(f.opts(func(o *Options) { o.NoModel = false }))
	refusedWith(t, err, "--omp, --srt: the config already has the runners")
	bare := Options{Yes: true}
	if text := f.must(bare); !strings.Contains(text, "model: http://models.example.test:9000/v1, model m, key from MODEL_KEY") {
		t.Fatalf("the plan does not show the saved model:\n%s", text)
	}

	// The same with the runners gone as well: new ones get the saved server and key.
	g := newFx(t, agentTmpl)
	if err := ompmodel.Save(g.state, f.saved()); err != nil {
		t.Fatal(err)
	}
	g.must(g.opts(func(o *Options) { o.NoModel = false }))
	out, _ := g.status()
	if strings.Contains(out, "may not reach") || strings.Contains(out, "does not get") {
		t.Fatalf("the new runners do not match the saved model:\n%s", out)
	}
}

func TestStatusRefusesAnotherOmpVersionAndAcceptsABareName(t *testing.T) {
	f := newFx(t, agentTmpl)
	f.must(f.withModel("http://localhost:8000/v1"))
	text := strings.ReplaceAll(string(f.read(f.cfg)), filepath.Join(f.bin, "omp")+`"`, `omp"`)
	if err := os.WriteFile(f.cfg, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _ := f.status(); !strings.Contains(out, "ok   runner assistant: omp omp (from PATH)") {
		t.Fatalf("a bare name:\n%s", out)
	}
	f.version = "omp/20.0.1"
	if out, code := f.status(); code != 1 || strings.Count(out, "omp is version 20.0.1") != 1 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

func TestSrtsInterpreterAndTheProxyChangeAreNamed(t *testing.T) {
	f := newFx(t, agentTmpl)
	writeExec(t, filepath.Join(f.bin, "node"), "#!/bin/sh\n")
	writeExec(t, filepath.Join(f.bin, "srt"), "#!/usr/bin/env node\n")
	text := f.must(f.opts())
	for _, want := range []string{"must start with " + f.bin + " on PATH", "through its proxy"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}

func TestDryRunRefusesAWorkspaceInTheStateFolder(t *testing.T) {
	f := newFx(t, strings.ReplaceAll(agentTmpl, "{{state}}", "{{root}}/state"))
	state := filepath.Join(f.root, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := f.run(f.opts(func(o *Options) { o.DryRun, o.Workspace = true, filepath.Join(state, "ws") }))
	refusedWith(t, err, "state folder")
}

// A Mac's disk ignores case, so another spelling of the home is still the home.
func TestTheHomeIsRefusedInAnyCase(t *testing.T) {
	f := newFx(t, agentTmpl)
	other := filepath.Join(filepath.Dir(f.home), strings.ToUpper(filepath.Base(f.home)))
	if !sameFolder(other, f.home) {
		t.Skip("this disk tells the two spellings apart")
	}
	if guardFor(f.state, []string{f.root}).refused(other) == "" {
		t.Fatal("the home was allowed under another spelling")
	}
}
