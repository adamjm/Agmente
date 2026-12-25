package prodsetup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/store"
)

const canary = "CANARY-KEY-9d41e7c2"

var fakeTime = time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)

// fx is a machine for one test: folders under a temp base, fake programs, a fake clock and a
// config file. HOME points at a folder inside the base, so the home rules can be exercised.
type fx struct {
	t                                 *testing.T
	base, home, root, state, bin, cfg string
	env                               Env
	ifaces                            []net.Addr
	busy                              map[int]bool
	vars                              map[string]string
	version                           string
	warned                            []string
	nowHook                           func()
	hostname                          string
	hosts                             map[string][]string
}

const hex64 = "0000000000000000000000000000000000000000000000000000000000000000"

// agentTmpl is one agent block with the shared runner given by the caller.
const agentTmpl = `{"listen":{"host":"127.0.0.1","port":8788},"tokens":[{"id":"phone","identity":"owner","sha256":"` + hex64 + `"}],` +
	`"agent":{"command":["/bin/cat"],"envPassthrough":["PATH"]},"projects":{"roots":["{{root}}"]},"stateDir":"{{state}}",` +
	`"runner":{"kind":"host","allowHost":true},"limits":{"idleSeconds":1800}}`

func newFx(t *testing.T, tmpl string) *fx {
	t.Helper()
	base := t.TempDir()
	if real, err := filepath.EvalSymlinks(base); err == nil {
		base = real
	}
	f := &fx{
		t: t, base: base,
		home: filepath.Join(base, "home"), root: filepath.Join(base, "root"),
		state: filepath.Join(base, "state"), bin: filepath.Join(base, "bin"),
		busy: map[int]bool{}, vars: map[string]string{}, version: "omp 19.8.11", hosts: map[string][]string{},
	}
	for _, d := range []string{f.home, f.root, f.state, f.bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"omp", "srt"} {
		writeExec(t, filepath.Join(f.bin, name), "#!/bin/sh\nexit 0\n")
	}
	t.Setenv("HOME", f.home)
	cfg := strings.NewReplacer("{{root}}", f.root, "{{state}}", f.state, "{{bin}}", f.bin, "{{srt}}", filepath.Join(f.bin, "srt")).Replace(tmpl)
	f.cfg = filepath.Join(base, "config.json")
	if err := os.WriteFile(f.cfg, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	f.env = Env{
		LookPath: func(name string) (string, error) {
			p := filepath.Join(f.bin, name)
			if executable(p) {
				return p, nil
			}
			return "", fmt.Errorf("%s: not found", name)
		},
		Getenv:         func(k string) string { return f.vars[k] },
		Localtime:      func() (string, error) { return "/var/db/timezone/zoneinfo/Europe/London", nil },
		InterfaceAddrs: func() ([]net.Addr, error) { return f.ifaces, nil },
		HTTP:           &http.Client{},
		Now: func() time.Time {
			if f.nowHook != nil {
				f.nowHook()
			}
			return fakeTime
		},
		PortFree: func(port int) bool { return !f.busy[port] },
		Hostname: func() (string, error) { return f.hostname, nil },
		LookupHost: func(_ context.Context, host string) ([]string, error) {
			if a, ok := f.hosts[host]; ok {
				return a, nil
			}
			return nil, fmt.Errorf("no such host")
		},
		ProcessAlive: func(int) bool { return true },
		Version: func(_ context.Context, path string) ([]byte, error) {
			return []byte(f.version + "\n"), nil
		},
	}
	return f
}

func writeExec(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (f *fx) read(path string) []byte {
	f.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		f.t.Fatal(err)
	}
	return data
}

func (f *fx) opts(extra ...func(*Options)) Options {
	o := Options{NoModel: true, Yes: true, OMP: filepath.Join(f.bin, "omp"), SRT: filepath.Join(f.bin, "srt")}
	for _, e := range extra {
		e(&o)
	}
	return o
}

// run calls setup with opts and returns the error (nil when it changed or would change the config).
func (f *fx) run(o Options) (string, error) {
	var out bytes.Buffer
	err := setup(f.env, f.cfg, o, &out)
	return out.String(), err
}

func refusedWith(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected a refusal containing %q, got success", want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("refusal %q does not contain %q", err.Error(), want)
	}
}

func parse(t *testing.T, data []byte) *jsonv.Value {
	t.Helper()
	v, err := jsonv.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// assertPreserved checks that every key outside the ones setup changes is the same, value by value.
func assertPreserved(t *testing.T, before, after *jsonv.Value, changed ...string) {
	t.Helper()
	skip := map[string]bool{"productivity": true, "defaultRunner": true, "runners": true, "runner": true, "agent": true}
	for _, c := range changed {
		skip[c] = true
	}
	for _, k := range before.Keys {
		if skip[k] {
			continue
		}
		a, b := before.Obj[k].Marshal(), after.Get(k).Marshal()
		if !bytes.Equal(a, b) {
			t.Errorf("key %s changed: %s -> %s", k, a, b)
		}
	}
}

// --- T-134: setup on each shape of config ----------------------------------------------------

func TestSetupSingleAgentWithPodmanImage(t *testing.T) {
	tmpl := `{"listen":{"host":"127.0.0.1","port":8788},"tokens":[{"id":"phone","identity":"owner","sha256":"` + hex64 + `"}],` +
		`"agent":{"command":["/bin/cat"],"envPassthrough":["PATH","HOME"]},` +
		`"projects":{"roots":["{{root}}"]},"stateDir":"{{state}}","runner":{"kind":"podman","image":"localhost/acpcode-bob:2.0.9"},"limits":{"idleSeconds":1800}}`
	f := newFx(t, tmpl)
	before := parse(t, f.read(f.cfg))
	if _, err := f.run(f.opts()); err != nil {
		t.Fatalf("setup: %v", err)
	}
	after := parse(t, f.read(f.cfg))
	runners := after.Get("runners")
	if got, _ := runners.Get("default").Get("image").StringValue(); got != "localhost/acpcode-bob:2.0.9" {
		t.Fatalf("runners.default.image = %q", got)
	}
	if after.Get("runner").Get("image") != nil {
		t.Fatal("runner.image is still in the shared block")
	}
	for _, k := range before.Get("agent").Keys {
		if !bytes.Equal(before.Get("agent").Obj[k].Marshal(), runners.Get("default").Get(k).Marshal()) {
			t.Errorf("agent key %s did not move into runners.default", k)
		}
	}
	if d, _ := after.Get("defaultRunner").StringValue(); d != "default" {
		t.Fatalf("defaultRunner = %q", d)
	}
	if after.Get("agent") != nil {
		t.Fatal("agent block is still there")
	}
	assertPreserved(t, before, after)
	if err := checkLoads(t, f.cfg); err != nil {
		t.Fatal(err)
	}
	// Second run: nothing changes.
	first := f.read(f.cfg)
	out, err := f.run(f.opts())
	if err != nil || !strings.Contains(out, "already on") {
		t.Fatalf("second run: %v %q", err, out)
	}
	if !bytes.Equal(first, f.read(f.cfg)) {
		t.Fatal("second run changed the config")
	}
}

// checkLoads loads the written file with the gateway's own loader (the workspace folder exists).
func checkLoads(t *testing.T, path string) error {
	t.Helper()
	_, err := config.Load(path)
	return err
}

func TestSetupRunnersFormEachSharedKind(t *testing.T) {
	cases := map[string]struct {
		shared string
		entry  string
	}{
		"host":   {`{"kind":"host","allowHost":true}`, `{"command":["/bin/cat"],"envPassthrough":["PATH"]}`},
		"podman": {`{"kind":"podman"}`, `{"command":["/bin/cat"],"envPassthrough":["PATH"],"image":"localhost/img:1"}`},
		"apple":  {`{"kind":"apple","container":"{{bin}}/container"}`, `{"command":["/bin/cat"],"envPassthrough":["PATH"],"image":"localhost/img:1"}`},
		"srt":    {`{"kind":"srt","srt":"{{srt}}","allowedDomains":["example.test"]}`, `{"command":["/bin/cat"],"envPassthrough":["PATH"]}`},
	}
	for kind, c := range cases {
		t.Run(kind, func(t *testing.T) {
			tmpl := `{"listen":{"host":"127.0.0.1","port":8788},"tokens":[{"id":"phone","identity":"owner","sha256":"` + hex64 + `"}],` +
				`"runners":{"bob":` + c.entry + `},"defaultRunner":"bob",` +
				`"projects":{"roots":["{{root}}"]},"stateDir":"{{state}}","runner":` + c.shared + `,"limits":{"idleSeconds":1800}}`
			f := newFx(t, tmpl)
			writeExec(t, filepath.Join(f.bin, "container"), "#!/bin/sh\nexit 0\n")
			if _, err := f.run(f.opts()); err != nil {
				t.Fatalf("setup: %v", err)
			}
			after := parse(t, f.read(f.cfg))
			if d, _ := after.Get("defaultRunner").StringValue(); d != "bob" {
				t.Fatalf("defaultRunner moved to %q", d)
			}
			if after.Get("runners").Get("assistant") == nil || after.Get("runners").Get("assistant-shell") == nil {
				t.Fatal("workspace runners were not added")
			}
			if err := checkLoads(t, f.cfg); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSetupWritesNoRunnerIDsThatAreTakenByAnotherRunner(t *testing.T) {
	tmpl := strings.Replace(agentTmpl, `"agent":{"command":["/bin/cat"],"envPassthrough":["PATH"]}`,
		`"runners":{"assistant":{"command":["/bin/cat"],"envPassthrough":["PATH"]}},"defaultRunner":"assistant"`, 1)
	f := newFx(t, tmpl)
	before := f.read(f.cfg)
	_, err := f.run(f.opts())
	refusedWith(t, err, "runners.assistant is already in the config")
	if !bytes.Equal(before, f.read(f.cfg)) {
		t.Fatal("a refused setup changed the config")
	}
}

func TestSetupKeepsAValidWorkspaceRunner(t *testing.T) {
	tmpl := strings.Replace(agentTmpl, `"agent":{"command":["/bin/cat"],"envPassthrough":["PATH"]}`,
		`"runners":{"default":{"command":["/bin/cat"],"envPassthrough":["PATH"]},`+
			`"assistant":{"command":["{{bin}}/omp","acp"],"envPassthrough":["PATH"],"allowedDomains":["localhost"],"runner":{"kind":"srt","srt":"{{srt}}","allowLocalBinding":true}}},`+
			`"defaultRunner":"default"`, 1)
	f := newFx(t, tmpl)
	before := parse(t, f.read(f.cfg))
	if _, err := f.run(f.opts()); err != nil {
		t.Fatalf("setup: %v", err)
	}
	after := parse(t, f.read(f.cfg))
	if !bytes.Equal(before.Get("runners").Get("assistant").Marshal(), after.Get("runners").Get("assistant").Marshal()) {
		t.Fatal("the valid assistant runner was changed")
	}
	if after.Get("runners").Get("assistant-shell") == nil {
		t.Fatal("assistant-shell was not added")
	}
}

// --- T-135: refusals, dry run, declines and changed files -------------------------------------

func TestSetupOverlapWithStoredProjectIsRefused(t *testing.T) {
	f := newFx(t, agentTmpl)
	s, err := store.Open(filepath.Join(f.state, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(f.root, "productivity")
	if err := os.MkdirAll(filepath.Join(ws, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateProject(t.Context(), store.Project{ID: "code1", Name: "Code", Path: filepath.Join(ws, "app"), Created: "2026-01-01T00:00:00.000Z"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	_, err = f.run(f.opts(func(o *Options) { o.Workspace = ws }))
	refusedWith(t, err, "overlaps the workspace folder")
	if _, statErr := os.Stat(ws); statErr != nil {
		t.Fatal("the folder that was already there was removed")
	}
}

func TestStoredWorkspaceFixesFolderAndRunner(t *testing.T) {
	f := newFx(t, agentTmpl)
	stored := filepath.Join(f.root, "stored")
	if err := os.MkdirAll(stored, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(f.state, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateProject(t.Context(), store.Project{ID: "ws1", Name: "P", Path: stored, Runner: "custom", Kind: store.KindProductivity, Created: "2026-01-01T00:00:00.000Z"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	// A different --workspace is refused.
	_, err = f.run(f.opts(func(o *Options) { o.Workspace = filepath.Join(f.root, "other") }))
	refusedWith(t, err, "already stored at")
	if _, err := f.run(f.opts()); err != nil {
		t.Fatalf("setup: %v", err)
	}
	after := parse(t, f.read(f.cfg))
	p := after.Get("productivity")
	if got, _ := p.Get("workspace").StringValue(); got != stored {
		t.Fatalf("workspace = %q, want %q", got, stored)
	}
	if got, _ := p.Get("runner").StringValue(); got != "custom" {
		t.Fatalf("runner = %q", got)
	}
	if got, _ := p.Get("shellRunner").StringValue(); got != "custom-shell" {
		t.Fatalf("shellRunner = %q", got)
	}
}

func TestSetupProgramInsideRootIsRefused(t *testing.T) {
	f := newFx(t, agentTmpl)
	inside := filepath.Join(f.root, "tools", "omp")
	writeExec(t, inside, "#!/bin/sh\nexit 0\n")
	before := f.read(f.cfg)
	_, err := f.run(f.opts(func(o *Options) { o.OMP = inside }))
	refusedWith(t, err, "inside a project root")
	if _, statErr := os.Stat(filepath.Join(f.root, "productivity")); !os.IsNotExist(statErr) {
		t.Fatal("the workspace folder was made")
	}
	if !bytes.Equal(before, f.read(f.cfg)) {
		t.Fatal("config changed")
	}
}

func TestProgramInHomeNeedsItsFolders(t *testing.T) {
	f := newFx(t, agentTmpl)
	real := filepath.Join(f.home, ".npm", "lib", "node_modules", "omp", "bin", "omp.js")
	writeExec(t, real, "#!/usr/bin/env node\n")
	link := filepath.Join(f.home, "bin", "omp")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	writeExec(t, filepath.Join(f.bin, "node"), "#!/bin/sh\nexit 0\n")
	f.env.LookPath = func(name string) (string, error) {
		for _, dir := range []string{f.bin} {
			if p := filepath.Join(dir, name); executable(p) {
				return p, nil
			}
		}
		return "", fmt.Errorf("%s not found", name)
	}
	if _, err := f.run(f.opts(func(o *Options) { o.OMP = link })); err != nil {
		t.Fatalf("setup: %v", err)
	}
	after := parse(t, f.read(f.cfg))
	var reads []string
	for _, v := range after.Get("runners").Get("assistant").Get("allowRead").Arr {
		s, _ := v.StringValue()
		reads = append(reads, s)
	}
	wantLink := filepath.Join(f.home, "bin")
	wantNM := filepath.Join(f.home, ".npm", "lib") // bun lists the folder that holds node_modules
	if !contains(reads, wantLink) || !contains(reads, wantNM) {
		t.Fatalf("allowRead = %v, want %s and %s", reads, wantLink, wantNM)
	}
	for _, r := range reads {
		if r == f.home {
			t.Fatal("the home folder itself was added")
		}
	}
}

func TestProgramDirectlyInHomeIsRefused(t *testing.T) {
	f := newFx(t, agentTmpl)
	p := filepath.Join(f.home, "omp")
	writeExec(t, p, "#!/bin/sh\nexit 0\n")
	_, err := f.run(f.opts(func(o *Options) { o.OMP = p }))
	refusedWith(t, err, "--allow-read")
}

func TestSetupThroughSymlinkedConfigWritesTheTarget(t *testing.T) {
	f := newFx(t, agentTmpl)
	realDir := filepath.Join(f.base, "real")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(realDir, "gateway.json")
	data := f.read(f.cfg)
	if err := os.WriteFile(target, data, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(f.cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, f.cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := f.run(f.opts()); err != nil {
		t.Fatalf("setup: %v", err)
	}
	info, err := os.Lstat(f.cfg)
	if err != nil || info.Mode()&fs.ModeSymlink == 0 {
		t.Fatal("the link was replaced")
	}
	if got := f.read(target); !bytes.Contains(got, []byte(`"productivity"`)) {
		t.Fatal("the target was not written")
	}
	st, _ := os.Stat(target)
	if st.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v, want 0640", st.Mode().Perm())
	}
	backups, _ := filepath.Glob(target + ".backup-*")
	if len(backups) != 1 {
		t.Fatalf("backups next to the target: %v", backups)
	}
	if info, _ := os.Stat(backups[0]); info.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode %v", info.Mode().Perm())
	}
}

func TestConfigChangedBetweenReadAndWriteIsRefused(t *testing.T) {
	f := newFx(t, agentTmpl)
	changed := []byte(`{"changed":true}`)
	f.nowHook = func() {
		if err := os.WriteFile(f.cfg, changed, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, err := f.run(f.opts())
	refusedWith(t, err, "changed while setup was running")
	if !bytes.Equal(changed, f.read(f.cfg)) {
		t.Fatal("setup wrote over a changed file")
	}
	if _, statErr := os.Stat(filepath.Join(f.root, "productivity")); !os.IsNotExist(statErr) {
		t.Fatal("the workspace folder was left behind")
	}
	if backups, _ := filepath.Glob(f.cfg + ".backup-*"); len(backups) != 0 {
		t.Fatal("a backup was written")
	}
}

func TestFailedValidationRemovesTheFolderItMade(t *testing.T) {
	f := newFx(t, agentTmpl)
	missing := filepath.Join(f.base, "missing-secrets")
	before := f.read(f.cfg)
	_, err := f.run(f.opts(func(o *Options) { o.SecretsFile = missing }))
	if err == nil {
		t.Fatal("expected a refusal for a missing secrets file")
	}
	if _, statErr := os.Stat(filepath.Join(f.root, "productivity")); !os.IsNotExist(statErr) {
		t.Fatal("the workspace folder was left behind")
	}
	if !bytes.Equal(before, f.read(f.cfg)) {
		t.Fatal("config changed")
	}
}

func TestDeclinedChangesNothing(t *testing.T) {
	f := newFx(t, agentTmpl)
	before := f.read(f.cfg)
	_, err := f.run(f.opts(func(o *Options) {
		o.Yes = false
		o.Confirm = func(string) bool { return false }
	}))
	refusedWith(t, err, "answer was no")
	if !bytes.Equal(before, f.read(f.cfg)) {
		t.Fatal("config changed after a decline")
	}
	if _, statErr := os.Stat(filepath.Join(f.root, "productivity")); !os.IsNotExist(statErr) {
		t.Fatal("folder made after a decline")
	}
}

func TestNoTerminalWithoutYesIsRefused(t *testing.T) {
	f := newFx(t, agentTmpl)
	_, err := f.run(f.opts(func(o *Options) { o.Yes = false }))
	refusedWith(t, err, "--yes is needed")
}

func TestDryRunWritesNothing(t *testing.T) {
	f := newFx(t, agentTmpl)
	before := f.read(f.cfg)
	out, err := f.run(f.opts(func(o *Options) { o.DryRun = true }))
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if !strings.Contains(out, "Dry run: nothing was written") {
		t.Fatalf("output %q", out)
	}
	if !bytes.Equal(before, f.read(f.cfg)) {
		t.Fatal("dry run changed the config")
	}
	if _, statErr := os.Stat(filepath.Join(f.root, "productivity")); !os.IsNotExist(statErr) {
		t.Fatal("dry run made the folder")
	}
}

// --- model server (step 6) ---------------------------------------------------------------------

func modelServer(t *testing.T, body string, status int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	hits := &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "" && r.Header.Get("Authorization") != "Bearer "+canary {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, hits
}

func TestModelListOneIdIsChosen(t *testing.T) {
	f := newFx(t, agentTmpl)
	srv, _ := modelServer(t, `{"data":[{"id":"only-model"}]}`, http.StatusOK)
	if _, err := f.run(f.opts(func(o *Options) { o.NoModel = false; o.ModelURL = srv.URL + "/v1" })); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if !strings.Contains(string(f.read(filepath.Join(f.state, "productivity", "omp", "config.yml"))), "only-model") &&
		!strings.Contains(string(f.read(filepath.Join(f.state, "productivity", "omp", "models.yml"))), "only-model") {
		t.Fatal("the model was not saved")
	}
}

func TestModelListManyIdsStopsAndPrintsThem(t *testing.T) {
	f := newFx(t, agentTmpl)
	srv, _ := modelServer(t, "{\"data\":[{\"id\":\"model-a\"},{\"id\":\"model\\u001b[31m-b\"}]}", http.StatusOK)
	before := f.read(f.cfg)
	_, err := f.run(f.opts(func(o *Options) { o.NoModel = false; o.ModelURL = srv.URL + "/v1" }))
	refusedWith(t, err, "lists 2 models")
	if strings.Contains(err.Error(), "\x1b") {
		t.Fatal("a control character reached the output")
	}
	if !strings.Contains(err.Error(), `"model[31m-b"`) {
		t.Fatalf("ids not shown: %v", err)
	}
	if !bytes.Equal(before, f.read(f.cfg)) {
		t.Fatal("config changed")
	}
}

func TestModelListNoIdsNeedsModelFlag(t *testing.T) {
	f := newFx(t, agentTmpl)
	srv, _ := modelServer(t, `{"data":[]}`, http.StatusOK)
	_, err := f.run(f.opts(func(o *Options) { o.NoModel = false; o.ModelURL = srv.URL + "/v1" }))
	refusedWith(t, err, "lists no models")
	if _, err := f.run(f.opts(func(o *Options) { o.NoModel = false; o.ModelURL = srv.URL + "/v1"; o.Model = "given" })); err != nil {
		t.Fatalf("with --model: %v", err)
	}
}

func TestModelServerDownIsReported(t *testing.T) {
	f := newFx(t, agentTmpl)
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := f.run(f.opts(func(o *Options) { o.NoModel = false; o.ModelURL = url + "/v1" }))
	refusedWith(t, err, "--model <id>")
	if _, err := f.run(f.opts(func(o *Options) { o.NoModel = false; o.ModelURL = url + "/v1"; o.Model = "m" })); err != nil {
		t.Fatalf("with --model when the server is down: %v", err)
	}
}

func TestModelRedirectIsNotFollowed(t *testing.T) {
	f := newFx(t, agentTmpl)
	target, hits := modelServer(t, `{"data":[{"id":"x"}]}`, http.StatusOK)
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/models", http.StatusFound)
	}))
	defer redirect.Close()
	_, err := f.run(f.opts(func(o *Options) { o.NoModel = false; o.ModelURL = redirect.URL + "/v1" }))
	refusedWith(t, err, "redirected")
	if hits.Load() != 0 {
		t.Fatal("the redirect target was requested")
	}
}

func TestModelKeyNeverLeaksIntoOutputConfigOrSettings(t *testing.T) {
	f := newFx(t, agentTmpl)
	f.vars["MODEL_KEY"] = canary
	srv, _ := modelServer(t, `{"data":[{"id":"m1"}]}`, http.StatusOK)
	out, err := f.run(f.opts(func(o *Options) {
		o.NoModel = false
		o.ModelURL = srv.URL + "/v1"
		o.ModelKeyEnv = "MODEL_KEY"
	}))
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if strings.Contains(out, canary) {
		t.Fatal("the key appeared in the output")
	}
	files := []string{f.cfg}
	_ = filepath.WalkDir(f.base, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	for _, p := range files {
		if bytes.Contains(f.read(p), []byte(canary)) {
			t.Fatalf("the key appeared in %s", p)
		}
	}
}

func TestModelURLRules(t *testing.T) {
	env := Env{InterfaceAddrs: func() ([]net.Addr, error) {
		_, n, _ := net.ParseCIDR("192.168.1.20/24")
		return []net.Addr{&net.IPNet{IP: net.ParseIP("192.168.1.20"), Mask: n.Mask}}, nil
	}}
	cases := []struct {
		url, base string // base "" means refused
	}{
		{"http://127.0.0.1:18000/v1", "http://localhost:18000/v1"},
		{"http://[::1]:9/v1/", "http://localhost:9/v1"},
		{"https://models.example.test/v1", "https://models.example.test/v1"},
		{"http://192.168.1.20:8000/v1", "http://localhost:8000/v1"},
		{"http://10.0.0.5:8000/v1", ""},
		{"ftp://models.example.test", ""},
		{"https://user:pw@models.example.test", ""},
		{"https://models.example.test/v1?key=1", ""},
		{"https://models.example.test/v1#x", ""},
		{"https:///v1", ""},
	}
	for _, c := range cases {
		addr, err := parseModelURL(env, c.url)
		if c.base == "" {
			if err == nil {
				t.Errorf("%s: accepted as %s", c.url, addr.base)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: refused: %v", c.url, err)
			continue
		}
		if addr.base != c.base {
			t.Errorf("%s: base %s, want %s", c.url, addr.base, c.base)
		}
	}
}

// --- dry-run output, timing and ports ----------------------------------------------------------

func TestProxyPortSkipsUsedAndBusyPorts(t *testing.T) {
	f := newFx(t, strings.Replace(agentTmpl, `"port":8788`, `"port":8790`, 1))
	f.busy[8791] = true
	port, err := chooseProxyPort(f.env, Options{}, mustLoad(t, f))
	if err != nil {
		t.Fatal(err)
	}
	if port != 8792 {
		t.Fatalf("port %d, want 8792", port)
	}
}

func mustLoad(t *testing.T, f *fx) *config.Config {
	t.Helper()
	cfg, err := config.Load(f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestNoFreePortIsRefused(t *testing.T) {
	f := newFx(t, agentTmpl)
	for p := 8790; p <= 8799; p++ {
		f.busy[p] = true
	}
	_, err := f.run(f.opts())
	refusedWith(t, err, "no free port")
}

func TestWorkingHoursAndEarlyBeforeAreChecked(t *testing.T) {
	bad := []Options{
		{WorkingHours: "17:00-09:00"},
		{WorkingHours: "9:00-17:00"},
		{EarlyBefore: "8am"},
		{Model: strings.Repeat("m", 201)},
		{ModelKeyEnv: "lower"},
		{NoModel: true, ModelURL: "https://x.example"},
	}
	for _, o := range bad {
		if _, err := checkOptions(o); err == nil {
			t.Errorf("accepted %+v", o)
		}
	}
	tm, err := checkOptions(Options{WorkingHours: "08:30-18:00", EarlyBefore: "07:45"})
	if err != nil || tm.start != "08:30" || tm.end != "18:00" || tm.early != "07:45" {
		t.Fatalf("%+v %v", tm, err)
	}
}

// --- build: keys, order and numbers ------------------------------------------------------------

func TestBuildKeepsEveryOtherKeyAndNumberText(t *testing.T) {
	raw := parse(t, []byte(`{"zeta":1.50e2,"listen":{"host":"127.0.0.1","port":8788},"agent":{"command":["/bin/cat"],"envPassthrough":["PATH"]},`+
		`"runner":{"kind":"host","allowHost":true,"image":"x"},"projects":{"roots":["/r"]},"stateDir":"/s","unknownKey":{"b":2,"a":1},`+
		`"tokens":[{"id":"t","identity":"o","sha256":"`+hex64+`"}],"limits":{"idleSeconds":1800}}`))
	out, err := buildConfig(raw, build{ws: "/r/p", runnerID: "assistant", shellID: "assistant-shell", omp: "/x/omp", srt: "/x/srt", proxyPort: 8790, tz: "UTC", start: "09:00", end: "17:00", early: "08:00", withProductivity: true})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := render(out)
	got := parse(t, data)
	if !bytes.Contains(data, []byte(`1.50e2`)) {
		t.Fatal("number text was not kept")
	}
	if got.Keys[0] != "zeta" || got.Keys[1] != "listen" {
		t.Fatalf("key order %v", got.Keys)
	}
	assertPreserved(t, raw, got, "runner", "agent")
	if img, _ := got.Get("runners").Get("default").Get("image").StringValue(); img != "x" {
		t.Fatal("the image did not move into the default runner")
	}
	// The original value is not changed.
	if raw.Get("runners") != nil || raw.Get("productivity") != nil || raw.Get("runner").Get("image") == nil {
		t.Fatal("the original config was mutated")
	}
}

// --- status ------------------------------------------------------------------------------------

func TestStatusOffAndOnAndNeverMigrates(t *testing.T) {
	f := newFx(t, agentTmpl)
	dbPath := filepath.Join(f.state, "gateway.db")
	if err := os.MkdirAll(f.state, 0o700); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := Run(f.env, f.cfg, "status", Options{}, &out, &errOut); code != 1 || !strings.Contains(out.String(), "off") {
		t.Fatalf("off: exit %d, %q", code, out.String())
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatal("status created the database")
	}
	if _, err := f.run(f.opts()); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	code := Run(f.env, f.cfg, "status", Options{}, &out, &errOut)
	if !strings.Contains(out.String(), "block: on") {
		t.Fatalf("on: %q", out.String())
	}
	if code != 1 {
		// Model settings are not saved with --no-model, so something is left to do.
		t.Fatalf("status exit %d, want 1 without model settings", code)
	}
}

func TestUsageAndUnknownSubcommand(t *testing.T) {
	f := newFx(t, agentTmpl)
	var out, errOut bytes.Buffer
	if code := Run(f.env, f.cfg, "bogus", Options{}, &out, &errOut); code != 2 {
		t.Fatalf("exit %d", code)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// The gateway starts only omp 19.x, so setup refuses any other before it changes anything.
func TestSetupRefusesAnotherOmpVersion(t *testing.T) {
	for name, version := range map[string]func(context.Context, string) ([]byte, error){
		"version 19": func(context.Context, string) ([]byte, error) { return []byte("omp/18.2.3\n"), nil },
		"--version":  func(context.Context, string) ([]byte, error) { return nil, errors.New("exit status 1") },
		"no version": func(context.Context, string) ([]byte, error) { return []byte("hello\n"), nil },
	} {
		f := newFx(t, agentTmpl)
		before := f.read(f.cfg)
		f.env.Version = version
		_, err := f.run(f.opts())
		refusedWith(t, err, name)
		if !bytes.Equal(before, f.read(f.cfg)) {
			t.Fatalf("%s: config changed", name)
		}
	}
}
