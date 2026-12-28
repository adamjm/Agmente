package setup

// What the review of the first build of this package found, and the protections of the package it
// replaced that had no test here.

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"acpcode/gateway/internal/devices"
	"acpcode/gateway/internal/ompmodel"
	"acpcode/gateway/internal/store"
)

// enters is what a person types who presses Enter at every question.
var enters = strings.Repeat("\n", 30)

// again is setup run a second time with no answers given as flags, except --yes.
func (f *fx) again(extra ...func(*Options)) (int, string, string) {
	o := Options{Config: f.cfg, LoginItem: "no", Yes: true}
	for _, e := range extra {
		e(&o)
	}
	return f.run(o, enters)
}

// modelServer lists these models and remembers the last Authorization header.
func modelServer(t *testing.T, ids ...string) (string, *string) {
	t.Helper()
	auth := new(string)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*auth = r.Header.Get("Authorization")
		var items []string
		for _, id := range ids {
			items = append(items, `{"id":"`+id+`"}`)
		}
		_, _ = io.WriteString(w, `{"data":[`+strings.Join(items, ",")+`]}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v1", auth
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func must(t *testing.T, code int, out, errOut string) {
	t.Helper()
	if code != 0 {
		t.Fatalf("setup exit %d:\n%s\n%s", code, out, errOut)
	}
}

// refused checks a run that must change nothing and say a word the person can act on.
func (f *fx) refused(t *testing.T, o Options, input string, words ...string) string {
	t.Helper()
	before := f.tree()
	code, out, errOut := f.run(o, input)
	if code != 1 {
		t.Fatalf("exit %d, want 1:\n%s\n%s", code, out, errOut)
	}
	for _, w := range words {
		if !strings.Contains(errOut, w) {
			t.Fatalf("the refusal does not say %q: %q", w, errOut)
		}
	}
	if strings.Contains(out, "Written:") {
		t.Fatalf("a refused run reports a write: %q", out)
	}
	if f.tree() != before {
		t.Fatalf("a refused run wrote something:\n%s\n---\n%s", before, f.tree())
	}
	return out
}

// An old file that cannot be converted must say why, ask nothing and write nothing.
func TestARefusedConversionSaysWhy(t *testing.T) {
	f := newFx(t)
	writeFile(t, f.cfg, strings.Replace(f.oldConfig(), `"kind":"srt"`, `"kind":"srt","weakerNetworkIsolation":true`, 1), 0o600)
	out := f.refused(t, f.newOpts(func(o *Options) { o.Agents = nil }), "", "weakerNetworkIsolation")
	if strings.Contains(out, "Setup will write") {
		t.Fatalf("a refused conversion went on to the write: %q", out)
	}
}

// --- running setup again ----------------------------------------------------------------------

// Run again with nothing changed, the file keeps everything a person put in it.
func TestRunAgainKeepsWhatTheFileHolds(t *testing.T) {
	f := newFx(t)
	more := filepath.Join(f.home, "More")
	state := filepath.Join(f.base, "elsewhere-state")
	mine := filepath.Join(f.bin, "mine")
	for _, d := range []string{more, state} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, mine, "#!/bin/sh\n", 0o755)
	writeFile(t, filepath.Join(state, "programs.json"), `{"version":1,"programs":{"srt":{"path":"`+
		filepath.Join(f.bin, "srt")+`"},"bob":{"path":"`+filepath.Join(f.bin, "bob")+`"}}}`, 0o600)
	writeFile(t, f.cfg, `{"version":2,"projects":"`+f.projects+`","address":"gw.example.com:8443",`+
		`"agents":{"mine":{"command":["`+mine+`","acp"],"hosts":["api.example.com"]},"bob":{"hosts":["extra.example.com"]}},`+
		`"advanced":{"stateDir":"`+state+`","moreProjects":["`+more+`"],"limits":{"idleSeconds":99},`+
		`"ports":{"listen":18788},"agents":{"bob":{"env":["EXTRA_VAR"]}}}}`, 0o600)
	before := mustLoad(t, f.cfg)

	code, out, errOut := f.again()
	must(t, code, out, errOut)
	after := mustLoad(t, f.cfg)
	if after.StateDir != before.StateDir || after.DefaultRunner != "mine" || after.ListenPort != 18788 ||
		after.Limits.IdleSeconds != 99 || len(after.Roots) != 2 || !after.TrustProxy {
		t.Fatalf("settings were lost:\n%s\n%s", read(t, f.cfg), out)
	}
	bob, _ := after.Agent("bob")
	if !strings.Contains(strings.Join(bob.AllowedDomains, " "), "extra.example.com") ||
		!strings.Contains(strings.Join(bob.EnvPassthrough, " "), "EXTRA_VAR") {
		t.Fatalf("bob lost its hosts or variables: %+v", bob)
	}
	if own, ok := after.Agent("mine"); !ok || own.Command[0] != mine {
		t.Fatalf("the person's own agent was lost: %s", read(t, f.cfg))
	}
	if _, err := os.Stat(f.state); err == nil {
		t.Fatal("setup made a second state folder beside the config")
	}
}

// Run again, the assistant keeps its server, its model, its key's name and its key file.
func TestRunAgainKeepsTheModelAndItsKey(t *testing.T) {
	f := newFx(t)
	url, auth := modelServer(t, "model-a", "model-b")
	keys := filepath.Join(f.base, "secrets", "keys.env")
	writeFile(t, keys, "OMP_MODEL_KEY=test-model-key-not-real\n", 0o600)
	code, out, errOut := f.run(f.newOpts(func(o *Options) {
		o.Agents, o.ModelURL, o.Model, o.ModelKeyEnv, o.KeyFile = []string{"assistant"}, url, "model-b", "OMP_MODEL_KEY", keys
	}), "")
	must(t, code, out, errOut)
	// The key file is where the key comes from when the shell does not have it.
	if *auth != "Bearer test-model-key-not-real" {
		t.Fatalf("the model list was read with %q, want the key of the file", *auth)
	}
	if strings.Contains(out+errOut+read(t, f.cfg), "test-model-key-not-real") {
		t.Fatal("the key was printed or written into the config")
	}
	first := read(t, f.cfg)

	code, out, errOut = f.again()
	must(t, code, out, errOut)
	s, ok, err := ompmodel.Load(f.state)
	if err != nil || !ok || s.KeyEnv != "OMP_MODEL_KEY" || s.Default != "model-b" || s.BaseURL != strings.Replace(url, "127.0.0.1", "localhost", 1) {
		t.Fatalf("the model settings changed: %+v %v %v", s, ok, err)
	}
	if got := read(t, f.cfg); got != first {
		t.Fatalf("a run with nothing to change changed the file:\n%s\n---\n%s", first, got)
	}
}

// A converted file has no model settings of setup's: the person's own settings in the assistant's
// folder stay as they are when setup runs again.
func TestRunAgainLeavesTheAssistantsOwnModelSettings(t *testing.T) {
	f := newFx(t)
	url, _ := modelServer(t, "model-a", "model-b")
	code, out, errOut := f.run(f.newOpts(func(o *Options) {
		o.Agents, o.ModelURL, o.Model = []string{"assistant"}, url, "model-a"
	}), "")
	must(t, code, out, errOut)
	if err := os.RemoveAll(ompmodel.Dir(f.state)); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = f.again()
	must(t, code, out, errOut)
	if _, ok, _ := ompmodel.Load(f.state); ok {
		t.Fatalf("setup wrote model settings nobody asked for:\n%s", out)
	}
}

// programs.json is the record of which program runs. A PATH that now finds another does not change it.
func TestRunAgainKeepsTheStoredPrograms(t *testing.T) {
	f := newFx(t)
	code, out, errOut := f.run(f.newOpts(), "")
	must(t, code, out, errOut)
	stored := read(t, filepath.Join(f.state, "programs.json"))
	other := filepath.Join(f.base, "other-bin")
	writeFile(t, filepath.Join(other, "bob"), "#!/bin/sh\nexit 0\n", 0o755)
	f.env.LookPath = func(name string) (string, error) {
		if name == "bob" {
			return filepath.Join(other, "bob"), nil
		}
		p := filepath.Join(f.bin, name)
		if !executable(p) {
			return "", os.ErrNotExist
		}
		return p, nil
	}
	code, out, errOut = f.again()
	must(t, code, out, errOut)
	if got := read(t, filepath.Join(f.state, "programs.json")); !strings.Contains(got, filepath.Join(f.bin, "bob")) {
		t.Fatalf("the stored program changed:\n%s\n---\n%s", stored, got)
	}
}

// Leaving an agent out keeps its program on file, so a run that stops half way leaves the old
// config able to start.
func TestProgramsAreNeverTakenAwayBeforeTheConfigChanges(t *testing.T) {
	f := newFx(t)
	code, out, errOut := f.run(f.newOpts(), "")
	must(t, code, out, errOut)
	old := read(t, f.cfg)
	code, out, errOut = f.run(f.newOpts(func(o *Options) { o.Agents = []string{"claude"} }), "")
	must(t, code, out, errOut)
	writeFile(t, f.cfg, old, 0o600) // as if the run had been killed before the config
	mustLoad(t, f.cfg)
}

// --- what the person sees before the question -------------------------------------------------

func TestTheNewFileIsShownBeforeTheQuestion(t *testing.T) {
	f := newFx(t)
	out := f.refused(t, f.newOpts(func(o *Options) { o.Yes = false }), "\n\nn\n", "chose not to")
	shown, asked := strings.Index(out, `"version": 2`), strings.Index(out, "Write these files?")
	if shown < 0 || asked < 0 || shown > asked {
		t.Fatalf("the new file was not shown before the question:\n%s", out)
	}
}

// --- two writers, and a file that changes -----------------------------------------------------

// reader answers the last question and, while it does, someone else writes the file.
type meanwhile struct {
	answer string
	do     func()
	done   bool
}

func (m *meanwhile) Read(p []byte) (int, error) {
	if m.done {
		return 0, io.EOF
	}
	m.done = true
	m.do()
	return copy(p, m.answer), nil
}

func TestAFileThatChangesWhileSetupAsksIsNotWritten(t *testing.T) {
	cases := []struct {
		name, path string
		old        bool
	}{
		{"the old config is edited", "config.json", true},
		{"another setup wrote the first config", "config.json", false},
		{"a phone is paired during a conversion", "state/devices.json", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFx(t)
			opts := f.newOpts(func(o *Options) { o.Yes = false })
			if c.old {
				f.writeOld()
				opts.Agents = nil
			}
			path := filepath.Join(f.cfgDir, filepath.FromSlash(c.path))
			theirs := f.oldConfig() + "\n"
			if c.path != "config.json" {
				data, err := devices.Encode([]devices.Device{{ID: "new-phone", Identity: "owner", SHA256: strings.Repeat("1", 64)}})
				if err != nil {
					t.Fatal(err)
				}
				theirs = string(data)
			}
			answer := "y\n"
			if !c.old {
				answer = "\n\ny\n" // Bob's key file, the address, then the question
			}
			in := &meanwhile{answer: answer, do: func() { writeFile(t, path, theirs, 0o600) }}
			var out, errOut bytes.Buffer
			code := Run(f.env, opts, in, &out, &errOut)
			if code != 1 || !strings.Contains(errOut.String(), "changed while setup was running") {
				t.Fatalf("exit %d: %s%s", code, out.String(), errOut.String())
			}
			if got := read(t, path); got != theirs {
				t.Fatalf("the other writer's file was replaced:\n%s", got)
			}
			if _, err := os.Stat(filepath.Join(f.state, "programs.json")); err == nil {
				t.Fatal("something was written all the same")
			}
		})
	}
}

// Writes take turns: while another writer holds the lock of the config's folder, setup waits.
func TestWritersTakeTurns(t *testing.T) {
	f := newFx(t)
	if err := os.MkdirAll(f.cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.Open(f.cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	// A shared lock: setup has to wait for it only if it asks for the lock alone, which is what keeps
	// two setups apart.
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_SH); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		code, _, _ := f.run(f.newOpts(), "")
		done <- code
	}()
	select {
	case code := <-done:
		t.Fatalf("setup wrote (exit %d) while another writer held the lock", code)
	case <-time.After(500 * time.Millisecond):
	}
	if _, err := os.Stat(f.cfg); err == nil {
		t.Fatal("the config was written under another writer's lock")
	}
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("setup never went on")
	}
}

func TestAConfigReachedThroughALinkWritesTheFileItself(t *testing.T) {
	f := newFx(t)
	real := filepath.Join(f.base, "dotfiles", "gateway.json")
	writeFile(t, real, f.oldConfig(), 0o600)
	if err := os.MkdirAll(f.cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, f.cfg); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := f.run(Options{Config: f.cfg, LoginItem: "no", Yes: true}, "")
	must(t, code, out, errOut)
	if info, err := os.Lstat(f.cfg); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link was replaced by a file: %v %v", info, err)
	}
	if !strings.Contains(read(t, real), `"version": 2`) {
		t.Fatal("the file behind the link was not converted")
	}
	backups, _ := filepath.Glob(real + ".backup-*")
	if len(backups) != 1 {
		t.Fatalf("the backup belongs beside the file: %v", backups)
	}
}

// --- folders --------------------------------------------------------------------------------

// A Mac does not tell Projects from PROJECTS, so neither may the checks.
func TestFoldersThatDifferOnlyInCase(t *testing.T) {
	f := newFx(t)
	upperHome := filepath.Join(f.base, "HOME")
	if _, err := os.Stat(upperHome); err != nil {
		t.Skip("this file system tells upper from lower case")
	}
	t.Setenv("HOME", f.home)
	f.refused(t, f.newOpts(func(o *Options) { o.Projects = upperHome }), "", "home folder")

	inside := filepath.Join(f.projects, "claude.env")
	writeFile(t, inside, "ANTHROPIC_AUTH_TOKEN=test-token-not-real\n", 0o600)
	f.refused(t, f.newOpts(func(o *Options) {
		o.ClaudeSecrets = filepath.Join(f.home, "PROJECTS", "claude.env")
	}), "", "inside your projects folder")
}

func TestAWorkspaceThatIsTheProjectsFolderIsRefused(t *testing.T) {
	f := newFx(t)
	url, _ := modelServer(t, "model-a")
	if err := os.MkdirAll(f.cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.projects, filepath.Join(f.projects, "workspace")); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := f.run(f.newOpts(func(o *Options) { o.Agents, o.ModelURL = []string{"assistant"}, url }), "")
	if code != 1 || !strings.Contains(errOut, "workspace") {
		t.Fatalf("exit %d: %s%s", code, out, errOut)
	}
	if _, err := os.Stat(f.cfg); err == nil {
		t.Fatal("the config was written all the same")
	}
}

// --- projects the gateway already holds -------------------------------------------------------

// The gateway will not start when a stored project names an agent, or a workspace, that the new
// file does not have. Setup says so before it writes.
func TestSetupRefusesAFileTheStoredProjectsCannotStartWith(t *testing.T) {
	cases := []struct {
		name, path, runner, kind, say string
		agents                        []string
	}{
		{name: "an agent in use is left out", path: "p1", runner: "claude", agents: []string{"bob"}, say: "claude"},
		{name: "a project at the workspace", path: "workspace", runner: "bob", agents: []string{"bob", "assistant"}, say: "workspace"},
		{name: "the workspace was elsewhere", path: "old-workspace", runner: "assistant", kind: store.KindProductivity,
			agents: []string{"bob", "assistant"}, say: "cannot move"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFx(t)
			url, _ := modelServer(t, "model-a")
			path := filepath.Join(f.projects, c.path)
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(f.state, 0o700); err != nil {
				t.Fatal(err)
			}
			db, err := store.Open(filepath.Join(f.state, "gateway.db"))
			if err != nil {
				t.Fatal(err)
			}
			err = db.CreateProject(context.Background(), store.Project{ID: "aaaaaaaaaaaa", Name: "p", Path: path,
				Runner: c.runner, Kind: c.kind, Created: fixedNow.Format(time.RFC3339)})
			if err != nil {
				t.Fatal(err)
			}
			db.Close()
			o := f.newOpts(func(o *Options) { o.Agents, o.ModelURL = c.agents, url })
			code, out, errOut := f.run(o, "")
			if code != 1 || !strings.Contains(errOut, c.say) {
				t.Fatalf("exit %d: %s%s", code, out, errOut)
			}
			if _, err := os.Stat(f.cfg); err == nil {
				t.Fatal("the config was written all the same")
			}
		})
	}
}

// --- the model server's name ------------------------------------------------------------------

// The config and the saved settings must name the same server: the sandbox opens the one in the
// config, and the agent calls the one in the settings.
func TestThisMacsOwnNameIsWrittenAsLocalhost(t *testing.T) {
	f := newFx(t)
	url, _ := modelServer(t, "model-a")
	port := url[strings.LastIndex(url, ":")+1 : strings.LastIndex(url, "/")]
	named := "http://test-mac.local:" + port + "/v1"
	f.env.HTTP = &http.Client{Timeout: 3 * time.Second}
	code, out, errOut := f.run(f.newOpts(func(o *Options) { o.Agents, o.ModelURL = []string{"assistant"}, named }), "")
	must(t, code, out, errOut)
	cfg := mustLoad(t, f.cfg)
	a, _ := cfg.Agent("assistant")
	s, _, _ := ompmodel.Load(f.state)
	if !strings.Contains(s.BaseURL, "localhost:"+port) || strings.Join(a.AllowedDomains, " ") != "localhost:"+port {
		t.Fatalf("the sandbox opens %v and the agent calls %s", a.AllowedDomains, s.BaseURL)
	}
}

// --- converting -------------------------------------------------------------------------------

// ownerConfig is a hand written old file with the assistant and a workspace of its own name, the
// shape of the owner's file: no model settings were ever saved by setup.
func (f *fx) ownerConfig(t *testing.T, workspace string) string {
	t.Helper()
	ws := filepath.Join(f.projects, workspace)
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	agent := `{"command":["` + filepath.Join(f.bin, "omp") + `","acp"],"envPassthrough":["PATH","OPENAI_API_KEY"]}`
	return `{"listen":{"host":"127.0.0.1","port":18788},` +
		`"tokens":[{"id":"phone-old","identity":"owner","sha256":"` + zeroHash + `"}],` +
		`"runners":{"omp":` + agent + `,"assistant":` + agent + `,"assistant-shell":` + agent + `},"defaultRunner":"omp",` +
		`"projects":{"roots":["` + f.projects + `"]},"stateDir":"` + f.state + `",` +
		`"runner":{"kind":"srt","srt":"` + filepath.Join(f.bin, "srt") + `","allowedDomains":["localhost","api.example.com"],"allowLocalBinding":true},` +
		`"productivity":{"workspace":"` + ws + `","runner":"assistant","shellRunner":"assistant-shell","proxyPort":18790,` +
		`"timezone":"Europe/London","workingHours":["09:00","17:00"],"earlyBefore":"08:00","refreshSeconds":900,"proposalRetentionDays":7}}`
}

func TestConvertingAHandWrittenAssistantAsksForItsModelServer(t *testing.T) {
	for _, ws := range []string{"workspace", "my-desk"} {
		t.Run(ws, func(t *testing.T) {
			f := newFx(t)
			writeFile(t, f.cfg, f.ownerConfig(t, ws), 0o600)
			before := mustLoad(t, f.cfg)
			code, out, errOut := f.run(Options{Config: f.cfg, LoginItem: "no"}, "http://127.0.0.1:18000/v1\ny\n")
			must(t, code, out, errOut)
			after := mustLoad(t, f.cfg)
			if after.Productivity == nil || after.Productivity.Workspace != before.Productivity.Workspace ||
				len(after.Tokens) != 1 || after.DefaultRunner != "omp" || len(after.Runners) != 3 {
				t.Fatalf("not the same gateway:\n%s", read(t, f.cfg))
			}
			if strings.Contains(out, "Address phones will use") || strings.Contains(out, "address your phone") {
				t.Fatalf("an address was asked for, and only refusing it could follow:\n%s", out)
			}
			if _, ok, _ := ompmodel.Load(f.state); ok {
				t.Fatal("a conversion wrote model settings over the person's own")
			}
			shown, asked := strings.Index(out, `"version": 2`), strings.Index(out, "Write these files?")
			if shown < 0 || shown > asked {
				t.Fatalf("the new file was not shown before the question:\n%s", out)
			}
		})
	}
}

func TestConversionTakesTheModelAddressFromTheFlag(t *testing.T) {
	f := newFx(t)
	writeFile(t, f.cfg, f.ownerConfig(t, "workspace"), 0o600)
	code, out, errOut := f.run(Options{Config: f.cfg, LoginItem: "no", Yes: true, ModelURL: "http://localhost:18000/v1",
		Agents: []string{"bob"}}, "")
	must(t, code, out, errOut)
	if !strings.Contains(out, "--agents") {
		t.Fatalf("a flag was ignored without a word:\n%s", out)
	}
}

// --- keys at login ----------------------------------------------------------------------------

func TestBobsKeyFileAndTheNoteAboutLogin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("login items are set up on macOS only")
	}
	f := newFx(t)
	login := func(o *Options) { o.Agents, o.LoginItem = []string{"bob"}, "yes" }
	code, out, errOut := f.run(f.newOpts(login), "")
	must(t, code, out, errOut)
	if !strings.Contains(out, "BOB_API_KEY") || !strings.Contains(out, "--bob-secrets") {
		t.Fatalf("nothing says Bob will have no key at login:\n%s", out)
	}
	keys := filepath.Join(f.base, "secrets", "bob.env")
	writeFile(t, keys, "BOB_API_KEY=test-bob-key-not-real\n", 0o600)
	code, out, errOut = f.run(f.newOpts(login, func(o *Options) { o.BobSecrets = keys }), "")
	must(t, code, out, errOut)
	if strings.Contains(out, "--bob-secrets") || strings.Contains(out+read(t, f.cfg), "test-bob-key-not-real") {
		t.Fatalf("the note stays, or the key shows:\n%s", out)
	}
	bob, _ := mustLoad(t, f.cfg).Agent("bob")
	if bob.SecretsFile != keys {
		t.Fatalf("bob's secrets file = %q", bob.SecretsFile)
	}
}

// A login item somebody else wrote may do things setup cannot see, such as loading a file of keys.
func TestALoginItemSetupDidNotWriteIsKept(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("login items are set up on macOS only")
	}
	f := newFx(t)
	plist := loginAgentPath(f.home)
	const theirs = "<plist>set -a; . secrets.env; exec gateway</plist>\n"
	writeFile(t, plist, theirs, 0o644)
	f.writeOld()
	// Enter at the question keeps it, and so does --yes.
	code, out, errOut := f.run(Options{Config: f.cfg}, "\ny\n")
	must(t, code, out, errOut)
	if read(t, plist) != theirs {
		t.Fatalf("the login item was replaced:\n%s", out)
	}
	code, out, errOut = f.run(Options{Config: f.cfg, Yes: true, Agents: []string{"bob"}, Projects: f.projects}, enters)
	must(t, code, out, errOut)
	if read(t, plist) != theirs {
		t.Fatalf("--yes replaced the login item:\n%s", out)
	}
	// Asked for, it is replaced and the old one kept.
	code, out, errOut = f.again(func(o *Options) { o.LoginItem = "yes" })
	must(t, code, out, errOut)
	backups, _ := filepath.Glob(plist + ".backup-*")
	if len(backups) != 1 || read(t, backups[0]) != theirs || read(t, plist) == theirs {
		t.Fatalf("replaced without a copy: %v\n%s", backups, out)
	}
}

func TestTheLoginItemsProgram(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("login items are set up on macOS only")
	}
	login := func(o *Options) { o.LoginItem = "yes" }
	f := newFx(t)
	code, out, errOut := f.run(f.newOpts(login), "")
	must(t, code, out, errOut)
	if !strings.Contains(out, "temporary") {
		t.Fatalf("a program in a temporary folder gets a login item without a word:\n%s", out)
	}
	f = newFx(t)
	inside := filepath.Join(f.projects, "repo", "acpcode-gateway")
	writeFile(t, inside, "#!/bin/sh\n", 0o755)
	f.env.Executable = func() (string, error) { return inside, nil }
	f.refused(t, f.newOpts(login), "", "projects folder")
}

// --- doctor -----------------------------------------------------------------------------------

func (f *fx) doctor() (int, string) {
	var out bytes.Buffer
	code := Doctor(f.env, f.cfg, &out)
	return code, out.String()
}

func TestDoctorNamesTheAssistantOnceAndCountsInWords(t *testing.T) {
	f := newFx(t)
	url, _ := modelServer(t, "model-a")
	code, out, errOut := f.run(f.newOpts(func(o *Options) { o.Agents, o.ModelURL = []string{"assistant"}, url }), "")
	must(t, code, out, errOut)
	_, got := f.doctor()
	if n := strings.Count(got, "Agent assistant"); n != 1 {
		t.Fatalf("the assistant is named %d times:\n%s", n, got)
	}
	if strings.Contains(got, "(s)") || !strings.Contains(got, "2 problems found") {
		t.Fatalf("the count does not read well:\n%s", got)
	}
	// The default place of the config needs no flag in what doctor tells the person to type.
	def := filepath.Join(f.home, ".acpcode", "config.json")
	if def != f.cfg || strings.Contains(got, "--config") {
		t.Fatalf("--config for the default file:\n%s", got)
	}
}

func TestDoctorOfAContainerAgentLooksForNoProgramOnThisMac(t *testing.T) {
	f := newFx(t)
	writeFile(t, filepath.Join(f.bin, "container"), "#!/bin/sh\n", 0o755)
	writeFile(t, filepath.Join(f.state, "programs.json"),
		`{"version":1,"programs":{"container":{"path":"`+filepath.Join(f.bin, "container")+`"}}}`, 0o600)
	writeFile(t, f.cfg, `{"version":2,"projects":"`+f.projects+`","agents":{"bob":{"isolation":"container"}},`+
		`"advanced":{"container":{"image":"localhost/bob:1"}}}`, 0o600)
	_, got := f.doctor()
	if strings.Contains(got, "program is missing") {
		t.Fatalf("a program inside the image is looked for on the Mac:\n%s", got)
	}
	// Setup keeps such an agent too, and needs neither Bob nor the sandbox on this Mac.
	f.env.LookPath = func(string) (string, error) { return "", os.ErrNotExist }
	code, out, errOut := f.again()
	must(t, code, out, errOut)
	b, _ := mustLoad(t, f.cfg).Agent("bob")
	if b.Image != "localhost/bob:1" {
		t.Fatalf("the container agent changed: %+v", b)
	}
}

func TestDoctorChecksThatTheAssistantCanReachItsModel(t *testing.T) {
	f := newFx(t)
	url, auth := modelServer(t, "model-a")
	keys := filepath.Join(f.base, "secrets", "keys.env")
	writeFile(t, keys, "OMP_MODEL_KEY=test-model-key-not-real\n", 0o600)
	code, out, errOut := f.run(f.newOpts(func(o *Options) {
		o.Agents, o.ModelURL, o.ModelKeyEnv, o.KeyFile = []string{"assistant"}, url, "OMP_MODEL_KEY", keys
	}), "")
	must(t, code, out, errOut)
	*auth = ""
	if _, got := f.doctor(); *auth != "Bearer test-model-key-not-real" || strings.Contains(got, "test-model-key-not-real") {
		t.Fatalf("doctor read the list with %q:\n%s", *auth, got)
	}
	// A hand edit of the server in the config, without the saved settings.
	writeFile(t, f.cfg, strings.Replace(read(t, f.cfg), strings.Replace(url, "127.0.0.1", "localhost", 1), "http://localhost:1/v1", 1), 0o600)
	if _, got := f.doctor(); !strings.Contains(got, "FAULT") || !strings.Contains(got, "localhost:1") {
		t.Fatalf("two different servers and no fault:\n%s", got)
	}
}

// Something the agent put in its home that stops the model settings (the old status named it).
func TestDoctorNamesWhatStopsTheModelSettings(t *testing.T) {
	f := newFx(t)
	url, _ := modelServer(t, "model-a")
	code, out, errOut := f.run(f.newOpts(func(o *Options) { o.Agents, o.ModelURL = []string{"assistant"}, url }), "")
	must(t, code, out, errOut)
	db, err := store.Open(filepath.Join(f.state, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	err = db.CreateProject(context.Background(), store.Project{ID: "bbbbbbbbbbbb", Name: "Productivity",
		Path: filepath.Join(f.projects, "workspace"), Runner: "assistant", Kind: store.KindProductivity, Created: fixedNow.Format(time.RFC3339)})
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	writeFile(t, filepath.Join(f.state, "homes", "bbbbbbbbbbbb", ".omp"), "a file where a folder belongs", 0o600)
	if _, got := f.doctor(); !strings.Contains(got, ".omp is not a folder") {
		t.Fatalf("doctor says nothing:\n%s", got)
	}
}

// --- devices ----------------------------------------------------------------------------------

// A gateway started before the config changed may hold the phone in its old config file.
func TestDevicesRemoveSaysWhenARestartIsNeeded(t *testing.T) {
	f := newFx(t)
	code, out, errOut := f.run(f.newOpts(), "")
	must(t, code, out, errOut)
	if err := devices.Add(f.state, devices.Device{ID: "phone-1", Identity: "owner", SHA256: strings.Repeat("2", 64), Name: "Phone"}); err != nil {
		t.Fatal(err)
	}
	// This test process is the running gateway: it ignores the signal it is sent.
	ignoreSIGHUP(t)
	pid := filepath.Join(f.state, "gateway.pid")
	writeFile(t, pid, itoa(os.Getpid())+"\n", 0o600)
	early := time.Now().Add(-time.Hour)
	if err := os.Chtimes(pid, early, early); err != nil {
		t.Fatal(err)
	}
	var o, e bytes.Buffer
	if code := DevicesRemove(f.cfg, f.home, "phone-1", true, strings.NewReader(""), &o, &e); code != 0 {
		t.Fatalf("exit %d: %s", code, e.String())
	}
	if !strings.Contains(o.String(), "Restart it") {
		t.Fatalf("no word of the restart it needs: %s", o.String())
	}
	if strings.Contains(e.String(), "{") {
		t.Fatalf("a log line in a person's terminal: %s", e.String())
	}
}

func ignoreSIGHUP(t *testing.T) {
	t.Helper()
	signal.Ignore(syscall.SIGHUP)
	t.Cleanup(func() { signal.Reset(syscall.SIGHUP) })
}

func itoa(n int) string { return strconv.Itoa(n) }

// A script that says --yes and gives no input runs on the values the file already holds.
func TestYesWithNoInputKeepsTheValuesOfTheFile(t *testing.T) {
	f := newFx(t)
	code, out, errOut := f.run(f.newOpts(), "")
	must(t, code, out, errOut)
	first := read(t, f.cfg)
	writeFile(t, filepath.Join(f.state, "gateway.pid"), itoa(os.Getpid())+"\n", 0o600)
	code, out, errOut = f.run(Options{Config: f.cfg, Yes: true, LoginItem: "no"}, "")
	must(t, code, out, errOut)
	if read(t, f.cfg) != first {
		t.Fatalf("the file changed:\n%s", read(t, f.cfg))
	}
	if backups, _ := filepath.Glob(f.cfg + ".backup-*"); len(backups) != 0 || !strings.Contains(out, "Nothing to change") ||
		strings.Contains(out, "old settings") || strings.Contains(out, "Written") {
		t.Fatalf("a run with nothing to change left %v:\n%s", backups, out)
	}
	// Without --yes nothing is taken for an answer.
	code, _, _ = f.run(Options{Config: f.cfg, LoginItem: "no"}, "")
	if code != 1 {
		t.Fatalf("exit %d: an unanswered question was guessed", code)
	}
}

// A login item that works is not swapped for one that starts a temporary program, unless asked.
func TestAGoodLoginItemIsNotReplacedByATemporaryProgram(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("login items are set up on macOS only")
	}
	f := newFx(t)
	plist := loginAgentPath(f.home)
	good := string(loginAgentText("/usr/local/bin/acpcode-gateway", f.cfg, filepath.Join(f.state, "logs"), "/usr/bin"))
	writeFile(t, plist, good, 0o644)
	code, out, errOut := f.run(f.newOpts(func(o *Options) { o.LoginItem = "" }), "")
	must(t, code, out, errOut)
	if read(t, plist) != good {
		t.Fatalf("the login item now starts a temporary program:\n%s", out)
	}
}

func TestTheModelNamesAreShownBeforeOneIsAskedFor(t *testing.T) {
	f := newFx(t)
	url, _ := modelServer(t, "model-a", "model-b")
	code, out, errOut := f.run(f.newOpts(func(o *Options) { o.Agents, o.ModelURL = []string{"assistant"}, url }), "model-b\n\n")
	must(t, code, out, errOut)
	if shown := strings.Index(out, `"model-b"`); shown < 0 || shown > strings.Index(out, "Which one") {
		t.Fatalf("the names are not shown before the question:\n%s", out)
	}
}

// A server that lists no model still works with --model (some list nothing).
func TestAServerThatListsNoModels(t *testing.T) {
	f := newFx(t)
	url, _ := modelServer(t)
	f.refused(t, f.newOpts(func(o *Options) { o.Agents, o.ModelURL = []string{"assistant"}, url }), "", "--model")
	code, out, errOut := f.run(f.newOpts(func(o *Options) { o.Agents, o.ModelURL, o.Model = []string{"assistant"}, url, "model-x" }), "")
	must(t, code, out, errOut)
}

// A new model with an unchanged config is still a change, and is still asked about.
func TestANewModelAloneIsAskedAbout(t *testing.T) {
	f := newFx(t)
	url, _ := modelServer(t, "model-a", "model-b")
	code, out, errOut := f.run(f.newOpts(func(o *Options) { o.Agents, o.ModelURL, o.Model = []string{"assistant"}, url, "model-a" }), "")
	must(t, code, out, errOut)
	f.refused(t, Options{Config: f.cfg, LoginItem: "no", Model: "model-b"}, "\n\n\n\n\nn\n", "chose not to")
}

// A person who pastes the key where its name belongs does not see it again, on screen or in a file.
func TestAKeyGivenAsTheNameIsNeverRepeated(t *testing.T) {
	const key = "sk-test-not-a-real-key"
	f := newFx(t)
	url, _ := modelServer(t, "model-a")
	out := f.refused(t, f.newOpts(func(o *Options) { o.Agents, o.ModelURL, o.ModelKeyEnv = []string{"assistant"}, url, key }),
		"", "--model-key-env")
	code, out2, errOut := f.run(f.newOpts(func(o *Options) { o.Agents = []string{"assistant"} }), url+"\n"+key+"\n\n\n\n")
	must(t, code, out2, errOut)
	if strings.Contains(out+out2+errOut+read(t, f.cfg), key) {
		t.Fatalf("the key was repeated:\n%s%s%s", out, out2, errOut)
	}
}

func TestAKeyFileWithoutTheKeyIsRefused(t *testing.T) {
	f := newFx(t)
	url, _ := modelServer(t, "model-a")
	keys := filepath.Join(f.base, "secrets", "keys.env")
	writeFile(t, keys, "OTHER=x\n", 0o600)
	f.refused(t, f.newOpts(func(o *Options) {
		o.Agents, o.ModelURL, o.ModelKeyEnv, o.KeyFile = []string{"assistant"}, url, "OMP_MODEL_KEY", keys
	}), "", "OMP_MODEL_KEY")
}

// A server that cannot be read, with no path in its address, most often lacks /v1.
func TestAnAddressWithNoPathSuggestsV1(t *testing.T) {
	f := newFx(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	code, out, errOut := f.run(f.newOpts(func(o *Options) { o.Agents, o.ModelURL = []string{"assistant"}, srv.URL }), "model-a\n\n")
	must(t, code, out, errOut)
	if !strings.Contains(out, "/v1") {
		t.Fatalf("nothing suggests /v1:\n%s", out)
	}
}

func TestFlagsForAnAgentNotChosenAreNamed(t *testing.T) {
	f := newFx(t)
	code, out, errOut := f.run(f.newOpts(func(o *Options) {
		o.Agents, o.ModelURL, o.Model = []string{"bob"}, "http://localhost:1/v1", "m"
	}), "")
	must(t, code, out, errOut)
	for _, flag := range []string{"--claude-secrets", "--model-url", "--model"} {
		if !strings.Contains(out, flag) {
			t.Errorf("%s was dropped without a word:\n%s", flag, out)
		}
	}
}

func TestReachesOpensOnlyTheNamedServer(t *testing.T) {
	cases := []struct {
		domain, base string
		want         bool
	}{
		{"localhost:8000", "http://localhost:8000/v1", true},
		{"localhost:8001", "http://localhost:8000/v1", false},
		{"model.example.com", "https://model.example.com/v1", true},
		{"model.example.com:443", "https://model.example.com/v1", true},
		{"*.example.com", "https://model.example.com/v1", true},
		{"*.example.com", "https://example.org/v1", false},
		{"other.example.com", "https://model.example.com/v1", false},
	}
	for _, c := range cases {
		if got := reaches([]string{c.domain}, c.base); got != c.want {
			t.Errorf("reaches(%q, %q) = %v", c.domain, c.base, got)
		}
	}
}

// The login item holds the paths as they are, whatever is in them, and no secret.
func TestTheLoginItemEscapesItsPaths(t *testing.T) {
	bin, cfg := `/Apps/a & b <c>/"gw"`, `/Users/o'neil/x]]>y/config.json`
	text := loginAgentText(bin, cfg, "/logs & more", "/p<1>:/p2")
	var values []string
	d := xml.NewDecoder(bytes.NewReader(text))
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("not XML: %v\n%s", err, text)
		}
		if s, ok := tok.(xml.CharData); ok {
			values = append(values, string(s))
		}
	}
	for _, want := range []string{bin, cfg, "/p<1>:/p2", "/logs & more/gateway.err.log"} {
		if !slices.Contains(values, want) {
			t.Errorf("%q is not in the file as it is", want)
		}
	}
}

// The short format is meant to be written by hand, and setup is what finds the programs for it. It
// must not ask for itself to have run first.
func TestSetupFinishesAFileWrittenByHand(t *testing.T) {
	f := newFx(t)
	writeFile(t, f.cfg, `{"version":2,"projects":"`+f.projects+`","agents":{"bob":{}}}`, 0o600)
	code, out, errOut := f.run(Options{Config: f.cfg, LoginItem: "no", Yes: true}, "")
	must(t, code, out, errOut)
	mustLoad(t, f.cfg)
}

// Setup is also how a broken setup is mended: a secrets file that moved is given again.
func TestSetupMendsASecretsFileThatMoved(t *testing.T) {
	f := newFx(t)
	code, out, errOut := f.run(f.newOpts(), "")
	must(t, code, out, errOut)
	old := filepath.Join(f.base, "secrets", "claude.env")
	moved := filepath.Join(f.base, "secrets", "claude-new.env")
	if err := os.Rename(old, moved); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = f.run(Options{Config: f.cfg, LoginItem: "no", Yes: true, ClaudeSecrets: moved}, "")
	must(t, code, out, errOut)
	mustLoad(t, f.cfg)
}

func TestAFileThatIsNotAConfigIsRefused(t *testing.T) {
	for _, text := range []string{`[]`, `"x"`, `null`, `{"version":3}`, `{"version":"2"}`, `{`} {
		f := newFx(t)
		writeFile(t, f.cfg, text, 0o600)
		out := f.refused(t, f.newOpts(), "")
		if strings.Contains(out, "Coding agents") {
			t.Errorf("%s: setup went on to ask", text)
		}
	}
}

// With a config file of another name, what doctor says to type names that file.
func TestDoctorNamesAConfigThatIsNotTheDefault(t *testing.T) {
	f := newFx(t)
	f.cfg = filepath.Join(f.cfgDir, "other.json")
	_, got := f.doctor()
	if !strings.Contains(got, "acpcode-gateway --config "+f.cfg+" setup") {
		t.Fatalf("the command to type does not name the file:\n%s", got)
	}
	writeFile(t, f.cfg, "{", 0o600)
	// Setup refuses a file it cannot read, so doctor must not suggest running it over this one.
	if _, got := f.doctor(); !strings.Contains(got, "move it away") {
		t.Fatalf("doctor suggests a command that would refuse:\n%s", got)
	}
}

// The login item's PATH is what `#!/usr/bin/env node` is looked up on, outside the sandbox. A folder
// an agent can write, or one that depends on where the program starts, must not be on it.
func TestTheLoginItemsPathHoldsNoFolderAnAgentCanWrite(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS only")
	}
	f := newFx(t)
	inside := filepath.Join(f.projects, "app", "node_modules", ".bin")
	f.vars["PATH"] = strings.Join([]string{inside, "node_modules/.bin", ".", "", "/usr/bin", f.state, f.bin}, ":")
	code, out, errOut := f.run(f.newOpts(func(o *Options) { o.LoginItem = "yes" }), "")
	must(t, code, out, errOut)
	text := read(t, loginAgentPath(f.home))
	if !strings.Contains(text, "<string>/usr/bin:"+f.bin+"</string>") {
		t.Fatalf("the PATH of the login item:\n%s", text)
	}
}

// Without the sandbox program nothing is written, and the person is told how to get it.
func TestNoSandboxProgramSaysHowToInstallIt(t *testing.T) {
	f := newFx(t)
	if err := os.Remove(filepath.Join(f.bin, "srt")); err != nil {
		t.Fatal(err)
	}
	f.refused(t, f.newOpts(), "", "npm install -g @anthropic-ai/sandbox-runtime")
}

func TestASecretsFileInsideTheProjectsIsRefused(t *testing.T) {
	f := newFx(t)
	inside := filepath.Join(f.projects, "claude.env")
	writeFile(t, inside, read(t, f.secrets), 0o600)
	f.refused(t, f.newOpts(func(o *Options) { o.ClaudeSecrets = inside }), "", "inside")
}

// The key is read to ask the server for its models, and is written nowhere and printed nowhere.
func TestTheModelKeyIsInNoFileAndNoOutput(t *testing.T) {
	const key = "model-key-value-not-real"
	f := newFx(t)
	url, sent := modelServer(t, "model-a")
	f.vars["OMP_MODEL_KEY"] = key
	code, out, errOut := f.run(f.newOpts(func(o *Options) {
		o.Agents, o.ModelURL, o.ModelKeyEnv = []string{"assistant"}, url, "OMP_MODEL_KEY"
	}), "")
	must(t, code, out, errOut)
	if got := *sent; got != "Bearer "+key {
		t.Fatalf("the server got %q", got)
	}
	_, doctor := f.doctor()
	if strings.Contains(out+errOut+doctor, key) {
		t.Fatal("the key was printed")
	}
	err := filepath.WalkDir(f.base, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && strings.Contains(read(t, p), key) {
			t.Errorf("the key is in %s", p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDoctorRefusesAnotherOmpVersion(t *testing.T) {
	f := newFx(t)
	url, _ := modelServer(t, "model-a")
	code, out, errOut := f.run(f.newOpts(func(o *Options) { o.Agents, o.ModelURL = []string{"assistant"}, url }), "")
	must(t, code, out, errOut)
	f.ompVersion = "omp 18.2.3"
	if code, got := f.doctor(); code != 1 || !strings.Contains(got, "version 19") {
		t.Fatalf("exit %d:\n%s", code, got)
	}
}

// A pid file left by a gateway that died is not a running gateway.
func TestADeadPidIsNotARunningGateway(t *testing.T) {
	f := newFx(t)
	cmd := exec.Command("/usr/bin/true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.state, "gateway.pid"), itoa(cmd.Process.Pid)+"\n", 0o600)
	if pid, running := RunningGateway(f.state); running {
		t.Fatalf("pid %d is taken for a running gateway", pid)
	}
}

func TestTheHomeIsRefusedInAnyCase(t *testing.T) {
	f := newFx(t)
	upper := filepath.Join(filepath.Dir(f.home), strings.ToUpper(filepath.Base(f.home)))
	if _, err := os.Stat(upper); err != nil {
		t.Skip("this file system tells cases apart")
	}
	g := guard{home: f.home, roots: []string{f.projects}, state: f.state}
	if g.refused(upper) == "" {
		t.Fatal("the home was allowed under another spelling")
	}
}
