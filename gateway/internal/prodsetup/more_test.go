package prodsetup

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/store"
)

// rtFunc is an http.RoundTripper for tests that must not open a socket.
type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func cannedList(body string) rtFunc {
	return func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}, Request: r}, nil
	}
}

// --- item 1: names of this machine -----------------------------------------------------------

func TestThisMachineNameBecomesLocalhost(t *testing.T) {
	f := newFx(t, agentTmpl)
	f.hostname = "adam-mac-studio"
	f.hosts["alias.lan.test"] = []string{"127.0.0.1"}
	f.hosts["other.lan.test"] = []string{"203.0.113.9"}
	cases := map[string]string{
		"http://adam-mac-studio.local:8000/v1": "http://localhost:8000/v1",
		"http://ADAM-MAC-STUDIO:8000/v1":       "http://localhost:8000/v1",
		"http://alias.lan.test:8000/v1":        "http://localhost:8000/v1",
		"http://other.lan.test:8000/v1":        "http://other.lan.test:8000/v1",
		"http://unknown.lan.test:8000/v1":      "http://unknown.lan.test:8000/v1",
	}
	for raw, want := range cases {
		addr, err := parseModelURL(f.env, raw)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		if addr.base != want {
			t.Errorf("%s: base %s, want %s", raw, addr.base, want)
		}
		if addr.changed != (want != raw) {
			t.Errorf("%s: changed=%v", raw, addr.changed)
		}
		if addr.fetch != addr.base {
			t.Errorf("%s: the list is read from %s, not from the address the agent uses", raw, addr.fetch)
		}
	}
}

func TestThisMachineNameWarnsThatItWasChanged(t *testing.T) {
	f := newFx(t, agentTmpl)
	f.hostname = "adam-mac-studio"
	f.env.HTTP = &http.Client{Transport: cannedList(`{"data":[{"id":"m"}]}`)}
	res, err := modelStep(context.Background(), f.env, Options{ModelURL: "http://adam-mac-studio.local:8000/v1"})
	if err != nil {
		t.Fatal(err)
	}
	if !containsSub(res.warnings, "saved as localhost") {
		t.Fatalf("no line says the host was changed: %v", res.warnings)
	}
}

func containsSub(list []string, sub string) bool {
	for _, s := range list {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// --- item 2: already on takes the model host and key into the workspace runners -------------

func TestAlreadyOnAddsModelHostAndKeyToWorkspaceRunners(t *testing.T) {
	f := newFx(t, agentTmpl)
	if _, err := f.run(f.opts()); err != nil {
		t.Fatalf("turn on: %v", err)
	}
	f.env.HTTP = &http.Client{Transport: cannedList(`{"data":[{"id":"m"}]}`)}
	f.vars["MODEL_KEY"] = canary
	before := parse(t, f.read(f.cfg))
	out, err := f.run(f.opts(func(o *Options) {
		o.NoModel = false
		o.ModelURL = "http://models.example.test:8000/v1"
		o.ModelKeyEnv = "MODEL_KEY"
	}))
	if err != nil {
		t.Fatalf("already on: %v\n%s", err, out)
	}
	after := parse(t, f.read(f.cfg))
	for _, id := range []string{"assistant", "assistant-shell"} {
		entry := after.Get("runners").Get(id)
		if !hasItem(entry.Get("allowedDomains"), "models.example.test:8000") {
			t.Errorf("%s: domain not added", id)
		}
		if !hasItem(entry.Get("envPassthrough"), "MODEL_KEY") {
			t.Errorf("%s: key variable not added", id)
		}
	}
	// Existing items are kept.
	if !hasItem(after.Get("runners").Get("assistant").Get("allowedDomains"), "localhost") {
		t.Error("an existing domain was removed")
	}
	if strings.Contains(string(f.read(f.cfg)), canary) {
		t.Fatal("the key value reached the config")
	}
	assertPreserved(t, before, after, "runners")
	if backups, _ := filepath.Glob(f.cfg + ".backup-*"); len(backups) < 1 {
		t.Fatal("no backup kept")
	}
	// Second run: nothing to change.
	again := f.read(f.cfg)
	if out, err := f.run(f.opts(func(o *Options) {
		o.NoModel = false
		o.ModelURL = "http://models.example.test:8000/v1"
		o.ModelKeyEnv = "MODEL_KEY"
	})); err != nil || !strings.Contains(out, "No config change is needed") {
		t.Fatalf("second run: %v %q", err, out)
	}
	if !bytes.Equal(again, f.read(f.cfg)) {
		t.Fatal("second run changed the config")
	}
}

func TestAlreadyOnNeverRemovesDomainsAndCopiesSharedList(t *testing.T) {
	raw := parse(t, []byte(`{"runner":{"kind":"srt","allowedDomains":["shared.test"]},"runners":{"a":{"command":["x"],"envPassthrough":["PATH"]}}}`))
	top := jsonv.Obj()
	top.Set("runners", cloneObj(raw.Get("runners")))
	changes := widenRunners(top, []string{"a"}, "new.test:9", "K", raw.Get("runner"))
	if len(changes) != 2 {
		t.Fatalf("changes %v", changes)
	}
	entry := top.Get("runners").Get("a")
	if !hasItem(entry.Get("allowedDomains"), "shared.test") || !hasItem(entry.Get("allowedDomains"), "new.test:9") {
		t.Fatalf("domains %s", entry.Get("allowedDomains").Marshal())
	}
	if !hasItem(entry.Get("envPassthrough"), "PATH") || !hasItem(entry.Get("envPassthrough"), "K") {
		t.Fatalf("env %s", entry.Get("envPassthrough").Marshal())
	}
}

func hasItem(list *jsonv.Value, s string) bool {
	if list == nil || list.Kind != jsonv.Array {
		return false
	}
	return hasString(list.Arr, s)
}

// --- item 3: a taken id is refused in a dry run ------------------------------------------------

func TestDryRunRefusesTakenRunnerId(t *testing.T) {
	tmpl := strings.Replace(agentTmpl, `"agent":{"command":["/bin/cat"],"envPassthrough":["PATH"]}`,
		`"runners":{"assistant":{"command":["/bin/cat"],"envPassthrough":["PATH"]}},"defaultRunner":"assistant"`, 1)
	f := newFx(t, tmpl)
	_, err := f.run(f.opts(func(o *Options) { o.DryRun = true }))
	refusedWith(t, err, "runners.assistant is already in the config")
}

// --- item 4: folders compared as the gateway does ----------------------------------------------

func TestOverlapUsesSameFileOnCaseInsensitiveFolders(t *testing.T) {
	f := newFx(t, agentTmpl)
	upper := filepath.Join(f.root, "Productivity")
	if err := os.MkdirAll(upper, 0o755); err != nil {
		t.Fatal(err)
	}
	lower := filepath.Join(f.root, "productivity")
	if _, err := os.Stat(lower); err != nil {
		t.Skip("the file system is case-sensitive: the two names are different folders")
	}
	s, err := store.Open(filepath.Join(f.state, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateProject(t.Context(), store.Project{ID: "codeX", Name: "C", Path: upper, Created: "2026-01-01T00:00:00.000Z"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	_, err = f.run(f.opts())
	refusedWith(t, err, "overlaps the workspace folder")
}

func TestWorkspaceEqualToRootIsRefused(t *testing.T) {
	f := newFx(t, agentTmpl)
	_, err := f.run(f.opts(func(o *Options) { o.Workspace = f.root }))
	refusedWith(t, err, "cannot be a project root")
}

// --- item 6: the list is capped, and the settings are checked before the question --------------

func TestModelListIsCappedAtFortyNineHundredNinetyNine(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"data":[`)
	for i := 0; i < 600; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"id":"m%d"}`, i)
	}
	b.WriteString("]}")
	f := newFx(t, agentTmpl)
	f.env.HTTP = &http.Client{Transport: cannedList(b.String())}
	res, err := modelStep(context.Background(), f.env, Options{ModelURL: "https://models.example.test/v1", Model: "m0"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.settings.Models) != 499 {
		t.Fatalf("%d models kept, want 499", len(res.settings.Models))
	}
	if !containsSub(res.warnings, "only the first 499") {
		t.Fatalf("no warning about the cap: %v", res.warnings)
	}
}

// --- item 7: the http warning follows --model-key-env and the address, not the shell ----------

func TestHTTPWarningNeedsKeyEnvAndRemoteAddress(t *testing.T) {
	f := newFx(t, agentTmpl)
	f.env.HTTP = &http.Client{Transport: cannedList(`{"data":[{"id":"m"}]}`)}
	res, err := modelStep(context.Background(), f.env, Options{ModelURL: "http://models.lan.test/v1"})
	if err != nil {
		t.Fatal(err)
	}
	if containsSub(res.warnings, "unencrypted") {
		t.Fatalf("warned without a key variable: %v", res.warnings)
	}
	res, err = modelStep(context.Background(), f.env, Options{ModelURL: "http://models.lan.test/v1", ModelKeyEnv: "UNSET_KEY_NAME"})
	if err != nil {
		t.Fatal(err)
	}
	if !containsSub(res.warnings, "unencrypted") {
		t.Fatalf("no warning with a key variable on a remote http address: %v", res.warnings)
	}
	res, err = modelStep(context.Background(), f.env, Options{ModelURL: "http://localhost:8000/v1", ModelKeyEnv: "UNSET_KEY_NAME"})
	if err != nil {
		t.Fatal(err)
	}
	if containsSub(res.warnings, "unencrypted") {
		t.Fatalf("warned for a local address: %v", res.warnings)
	}
}

// --- item 8: the secrets file must hold the key's name -----------------------------------------

func TestSecretsFileMustHoldTheKeyName(t *testing.T) {
	f := newFx(t, agentTmpl)
	secrets := filepath.Join(f.base, "secrets.env")
	if err := os.WriteFile(secrets, []byte("OTHER_NAME=placeholder\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.env.HTTP = &http.Client{Transport: cannedList(`{"data":[{"id":"m"}]}`)}
	_, err := f.run(f.opts(func(o *Options) {
		o.NoModel = false
		o.ModelURL = "http://localhost:8000/v1"
		o.ModelKeyEnv = "MODEL_KEY"
		o.SecretsFile = secrets
	}))
	refusedWith(t, err, "does not hold MODEL_KEY")
	if err := os.WriteFile(secrets, []byte("MODEL_KEY=placeholder\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.run(f.opts(func(o *Options) {
		o.NoModel = false
		o.ModelURL = "http://localhost:8000/v1"
		o.ModelKeyEnv = "MODEL_KEY"
		o.SecretsFile = secrets
		o.DryRun = true
	})); err != nil {
		t.Fatalf("with the name: %v", err)
	}
}

// --- item 9: the preview says what changes -----------------------------------------------------

func TestPreviewSaysWhatChanges(t *testing.T) {
	tmpl := `{"listen":{"host":"127.0.0.1","port":8788},"tokens":[{"id":"phone","identity":"owner","sha256":"` + hex64 + `"}],` +
		`"agent":{"command":["/bin/cat"],"envPassthrough":["PATH"]},"projects":{"roots":["{{root}}"]},"stateDir":"{{state}}","runner":{"kind":"host","allowHost":true},"limits":{"idleSeconds":1800,"maxAgentsPerIdentity":1,"maxAgentsTotal":1}}`
	f := newFx(t, tmpl)
	ws := filepath.Join(f.root, "productivity")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "note.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := f.run(f.opts(func(o *Options) { o.DryRun = true }))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"runners.default", "backup", "not empty", "maxAgentsTotal is 1"} {
		if !strings.Contains(out, want) {
			t.Errorf("preview lacks %q:\n%s", want, out)
		}
	}
}

// --- item 10: numbered next steps and the interpreter's folder ---------------------------------

func TestNextStepsAreNumberedInOrder(t *testing.T) {
	var b bytes.Buffer
	printNext(&b, "", "", nil)
	if !strings.Contains(b.String(), "  1. Restart") || !strings.Contains(b.String(), "  2. Reopen") || !strings.Contains(b.String(), "  3. Add MCP") {
		t.Fatalf("numbering: %s", b.String())
	}
	b.Reset()
	printNext(&b, "MODEL_KEY", "", []string{"/opt/tools/bin", "", "/opt/tools/bin"})
	out := b.String()
	for _, want := range []string{"  2. Set MODEL_KEY", "  3. The gateway must start with /opt/tools/bin on PATH", "  4. Reopen", "  5. Add MCP"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	b.Reset()
	printNext(&b, "MODEL_KEY", "/secrets/x.env", nil)
	if strings.Contains(b.String(), "Set MODEL_KEY") {
		t.Fatal("told to set the key in the environment when a secrets file holds it")
	}
}

func TestInterpreterFolderIsReported(t *testing.T) {
	f := newFx(t, agentTmpl)
	writeExec(t, filepath.Join(f.bin, "node"), "#!/bin/sh\nexit 0\n")
	script := filepath.Join(f.base, "omp-script")
	writeExec(t, script, "#!/usr/bin/env node\n")
	_, interpDir, _ := programsFor(f.env, script)
	if interpDir != f.bin {
		t.Fatalf("interpDir %q, want %q", interpDir, f.bin)
	}
}

// --- item 11: status and the pid file ----------------------------------------------------------

func TestStatusSaysToStartTheGatewayWhenNoneIsRecorded(t *testing.T) {
	f := newFx(t, agentTmpl)
	if _, err := f.run(f.opts()); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	Run(f.env, f.cfg, "status", Options{}, &out, &errOut)
	if !strings.Contains(out.String(), "todo the gateway is not running: start it") {
		t.Fatalf("status: %s", out.String())
	}
	if strings.Contains(out.String(), "ok   the gateway") {
		t.Fatalf("ok while no gateway is recorded: %s", out.String())
	}
}

func TestStatusTreatsADeadPidAsNotRunning(t *testing.T) {
	f := newFx(t, agentTmpl)
	if _, err := f.run(f.opts()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.state, pidFile), []byte("424242\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.env.ProcessAlive = func(int) bool { return false }
	var out, errOut bytes.Buffer
	if code := Run(f.env, f.cfg, "status", Options{}, &out, &errOut); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out.String(), "pid 424242 is not running") {
		t.Fatalf("status: %s", out.String())
	}
}

// --- item 14: a missing program says how to get it ---------------------------------------------

func TestMissingProgramSaysHowToInstall(t *testing.T) {
	f := newFx(t, agentTmpl)
	f.env.LookPath = func(string) (string, error) { return "", fmt.Errorf("not found") }
	_, err := findProgram(f.env, "", "srt")
	refusedWith(t, err, "npm install -g @anthropic-ai/sandbox-runtime")
	refusedWith(t, err, "--srt")
	_, err = findProgram(f.env, "", "omp")
	refusedWith(t, err, "@oh-my-pi/pi-coding-agent")
	refusedWith(t, err, "--omp")
}

// --- item 15: an address with no path suggests /v1 ---------------------------------------------

func TestMissingPathSuggestsV1(t *testing.T) {
	f := newFx(t, agentTmpl)
	f.env.HTTP = &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}, Request: r}, nil
	})}
	_, err := modelStep(context.Background(), f.env, Options{ModelURL: "http://models.example.test:8000"})
	refusedWith(t, err, "/v1")
}

// --- item 16: a missing root names the root ----------------------------------------------------

func TestMissingRootNamesTheRoot(t *testing.T) {
	f := newFx(t, agentTmpl)
	missing := filepath.Join(f.base, "not-yet")
	_, err := resolveWorkspace(filepath.Join(missing, "productivity"), []string{missing})
	refusedWith(t, err, "project root")
	refusedWith(t, err, "does not exist")
	refusedWith(t, err, "Create")
}
