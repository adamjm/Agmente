package setup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/ompmodel"
	"acpcode/gateway/internal/store"

	_ "modernc.org/sqlite"
)

const zeroHash = "0000000000000000000000000000000000000000000000000000000000000000"

var fixedNow = time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)

// fx is one machine for one test: a temp HOME with a projects folder, fake agent programs, a
// Claude secrets file outside the projects, and the config folder ~/.acpcode.
type fx struct {
	t                                  *testing.T
	base, home, projects, bin, secrets string
	cfgDir, cfg, state                 string
	env                                Env
	vars                               map[string]string
	ompVersion                         string
	sandboxOut                         string
}

func newFx(t *testing.T) *fx {
	t.Helper()
	base := t.TempDir()
	if real, err := filepath.EvalSymlinks(base); err == nil {
		base = real
	}
	f := &fx{
		t: t, base: base,
		home:     filepath.Join(base, "home"),
		projects: filepath.Join(base, "home", "Projects"),
		bin:      filepath.Join(base, "bin"),
		secrets:  filepath.Join(base, "secrets", "claude.env"),
		cfgDir:   filepath.Join(base, "home", ".acpcode"),
		vars:     map[string]string{}, ompVersion: "omp 19.8.11", sandboxOut: "sandbox-ok\n",
	}
	f.cfg = filepath.Join(f.cfgDir, "config.json")
	f.state = filepath.Join(f.cfgDir, "state")
	for _, d := range []string{f.home, f.projects, f.bin, filepath.Dir(f.secrets)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"srt", "bob", "claude-agent-acp", "omp"} {
		writeFile(t, filepath.Join(f.bin, name), "#!/bin/sh\nexit 0\n", 0o755)
	}
	writeFile(t, f.secrets, "ANTHROPIC_AUTH_TOKEN=test-token-not-real\nANTHROPIC_BASE_URL=https://model.example.com\n", 0o600)
	f.vars["HOME"] = f.home
	f.env = Env{
		LookPath: func(name string) (string, error) {
			p := filepath.Join(f.bin, name)
			if executable(p) {
				return p, nil
			}
			return "", fmt.Errorf("%s: not found", name)
		},
		Getenv:         func(k string) string { return f.vars[k] },
		InterfaceAddrs: func() ([]net.Addr, error) { return nil, nil },
		HTTP:           &http.Client{Timeout: 3 * time.Second},
		Now:            func() time.Time { return fixedNow },
		Hostname:       func() (string, error) { return "test-mac", nil },
		LookupHost:     func(context.Context, string) ([]string, error) { return nil, errors.New("no host") },
		Executable:     func() (string, error) { return filepath.Join(f.bin, "acpcode-gateway"), nil },
		Version: func(_ context.Context, path string) ([]byte, error) {
			return []byte(f.ompVersion + "\n"), nil
		},
		Run: func(context.Context, string, ...string) ([]byte, error) {
			return []byte(f.sandboxOut), nil
		},
	}
	return f
}

func writeFile(t *testing.T, path, body string, mode fs.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// oldConfig is a version 1 file with one agent that runs under the sandbox and one paired phone.
func (f *fx) oldConfig() string {
	return fmt.Sprintf(`{"listen":{"host":"127.0.0.1","port":8788},`+
		`"tokens":[{"id":"phone-old","identity":"owner","sha256":%q}],`+
		`"agent":{"command":[%q,"acp"],"envPassthrough":["PATH","HOME"]},`+
		`"projects":{"roots":[%q]},"stateDir":%q,`+
		`"runner":{"kind":"srt","srt":%q,"allowedDomains":["api.us-east.bob.ibm.com"]},`+
		`"limits":{"idleSeconds":1800}}`,
		zeroHash, filepath.Join(f.bin, "bob"), f.projects, f.state, filepath.Join(f.bin, "srt"))
}

// writeOld puts the old file in place and returns its bytes.
func (f *fx) writeOld() []byte {
	f.t.Helper()
	writeFile(f.t, f.cfg, f.oldConfig(), 0o600)
	data, err := os.ReadFile(f.cfg)
	if err != nil {
		f.t.Fatal(err)
	}
	return data
}

// newOpts answers every question with a flag, so a test runs with no input.
func (f *fx) newOpts(extra ...func(*Options)) Options {
	o := Options{
		Config:        f.cfg,
		Projects:      f.projects,
		Agents:        []string{"bob", "claude"},
		ClaudeSecrets: f.secrets,
		LoginItem:     "no",
		Yes:           true,
	}
	for _, e := range extra {
		e(&o)
	}
	return o
}

// tree is every file and folder under the base, with its mode and a hash of its content. Two equal
// trees mean nothing was written.
func (f *fx) tree() string {
	f.t.Helper()
	var lines []string
	err := filepath.WalkDir(f.base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			lines = append(lines, fmt.Sprintf("dir %s %v", path, info.Mode().Perm()))
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		lines = append(lines, fmt.Sprintf("file %s %v %s", path, info.Mode().Perm(), hex.EncodeToString(sum[:])))
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

// run calls setup with input and returns the exit code and both outputs.
func (f *fx) run(o Options, input string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := Run(f.env, o, strings.NewReader(input), &out, &errOut)
	return code, out.String(), errOut.String()
}

func mustLoad(t *testing.T, path string) *config.Config {
	t.Helper()
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("config.Load(%s): %v", path, err)
	}
	return cfg
}

// --- a new machine -----------------------------------------------------------------------------

func TestNewMachineWritesAConfigThatLoads(t *testing.T) {
	f := newFx(t)
	code, out, errOut := f.run(f.newOpts(), "")
	if code != 0 {
		t.Fatalf("exit %d: %s%s", code, out, errOut)
	}
	cfg := mustLoad(t, f.cfg)
	if len(cfg.Runners) != 2 || cfg.Runners[0].ID != "bob" || cfg.Runners[1].ID != "claude" {
		t.Fatalf("runners %+v", cfg.Runners)
	}
	if cfg.Runners[0].Command[0] != filepath.Join(f.bin, "bob") {
		t.Fatalf("bob program %v", cfg.Runners[0].Command)
	}
	info, err := os.Stat(filepath.Join(f.state, "programs.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("programs.json: %v %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(f.state, "devices.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a new machine has no devices yet, got %v", err)
	}
	// The file is in its default place, so nothing needs --config.
	if !strings.Contains(out, "Written:") || !strings.Contains(out, "Start the gateway with: acpcode-gateway\n") || strings.Contains(out, "--config") {
		t.Fatalf("output %q", out)
	}
}

func TestNewMachineWithAssistantSavesTheModel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"model-a"}]}`)
	}))
	defer srv.Close()
	f := newFx(t)
	code, out, errOut := f.run(f.newOpts(func(o *Options) {
		o.Agents = []string{"assistant"}
		o.ClaudeSecrets = ""
		o.ModelURL = srv.URL + "/v1"
	}), "")
	if code != 0 {
		t.Fatalf("exit %d: %s%s", code, out, errOut)
	}
	cfg := mustLoad(t, f.cfg)
	if cfg.Productivity == nil {
		t.Fatal("the assistant block is missing")
	}
	s, saved, err := ompmodel.Load(f.state)
	if err != nil || !saved || s.Default != "model-a" {
		t.Fatalf("model settings %+v saved=%v err=%v", s, saved, err)
	}
}

func TestAskedAgainWithTheReason(t *testing.T) {
	f := newFx(t)
	o := f.newOpts(func(o *Options) { o.Projects = "" })
	code, out, errOut := f.run(o, "/no/such/folder\n"+f.projects+"\n")
	if code != 0 {
		t.Fatalf("exit %d: %s%s", code, out, errOut)
	}
	if !strings.Contains(out, "there is no folder at /no/such/folder") {
		t.Fatalf("the reason was not shown: %q", out)
	}
}

func TestNoAnswerChangesNothing(t *testing.T) {
	f := newFx(t)
	before := f.tree()
	code, _, errOut := f.run(f.newOpts(func(o *Options) { o.Projects = "" }), "")
	if code != 1 || !strings.Contains(errOut, "needs an answer") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if f.tree() != before {
		t.Fatal("a run with no answer wrote something")
	}
}

func TestNoAgentFoundSaysHowToInstallAndStops(t *testing.T) {
	f := newFx(t)
	for _, name := range []string{"bob", "claude-agent-acp", "omp"} {
		if err := os.Remove(filepath.Join(f.bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	code, out, errOut := f.run(f.newOpts(func(o *Options) { o.Agents = nil }), "")
	if code != 1 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out, "npm install -g @ibm/bob@2.0.9") || !strings.Contains(errOut, "No agent is installed") {
		t.Fatalf("out %q err %q", out, errOut)
	}
}

func TestProgramInsideTheProjectsFolderIsRefused(t *testing.T) {
	f := newFx(t)
	inside := filepath.Join(f.projects, "tools")
	writeFile(t, filepath.Join(inside, "bob"), "not a script\n", 0o755)
	f.env.LookPath = func(name string) (string, error) {
		if name == "bob" {
			return filepath.Join(inside, "bob"), nil
		}
		p := filepath.Join(f.bin, name)
		if executable(p) {
			return p, nil
		}
		return "", fmt.Errorf("%s: not found", name)
	}
	before := f.tree()
	code, _, errOut := f.run(f.newOpts(), "")
	if code != 1 || !strings.Contains(errOut, "inside the project folder") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if f.tree() != before {
		t.Fatal("a refused setup wrote something")
	}
}

func TestPersonalFilesNextToAnOmpAreRefused(t *testing.T) {
	f := newFx(t)
	bin := filepath.Join(f.home, "Developer", "omp", "bin")
	writeFile(t, filepath.Join(bin, "omp"), "#!/bin/sh\nexit 0\n", 0o755)
	writeFile(t, filepath.Join(bin, ".env"), "X=1\n", 0o600)
	g := guard{home: f.home, roots: []string{f.projects}, state: f.state}
	_, err := allowReadFor([]string{filepath.Join(bin, "omp")}, g)
	if err == nil || !strings.Contains(err.Error(), ".env") {
		t.Fatalf("expected a refusal naming the personal file, got %v", err)
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	f := newFx(t)
	before := f.tree()
	code, out, _ := f.run(f.newOpts(func(o *Options) { o.DryRun = true }), "")
	if code != 0 || !strings.Contains(out, "Dry run: nothing was written.") {
		t.Fatalf("exit %d out %q", code, out)
	}
	if !strings.Contains(out, "version") {
		t.Fatalf("the new file was not shown: %q", out)
	}
	if f.tree() != before {
		t.Fatal("a dry run wrote something")
	}
}

func TestDeclinedQuestionChangesNothing(t *testing.T) {
	f := newFx(t)
	before := f.tree()
	code, _, errOut := f.run(f.newOpts(func(o *Options) { o.Yes = false }), "\n\nn\n")
	if code != 1 || !strings.Contains(errOut, "Not changed") {
		t.Fatalf("exit %d err %q", code, errOut)
	}
	if f.tree() != before {
		t.Fatal("a declined setup wrote something")
	}
}

func TestLoginItemIsWrittenOnlyOnYes(t *testing.T) {
	f := newFx(t)
	plist := loginAgentPath(f.home)
	if code, _, errOut := f.run(f.newOpts(), ""); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if _, err := os.Stat(plist); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a login item was written without a yes: %v", err)
	}

	g := newFx(t)
	code, out, errOut := g.run(g.newOpts(func(o *Options) { o.LoginItem = "yes" }), "")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	data, err := os.ReadFile(loginAgentPath(g.home))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "<string>--config</string>") || !strings.Contains(string(data), g.cfg) {
		t.Fatalf("the login item does not name the config: %s", data)
	}
	if !strings.Contains(out, "launchctl bootstrap gui/") || !strings.Contains(out, "did not run it") {
		t.Fatalf("the launchctl line is missing or says it ran: %q", out)
	}
}

// --- an old file --------------------------------------------------------------------------------

func TestOldFileIsConvertedAndKeptAsABackup(t *testing.T) {
	f := newFx(t)
	old := f.writeOld()
	code, out, errOut := f.run(f.newOpts(func(o *Options) { o.Agents = nil }), "")
	if code != 0 {
		t.Fatalf("exit %d: %s%s", code, out, errOut)
	}
	cfg := mustLoad(t, f.cfg)
	if cfg.Runners[0].Command[0] != filepath.Join(f.bin, "bob") {
		t.Fatalf("the agent changed: %v", cfg.Runners[0].Command)
	}
	backups, _ := filepath.Glob(f.cfg + ".backup-*")
	if len(backups) != 1 {
		t.Fatalf("backups %v", backups)
	}
	kept, _ := os.ReadFile(backups[0])
	if !bytes.Equal(kept, old) {
		t.Fatal("the backup is not the old file")
	}
	if _, err := os.Stat(filepath.Join(f.state, "devices.json")); err != nil {
		t.Fatalf("the converted devices were not written: %v", err)
	}
	if !strings.Contains(out, "The old file is kept at") {
		t.Fatalf("output %q", out)
	}
}

// An address while converting a file with no proxy is refused. The person must read why and what to
// do, not a line that looks like one more note.
func TestAddressOnAnOldFileWithNoProxySaysWhatToDo(t *testing.T) {
	f := newFx(t)
	old := f.writeOld()
	before := f.tree()
	code, out, errOut := f.run(f.newOpts(func(o *Options) {
		o.Agents = nil
		o.Address = "gateway.example.com:8443"
	}), "")
	if code != 1 {
		t.Fatalf("exit %d: %s%s", code, out, errOut)
	}
	for _, want := range []string{"cannot convert this file", "Nothing was changed", "trustProxy", "Run setup without --address"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr does not say %q: %q", want, errOut)
		}
	}
	now, err := os.ReadFile(f.cfg)
	if err != nil || !bytes.Equal(now, old) || f.tree() != before {
		t.Fatal("the refused run changed something")
	}
}

// failAt makes the write at one step fail.
func failAt(step string) func(string) error {
	return func(s string) error {
		if s == step {
			return errors.New("injected failure")
		}
		return nil
	}
}

// TestFailureAtEachWriteLeavesEverythingAsItWas stops a conversion at each write and checks that the
// old file is unchanged and that no file, folder or backup of the run is left behind.
func TestFailureAtEachWriteLeavesEverythingAsItWas(t *testing.T) {
	for _, step := range []string{stepBackup, stepDevices, stepPrograms, stepLogin, stepConfig} {
		t.Run(step, func(t *testing.T) {
			f := newFx(t)
			old := f.writeOld()
			before := f.tree()
			o := f.newOpts(func(o *Options) {
				o.Agents = nil
				o.LoginItem = "yes"
				o.Fault = failAt(step)
			})
			code, _, errOut := f.run(o, "")
			if code != 1 || !strings.Contains(errOut, step) {
				t.Fatalf("exit %d, stderr %q: the failure at %s was not reported", code, errOut, step)
			}
			now, err := os.ReadFile(f.cfg)
			if err != nil || !bytes.Equal(now, old) {
				t.Fatal("the old config was changed")
			}
			mustLoad(t, f.cfg)
			if f.tree() != before {
				t.Fatalf("the run left something behind:\nbefore:\n%s\nafter:\n%s", before, f.tree())
			}
		})
	}
}

// TestCommitFailureAtEveryStepOfAFullWrite does the same for a plan with every kind of write: an old
// file to back up, devices, programs, the model settings, a login item and the config. The files the
// plan replaces must come back as they were.
func TestCommitFailureAtEveryStepOfAFullWrite(t *testing.T) {
	steps := []string{stepBackup, stepDevices, stepPrograms, stepModel, stepLogin, stepConfig}
	for _, step := range steps {
		t.Run(step, func(t *testing.T) {
			f := newFx(t)
			old := f.writeOld()
			// Something the run replaces: an earlier devices file and an earlier programs file.
			writeFile(t, filepath.Join(f.state, "devices.json"), "{}\n", 0o600)
			writeFile(t, filepath.Join(f.state, "programs.json"), "{\"version\":1,\"programs\":{}}\n", 0o600)
			before := f.tree()
			settings := ompmodel.Settings{BaseURL: "http://localhost:8000/v1", Models: []string{"m"}, Default: "m"}
			p := plan{
				target: f.cfg, oldBytes: old, mode: 0o600, newConfig: []byte("{\"version\":2}\n"),
				stateDir: f.state, devices: []byte("{\"version\":1,\"devices\":[]}\n"),
				programs: []byte("{\"version\":1,\"programs\":{}}\n"), settings: &settings,
				loginPath: loginAgentPath(f.home), loginText: []byte("<plist/>\n"), logDir: filepath.Join(f.state, "logs"),
			}
			if _, err := commit(p, fixedNow, failAt(step)); err == nil {
				t.Fatalf("the failure at %s was not reported", step)
			}
			if f.tree() != before {
				t.Fatalf("the run left something behind:\nbefore:\n%s\nafter:\n%s", before, f.tree())
			}
		})
	}
	t.Run("nothing fails", func(t *testing.T) {
		f := newFx(t)
		old := f.writeOld()
		settings := ompmodel.Settings{BaseURL: "http://localhost:8000/v1", Models: []string{"m"}, Default: "m"}
		p := plan{
			target: f.cfg, oldBytes: old, mode: 0o600, newConfig: []byte("{\"version\":2}\n"),
			stateDir: f.state, devices: []byte("{\"version\":1,\"devices\":[]}\n"),
			programs: []byte("{\"version\":1,\"programs\":{}}\n"), settings: &settings,
			loginPath: loginAgentPath(f.home), loginText: []byte("<plist/>\n"), logDir: filepath.Join(f.state, "logs"),
		}
		backup, err := commit(p, fixedNow, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(backup); err != nil {
			t.Fatalf("the backup is missing: %v", err)
		}
		for _, path := range []string{filepath.Join(f.state, "devices.json"), filepath.Join(f.state, "programs.json"), loginAgentPath(f.home), filepath.Join(ompmodel.Dir(f.state), ompmodel.ModelsFile)} {
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("%s was not written: %v", path, err)
			}
		}
		if got, _ := os.ReadFile(f.cfg); string(got) != "{\"version\":2}\n" {
			t.Fatal("the config was not replaced")
		}
	})
}

// TestRerunAfterACrashBetweenWrites: a crash after the devices file was written leaves the old config
// and a devices list that repeats its tokens. Setup must still convert it.
func TestRerunAfterACrashBetweenWrites(t *testing.T) {
	f := newFx(t)
	f.writeOld()
	convertedDevices := "{\"version\":1,\"devices\":[{\"id\":\"phone-old\",\"identity\":\"owner\",\"sha256\":\"" +
		zeroHash + "\",\"scope\":\"full\",\"created\":\"2026-12-27T09:00:00Z\"}]}\n"
	writeFile(t, filepath.Join(f.state, "devices.json"), convertedDevices, 0o600)
	code, out, errOut := f.run(f.newOpts(func(o *Options) { o.Agents = nil }), "")
	if code != 0 {
		t.Fatalf("exit %d: %s%s", code, out, errOut)
	}
	cfg := mustLoad(t, f.cfg)
	if len(cfg.Tokens) != 1 {
		t.Fatalf("tokens %+v: the repeated device must be kept once", cfg.Tokens)
	}
}

// --- doctor --------------------------------------------------------------------------------------

// runningFixture makes the gateway look running from this state folder, with its pid file older
// than the config.
func (f *fx) runningFixture(t *testing.T) {
	t.Helper()
	writeFile(t, filepath.Join(f.state, pidFileName), fmt.Sprintf("%d\n", os.Getpid()), 0o600)
	past := fixedNow.Add(-time.Hour)
	if err := os.Chtimes(f.cfg, past, past); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(f.state, pidFileName), fixedNow, fixedNow); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorPassesOnAHealthySetup(t *testing.T) {
	f := newFx(t)
	if code, _, errOut := f.run(f.newOpts(), ""); code != 0 {
		t.Fatalf("setup exit %d: %s", code, errOut)
	}
	writeFile(t, filepath.Join(f.state, "devices.json"), `{"version":1,"devices":[`+
		`{"id":"phone-ok-1234","identity":"owner","sha256":"`+strings.Repeat("4", 64)+`","scope":"full","name":"Phone","created":"2026-12-20T10:00:00Z"}]}`+"\n", 0o600)
	db := openStore(t, f.state)
	if err := db.EnrolDeviceKey(context.Background(), "phone-ok-1234", []byte("spki-test"), "2026-12-20T10:00:00Z"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	f.runningFixture(t)
	var out bytes.Buffer
	if code := Doctor(f.env, f.cfg, &out); code != 0 || !strings.Contains(out.String(), "All checks passed.") {
		t.Fatalf("exit %d\n%s", code, out.String())
	}
}

func TestDoctorNamesEachFaultInOneLine(t *testing.T) {
	f := newFx(t)
	if code, _, errOut := f.run(f.newOpts(), ""); code != 0 {
		t.Fatalf("setup exit %d: %s", code, errOut)
	}
	if err := os.Remove(filepath.Join(f.bin, "bob")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := Doctor(f.env, f.cfg, &out); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out.String(), "FAULT  Agent bob: its program is missing at") {
		t.Fatalf("the missing program was not named:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "npm install -g @ibm/bob@2.0.9") {
		t.Fatalf("the fix was not named:\n%s", out.String())
	}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if strings.Contains(line, "test-token-not-real") || strings.Contains(line, zeroHash) {
			t.Fatalf("a secret or a hash was printed: %q", line)
		}
	}
}

// TestDoctorModelServerDownSaysWhatToDo: a model server that does not answer is one fault line, with
// the fix in the same line and no doubled punctuation.
func TestDoctorModelServerDownSaysWhatToDo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"model-a"}]}`)
	}))
	f := newFx(t)
	code, _, errOut := f.run(f.newOpts(func(o *Options) {
		o.Agents = []string{"assistant"}
		o.ClaudeSecrets = ""
		o.ModelURL = srv.URL + "/v1"
	}), "")
	if code != 0 {
		t.Fatalf("setup exit %d: %s", code, errOut)
	}
	srv.Close()
	var out bytes.Buffer
	Doctor(f.env, f.cfg, &out)
	var line string
	for _, l := range strings.Split(out.String(), "\n") {
		if strings.Contains(l, "model server at") {
			line = l
		}
	}
	if !strings.HasPrefix(line, "FAULT  The model server at") || !strings.Contains(line, "Start the server, then run doctor again") {
		t.Fatalf("the fault line is %q", line)
	}
	if strings.Contains(line, "..") || strings.Contains(line, ").") && !strings.Contains(line, "). ") {
		t.Fatalf("punctuation is wrong: %q", line)
	}
}

func TestDoctorSaysOldFormatAndNotRunning(t *testing.T) {
	f := newFx(t)
	f.writeOld()
	var out bytes.Buffer
	code := Doctor(f.env, f.cfg, &out)
	if code != 1 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out.String(), "FAULT  The config is in the old format") {
		t.Fatalf("old format not named:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "The config loads") {
		t.Fatalf("the old file still loads and must be said so:\n%s", out.String())
	}
}

// A version 1 file whose default agent is the shell runner still loads; doctor says what is used
// instead (D-179).
func TestDoctorNotesAShellDefaultRunner(t *testing.T) {
	f := newFx(t)
	workspace := filepath.Join(f.projects, "assistant")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	omp := fmt.Sprintf(`{"command": [%q, "acp"], "envPassthrough": ["PATH"]}`, filepath.Join(f.bin, "omp"))
	writeFile(t, f.cfg, fmt.Sprintf(`{
  "listen": {"host": "127.0.0.1", "port": 8788},
  "tokens": [{"id": "phone", "identity": "owner", "sha256": %q}],
  "runners": {"assistant": %s, "assistant-shell": %s},
  "defaultRunner": "assistant-shell",
  "projects": {"roots": [%q]},
  "stateDir": %q,
  "runner": {"kind": "srt", "srt": %q, "allowedDomains": ["localhost"], "allowLocalBinding": true},
  "productivity": {"workspace": %q, "runner": "assistant", "shellRunner": "assistant-shell", "proxyPort": 8790,
    "timezone": "Europe/London", "workingHours": ["09:00", "17:00"], "earlyBefore": "08:00", "refreshSeconds": 900, "proposalRetentionDays": 7}
}`, strings.Repeat("1", 64), omp, omp, f.projects, f.state, filepath.Join(f.bin, "srt"), workspace), 0o600)
	var out bytes.Buffer
	Doctor(f.env, f.cfg, &out)
	if !strings.Contains(out.String(), "The config loads") || !strings.Contains(out.String(), `note   defaultRunner "assistant-shell"`) {
		t.Fatalf("the replaced default is not noted:\n%s", out.String())
	}
}

func TestDoctorReportsAGatewayStartedBeforeTheConfigChanged(t *testing.T) {
	f := newFx(t)
	if code, _, errOut := f.run(f.newOpts(), ""); code != 0 {
		t.Fatalf("setup exit %d: %s", code, errOut)
	}
	writeFile(t, filepath.Join(f.state, pidFileName), fmt.Sprintf("%d\n", os.Getpid()), 0o600)
	past := fixedNow.Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(f.state, pidFileName), past, past); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(f.cfg, fixedNow, fixedNow); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	Doctor(f.env, f.cfg, &out)
	if !strings.Contains(out.String(), "started before the config last changed") {
		t.Fatalf("restart not asked for:\n%s", out.String())
	}
}

// --- devices -------------------------------------------------------------------------------------

func TestDevicesRemoveAsksThenRemoves(t *testing.T) {
	f := newFx(t)
	if code, _, errOut := f.run(f.newOpts(), ""); code != 0 {
		t.Fatalf("setup exit %d: %s", code, errOut)
	}
	devs := `{"version":1,"devices":[` +
		`{"id":"phone-keep-1234","identity":"owner","sha256":"` + strings.Repeat("1", 64) + `","scope":"full","name":"Keep","created":"2026-12-20T10:00:00Z"},` +
		`{"id":"phone-gone-5678","identity":"owner","sha256":"` + strings.Repeat("2", 64) + `","scope":"full","name":"Gone","created":"2026-12-21T10:00:00Z"}]}`
	writeFile(t, filepath.Join(f.state, "devices.json"), devs, 0o600)

	var out, errOut bytes.Buffer
	if code := DevicesRemove(f.cfg, f.home, "phone-gone-5678", false, strings.NewReader("n\n"), &out, &errOut); code != 1 {
		t.Fatalf("a no answer must not remove: exit %d", code)
	}
	data, _ := os.ReadFile(filepath.Join(f.state, "devices.json"))
	if !strings.Contains(string(data), "phone-gone-5678") {
		t.Fatal("the phone was removed without a yes")
	}

	out.Reset()
	errOut.Reset()
	if code := DevicesRemove(f.cfg, f.home, "phone-gone-5678", false, strings.NewReader("yes\n"), &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	data, _ = os.ReadFile(filepath.Join(f.state, "devices.json"))
	if strings.Contains(string(data), "phone-gone-5678") || !strings.Contains(string(data), "phone-keep-1234") {
		t.Fatalf("devices.json after removal: %s", data)
	}
	if !strings.Contains(out.String(), "No gateway is running") {
		t.Fatalf("output %q", out.String())
	}
}

// openStore opens the gateway's database in a state folder, for a test that needs its rows.
func openStore(t *testing.T, state string) *store.Store {
	t.Helper()
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(state, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// TestDevicesRemoveDropsTheKeyAndPushTokenWhenStopped: with no gateway running, removing a phone
// revokes its signing key and drops its push token, the same as a running gateway does on reload.
func TestDevicesRemoveDropsTheKeyAndPushTokenWhenStopped(t *testing.T) {
	f := newFx(t)
	if code, _, errOut := f.run(f.newOpts(), ""); code != 0 {
		t.Fatalf("setup exit %d: %s", code, errOut)
	}
	writeFile(t, filepath.Join(f.state, "devices.json"), `{"version":1,"devices":[`+
		`{"id":"phone-gone-5678","identity":"owner","sha256":"`+strings.Repeat("2", 64)+`","scope":"full","name":"Gone","created":"2026-12-21T10:00:00Z"}]}`+"\n", 0o600)
	db := openStore(t, f.state)
	ctx := context.Background()
	if err := db.EnrolDeviceKey(ctx, "phone-gone-5678", []byte("spki-test"), "2026-12-21T10:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if err := db.SetPushToken(ctx, store.PushToken{Identity: "owner", Device: "phone-gone-5678", Token: strings.Repeat("a", 64), Environment: "sandbox", Updated: "2026-12-21T10:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	db.Close()

	var out, errOut bytes.Buffer
	if code := DevicesRemove(f.cfg, f.home, "phone-gone-5678", true, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	db = openStore(t, f.state)
	defer db.Close()
	keys, err := db.DeviceKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0].Revoked == "" {
		t.Fatalf("the key was not revoked: %+v %v", keys, err)
	}
	tokens, err := db.PushTokens(ctx, "owner")
	if err != nil || len(tokens) != 0 {
		t.Fatalf("the push token was not dropped: %+v %v", tokens, err)
	}
}

func TestDevicesListNeverPrintsAHash(t *testing.T) {
	f := newFx(t)
	if code, _, errOut := f.run(f.newOpts(), ""); code != 0 {
		t.Fatalf("setup exit %d: %s", code, errOut)
	}
	devs := `{"version":1,"devices":[{"id":"phone-x-1234","identity":"owner","sha256":"` + strings.Repeat("3", 64) + `","scope":"full","name":"X","created":"2026-12-20T10:00:00Z"}]}`
	writeFile(t, filepath.Join(f.state, "devices.json"), devs, 0o600)
	var out, errOut bytes.Buffer
	if code := DevicesList(f.cfg, f.home, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if strings.Contains(out.String(), strings.Repeat("3", 64)) || !strings.Contains(out.String(), "phone-x-1234") {
		t.Fatalf("output %q", out.String())
	}
}

// TestDoctorDoesNotMigrateTheDatabase: an older schema is read and left as it was, and the paired
// phone with a key is still seen.
func TestDoctorDoesNotMigrateTheDatabase(t *testing.T) {
	f := newFx(t)
	db := openStore(t, f.state)
	ctx := context.Background()
	if err := db.EnrolDeviceKey(ctx, "phone-old-9999", []byte("spki-test"), "2026-12-20T10:00:00Z"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	raw, err := sql.Open("sqlite", filepath.Join(f.state, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`PRAGMA user_version = 3`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	keyed := deviceKeyed(f.state)
	if !keyed["phone-old-9999"] {
		t.Fatalf("the key was not seen: %v", keyed)
	}
	raw, err = sql.Open("sqlite", filepath.Join(f.state, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var version int
	if err := raw.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 3 {
		t.Fatalf("doctor migrated the database: user_version is %d, want 3", version)
	}
}

// Older guides had people make the state folder by hand, open to others. The gateway then opens no
// pairing socket, so setup and doctor say so and give the command.
func TestAStateFolderOthersCanReadIsNamed(t *testing.T) {
	f := newFx(t)
	if err := os.MkdirAll(f.state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(f.state, 0o755); err != nil {
		t.Fatal(err)
	}
	f.writeOld()
	want := "chmod 700 " + f.state
	code, out, errOut := f.run(f.newOpts(func(o *Options) { o.Agents = nil }), "")
	if code != 0 || !strings.Contains(out, want) {
		t.Fatalf("conversion: exit %d: %s%s", code, out, errOut)
	}
	if _, out, _ = f.run(f.newOpts(), ""); !strings.Contains(out, want) {
		t.Fatalf("run again: %s", out)
	}
	var doc bytes.Buffer
	if code := Doctor(f.env, f.cfg, &doc); code != 1 || !strings.Contains(doc.String(), "FAULT  Other users can read the state folder") || !strings.Contains(doc.String(), want) {
		t.Fatalf("doctor: exit %d: %s", code, doc.String())
	}
	if err := os.Chmod(f.state, 0o700); err != nil {
		t.Fatal(err)
	}
	doc.Reset()
	Doctor(f.env, f.cfg, &doc)
	if strings.Contains(doc.String(), "chmod 700") {
		t.Fatalf("a private folder is still named: %s", doc.String())
	}
}

// The old guide put the config in ~/acpcode. A bare setup there must not pass it by in silence.
func TestANewConfigNamesTheOneTheOldGuideMade(t *testing.T) {
	f := newFx(t)
	elsewhere := filepath.Join(f.home, "acpcode", "config.json")
	writeFile(t, elsewhere, f.oldConfig(), 0o600)
	_, out, _ := f.run(f.newOpts(func(o *Options) { o.Config = ""; o.DryRun = true }), "")
	if !strings.Contains(out, "setup --config "+elsewhere) {
		t.Fatalf("the other config is not named: %s", out)
	}
	_, out, _ = f.run(f.newOpts(func(o *Options) { o.DryRun = true }), "") // --config given
	if strings.Contains(out, elsewhere) {
		t.Fatalf("named though --config was given: %s", out)
	}
}

// An agent set to run in a container by hand: setup finds the container tool and stores it, so that
// its own "run setup" refusal can be acted on.
func TestSetupFindsTheContainerToolForAContainerAgent(t *testing.T) {
	f := newFx(t)
	writeFile(t, filepath.Join(f.bin, "container"), "#!/bin/sh\nexit 0\n", 0o755)
	writeFile(t, f.cfg, fmt.Sprintf(`{"version":2,"projects":%q,"agents":{"bob":{"isolation":"container"}},"advanced":{"container":{"image":"localhost/acpcode-bob:2.0.9"}}}`, f.projects), 0o600)
	code, out, errOut := f.run(f.newOpts(func(o *Options) { o.Agents = nil; o.Projects = ""; o.ClaudeSecrets = "" }), "")
	if code != 0 {
		t.Fatalf("exit %d: %s%s", code, out, errOut)
	}
	programs, err := os.ReadFile(filepath.Join(f.state, "programs.json"))
	if err != nil || !strings.Contains(string(programs), `"container"`) {
		t.Fatalf("programs.json: %s %v", programs, err)
	}
	// With neither tool installed, the refusal says what to install.
	g := newFx(t)
	writeFile(t, g.cfg, fmt.Sprintf(`{"version":2,"projects":%q,"agents":{"bob":{"isolation":"container"}},"advanced":{"container":{"image":"localhost/acpcode-bob:2.0.9"}}}`, g.projects), 0o600)
	code, out, errOut = g.run(g.newOpts(func(o *Options) { o.Agents = nil; o.Projects = ""; o.ClaudeSecrets = "" }), "")
	if code != 1 || !strings.Contains(errOut, "podman") {
		t.Fatalf("exit %d: %s%s", code, out, errOut)
	}
}
