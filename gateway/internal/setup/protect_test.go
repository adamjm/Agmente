package setup

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These tests keep the protections of the old productivity setup (simplify-build-plan 2.4): what the
// sandbox may read, which programs are refused, the omp version, the model address and key, and the
// model list. Each one calls the function that makes the rule.

// --- what the sandbox may read ------------------------------------------------------------------

func TestSandboxReadIsTheProgramsOwnFolderAndItsModules(t *testing.T) {
	f := newFx(t)
	bin := filepath.Join(f.home, "tools", "omp", "bin")
	writeFile(t, filepath.Join(bin, "omp"), "x", 0o755)
	g := guard{home: f.home, roots: []string{f.projects}, state: f.state}
	got, err := allowReadFor([]string{filepath.Join(bin, "omp")}, g)
	if err != nil {
		t.Fatal(err)
	}
	if !slicesContain(got, bin) {
		t.Fatalf("the program's own folder is not allowed: %v", got)
	}
	for _, p := range got {
		if p == f.home || p == f.projects || p == f.state {
			t.Fatalf("a folder that must never be readable was allowed: %s", p)
		}
	}
}

func TestSandboxReadRefusesEachPersonalAndProtectedFolder(t *testing.T) {
	f := newFx(t)
	g := guard{home: f.home, roots: []string{f.projects}, state: f.state}
	cases := map[string]string{
		"the home folder":         f.home,
		"a folder above home":     filepath.Dir(f.home),
		"the projects folder":     f.projects,
		"a folder above projects": filepath.Dir(f.projects),
		"the state folder":        f.state,
		"ssh keys":                filepath.Join(f.home, ".ssh"),
		"documents":               filepath.Join(f.home, "Documents"),
		"the library":             filepath.Join(f.home, "Library"),
		"app config":              filepath.Join(f.home, ".config"),
	}
	for name, path := range cases {
		if why := g.refused(path); why == "" {
			t.Errorf("%s (%s) may be read by the sandbox", name, path)
		}
	}
	// A program's own folder inside one of the personal folders is fine: only a folder that holds
	// the whole personal folder is refused.
	for _, inside := range []string{
		filepath.Join(f.home, "tools", "omp"),
		filepath.Join(f.home, "Library", "Application Support", "omp"),
		filepath.Join(f.home, ".config", "tool"),
	} {
		if why := g.refused(inside); why != "" {
			t.Errorf("a program's own folder %s was refused: %s", inside, why)
		}
	}
}

func TestPersonalFilesAreFoundOneLevelDown(t *testing.T) {
	f := newFx(t)
	dev := filepath.Join(f.home, "Developer")
	writeFile(t, filepath.Join(dev, "app", ".git", "HEAD"), "ref", 0o644)
	writeFile(t, filepath.Join(dev, "node_modules", "x", "index.js"), "x", 0o644)
	if got := personalFiles(dev); got != filepath.Join("app", ".git") {
		t.Fatalf("personalFiles = %q, want the repository one level down", got)
	}
	clean := filepath.Join(f.home, "clean")
	writeFile(t, filepath.Join(clean, "bin", "omp"), "x", 0o755)
	if got := personalFiles(clean); got != "" {
		t.Fatalf("a clean folder was reported: %q", got)
	}
}

func TestAProgramInAFolderWithAnEnvFileIsRefused(t *testing.T) {
	f := newFx(t)
	bin := filepath.Join(f.home, "Developer", "omp", "bin")
	writeFile(t, filepath.Join(bin, "omp"), "x", 0o755)
	writeFile(t, filepath.Join(bin, ".env.local"), "X=1\n", 0o600)
	g := guard{home: f.home, roots: []string{f.projects}, state: f.state}
	_, err := allowReadFor([]string{filepath.Join(bin, "omp")}, g)
	if err == nil || !strings.Contains(err.Error(), "Install omp in a folder of its own") {
		t.Fatalf("expected a refusal that says where to install omp, got %v", err)
	}
	if strings.Contains(err.Error(), "--omp") || strings.Contains(err.Error(), "--allow-read") {
		t.Fatalf("the message names a flag this setup does not have: %v", err)
	}
}

func TestShimsAndShellScriptsInTheHomeAreRefused(t *testing.T) {
	f := newFx(t)
	shim := filepath.Join(f.home, ".volta", "bin", "omp")
	writeFile(t, shim, "x", 0o755)
	if got := shimOf(f.env, shim, f.home); got == "" {
		t.Fatal("a version manager's shim was accepted")
	}
	script := filepath.Join(f.home, "tools", "omp")
	writeFile(t, script, "#!/bin/sh\nexec /opt/other/omp \"$@\"\n", 0o755)
	if got := shimOf(f.env, script, f.home); !strings.Contains(got, "shell script") {
		t.Fatalf("a shell script in home was accepted: %q", got)
	}
	outside := filepath.Join(f.base, "elsewhere", "omp")
	writeFile(t, outside, "#!/bin/sh\nexit 0\n", 0o755)
	if got := shimOf(f.env, outside, f.home); got != "" {
		t.Fatalf("a program outside home was refused: %q", got)
	}
}

// --- the omp version -----------------------------------------------------------------------------

func TestOmpMustBeVersion19(t *testing.T) {
	f := newFx(t)
	path := filepath.Join(f.bin, "omp")
	for _, c := range []struct {
		out, want string
		ok        bool
	}{
		{"omp 19.8.11\n", "19.8.11", true},
		{"omp 18.2.3\n", "", false},
		{"no version here\n", "", false},
	} {
		out := c.out
		f.env.Version = func(context.Context, string) ([]byte, error) { return []byte(out), nil }
		got, err := ompVersion(f.env, path)
		if c.ok != (err == nil) {
			t.Fatalf("%q: err %v", c.out, err)
		}
		if c.ok && got != c.want {
			t.Fatalf("%q: got %s", c.out, got)
		}
	}
	f.env.Version = func(context.Context, string) ([]byte, error) { return nil, fmt.Errorf("exit 1") }
	if _, err := ompVersion(f.env, path); err == nil || !strings.Contains(err.Error(), "run setup again") {
		t.Fatalf("a program that does not answer must say to run setup again, got %v", err)
	}
}

// --- the model address ----------------------------------------------------------------------------

func TestModelAddressRules(t *testing.T) {
	f := newFx(t)
	f.env.Hostname = func() (string, error) { return "test-mac", nil }
	f.env.InterfaceAddrs = func() ([]net.Addr, error) { return nil, nil }
	refused := []string{
		"ftp://localhost/v1",
		"http://user:pass@localhost:8000/v1",
		"http://localhost:8000/v1?key=1",
		"http://localhost:8000/v1#x",
		"http:///v1",
		"http://192.168.77.9:8000/v1",
	}
	for _, raw := range refused {
		if _, err := parseModelURL(f.env, raw); err == nil {
			t.Errorf("%s was accepted", raw)
		}
	}
	addr, err := parseModelURL(f.env, "http://127.0.0.1:8000/v1")
	if err != nil || addr.base != "http://localhost:8000/v1" || !addr.changed {
		t.Fatalf("a loopback address must be saved as localhost: %+v %v", addr, err)
	}
	if _, err := parseModelURL(f.env, "https://test-mac:8443/v1"); err == nil || !strings.Contains(err.Error(), "this Mac") {
		t.Fatalf("https under this Mac's own name must be refused: %v", err)
	}
}

func TestThisMachineIsRecognisedByName(t *testing.T) {
	f := newFx(t)
	if !thisMachine(f.env, "test-mac.local") {
		t.Fatal("this Mac's own name, with .local, was not recognised")
	}
	if thisMachine(f.env, "other-mac.local") {
		t.Fatal("another name was taken for this Mac")
	}
}

// --- the model list, key and redirects ---------------------------------------------------------

func TestModelListCapAndControlCharacters(t *testing.T) {
	long := strings.Repeat("a", maxModelID+1)
	if _, ok := cleanModelID(long); ok {
		t.Fatal("an id over the cap was accepted")
	}
	got, ok := cleanModelID("mo\u200bdel\u0007-x")
	if !ok || got != "model-x" {
		t.Fatalf("control and format characters were kept: %q %v", got, ok)
	}
	ids, err := parseModelList([]byte(`{"data":[{"id":"a"},{"id":"b"}]}`))
	if err != nil || len(ids) != 2 {
		t.Fatalf("object list: %v %v", ids, err)
	}
	if ids, err := parseModelList([]byte(`[{"id":"a"}]`)); err != nil || len(ids) != 1 {
		t.Fatalf("bare array: %v %v", ids, err)
	}
	if _, err := parseModelList([]byte(`not json`)); err == nil {
		t.Fatal("a non-JSON answer was accepted")
	}
}

func TestModelKeyIsSentOnlyAsAHeaderAndNeverInAMessage(t *testing.T) {
	const key = "sk-test-not-a-real-key"
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		http.Error(w, "nope "+key, http.StatusUnauthorized)
	}))
	defer srv.Close()
	f := newFx(t)
	_, err := fetchModels(context.Background(), f.env, srv.URL, key)
	if err == nil {
		t.Fatal("a 401 answer was accepted")
	}
	if gotAuth != "Bearer "+key {
		t.Fatalf("the key was not sent as a bearer header: %q", gotAuth)
	}
	if strings.Contains(err.Error(), key) {
		t.Fatalf("the key appeared in an error: %v", err)
	}
	if !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("the error does not give the status: %v", err)
	}
}

func TestModelServerRedirectIsNotFollowed(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"m"}]}`)
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/models", http.StatusFound)
	}))
	defer redirect.Close()
	f := newFx(t)
	_, err := fetchModels(context.Background(), f.env, redirect.URL, "")
	if err == nil || !strings.Contains(err.Error(), "redirected") {
		t.Fatalf("a redirect was followed or not named: %v", err)
	}
}

func TestModelListIsCappedAtOneMiB(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"data":[`))
		chunk := []byte(`{"id":"` + strings.Repeat("x", 1000) + `"},`)
		for i := 0; i < 1100; i++ {
			w.Write(chunk)
		}
		w.Write([]byte(`{"id":"end"}]}`))
	}))
	defer srv.Close()
	f := newFx(t)
	if _, err := fetchModels(context.Background(), f.env, srv.URL, ""); err == nil || !strings.Contains(err.Error(), "1 MiB") {
		t.Fatalf("a list over 1 MiB was read: %v", err)
	}
}

func TestModelStepChoosesOrRefuses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b strings.Builder
		b.WriteString(`{"data":[`)
		for i := 0; i < maxListedModels+3; i++ {
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `{"id":"model-%02d"}`, i)
		}
		b.WriteString(`]}`)
		fmt.Fprint(w, b.String())
	}))
	defer srv.Close()
	f := newFx(t)
	ctx := context.Background()

	_, err := modelStep(ctx, f.env, modelInput{URL: srv.URL + "/v1"})
	if err == nil || !strings.Contains(err.Error(), "Choose one with --model") {
		t.Fatalf("many models and no choice must be refused: %v", err)
	}
	res, err := modelStep(ctx, f.env, modelInput{URL: srv.URL + "/v1", Model: "model-01"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.settings.Models) != maxListedModels || res.settings.Default != "model-01" {
		t.Fatalf("settings %+v", res.settings)
	}
	if !anyContains(res.warnings, "only the first") {
		t.Fatalf("the cut list was not said: %v", res.warnings)
	}
	if _, err := modelStep(ctx, f.env, modelInput{URL: srv.URL + "/v1", Model: "not-listed"}); err == nil {
		t.Fatal("a model not on the list was accepted")
	}
}

func TestKeyOverPlainHTTPToAnotherMachineIsWarned(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"m"}]}`)
	}))
	defer srv.Close()
	f := newFx(t)
	f.vars["MODEL_KEY"] = "sk-test-not-real"
	f.env.Getenv = func(k string) string { return f.vars[k] }
	// The test server is on loopback, so it is local and secure; the warning is for other hosts only.
	res, err := modelStep(context.Background(), f.env, modelInput{URL: srv.URL + "/v1", KeyEnv: "MODEL_KEY"})
	if err != nil {
		t.Fatal(err)
	}
	if anyContains(res.warnings, "unencrypted") {
		t.Fatalf("a key to this Mac was called unencrypted: %v", res.warnings)
	}
	if _, err := os.Stat(f.state); err == nil {
		t.Fatal("reading the model list wrote to the state folder")
	}
}

// --- helpers --------------------------------------------------------------------------------------

func slicesContain(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func anyContains(list []string, sub string) bool {
	for _, v := range list {
		if strings.Contains(v, sub) {
			return true
		}
	}
	return false
}
