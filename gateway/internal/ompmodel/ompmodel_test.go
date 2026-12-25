package ompmodel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func good() Settings {
	return Settings{BaseURL: "http://localhost:18000/v1", KeyEnv: "OMLX_API_KEY", Models: []string{"qwen"}, Default: "qwen"}
}

func TestRenderWithKeyEnvNamesVariableOnly(t *testing.T) {
	m, c, err := Render(good())
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Providers map[string]struct {
			BaseURL   string            `json:"baseUrl"`
			API       string            `json:"api"`
			APIKey    string            `json:"apiKey"`
			Auth      string            `json:"auth"`
			Discovery map[string]string `json:"discovery"`
			Models    []struct {
				ID    string   `json:"id"`
				Input []string `json:"input"`
			} `json:"models"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(m, &doc); err != nil {
		t.Fatalf("models.yml is not valid JSON/YAML: %v", err)
	}
	p := doc.Providers["workspace"]
	if p.BaseURL != good().BaseURL || p.API != "openai-completions" || p.APIKey != "OMLX_API_KEY" || p.Auth != "" {
		t.Fatalf("provider = %+v", p)
	}
	if p.Discovery["type"] != "openai-models-list" || len(p.Models) != 1 || p.Models[0].ID != "qwen" || p.Models[0].Input[0] != "text" {
		t.Fatalf("discovery or models = %+v", p)
	}
	var cfg struct {
		SetupVersion int               `json:"setupVersion"`
		ModelRoles   map[string]string `json:"modelRoles"`
	}
	if err := json.Unmarshal(c, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.SetupVersion != 2 || len(cfg.ModelRoles) != 6 {
		t.Fatalf("config = %+v", cfg)
	}
	for role, v := range cfg.ModelRoles {
		if v != "workspace/qwen" {
			t.Fatalf("role %s = %q", role, v)
		}
	}
	if strings.Contains(string(m)+string(c), "sk-") {
		t.Fatal("no key value may appear")
	}
}

func TestRenderWithoutKeyUsesAuthNone(t *testing.T) {
	s := good()
	s.KeyEnv = ""
	m, _, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(m), `"auth": "none"`) || strings.Contains(string(m), "apiKey") {
		t.Fatalf("models = %s", m)
	}
}

func TestRenderAddsDefaultFirstAndDedupes(t *testing.T) {
	s := Settings{BaseURL: "https://m.example/v1", KeyEnv: "", Models: []string{"a", "b", "a"}, Default: "b"}
	m, _, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	var doc modelsDoc
	if err := json.Unmarshal(m, &doc); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, x := range doc.Providers["workspace"].Models {
		ids = append(ids, x.ID)
	}
	if strings.Join(ids, ",") != "b,a" {
		t.Fatalf("ids = %v", ids)
	}
	s.Models = nil
	s.Default = "only"
	if _, _, err := Render(s); err != nil {
		t.Fatalf("default alone: %v", err)
	}
}

func TestValidateRefusesEachBadField(t *testing.T) {
	cases := map[string]func(*Settings){
		"ftp scheme":       func(s *Settings) { s.BaseURL = "ftp://h/v1" },
		"no host":          func(s *Settings) { s.BaseURL = "http:///v1" },
		"user info":        func(s *Settings) { s.BaseURL = "http://user:pw@h/v1" },
		"query":            func(s *Settings) { s.BaseURL = "http://h/v1?k=1" },
		"fragment":         func(s *Settings) { s.BaseURL = "http://h/v1#x" },
		"empty fragment":   func(s *Settings) { s.BaseURL = "http://h/v1#" },
		"space":            func(s *Settings) { s.BaseURL = "http://h /v1" },
		"control":          func(s *Settings) { s.BaseURL = "http://h/v1\n" },
		"empty url":        func(s *Settings) { s.BaseURL = "" },
		"lowercase env":    func(s *Settings) { s.KeyEnv = "omlx" },
		"env starts digit": func(s *Settings) { s.KeyEnv = "1KEY" },
		"env PATH":         func(s *Settings) { s.KeyEnv = "PATH" },
		"env HOME":         func(s *Settings) { s.KeyEnv = "HOME" },
		"empty default":    func(s *Settings) { s.Default = "" },
		"blank default":    func(s *Settings) { s.Default = "  " },
		"control in id":    func(s *Settings) { s.Default = "a\tb" },
		"long id":          func(s *Settings) { s.Default = strings.Repeat("x", 201) },
		"empty model":      func(s *Settings) { s.Models = []string{""} },
		"too many models": func(s *Settings) {
			for i := 0; i < 500; i++ {
				s.Models = append(s.Models, "m"+strings.Repeat("x", 3)+string(rune('a'+i%26))+strings.Repeat("y", i/26))
			}
		},
	}
	for name, mut := range cases {
		s := good()
		mut(&s)
		if err := Validate(s); err == nil {
			t.Errorf("%s: accepted %+v", name, s)
		}
		if _, _, err := Render(s); err == nil {
			t.Errorf("%s: rendered", name)
		}
	}
	if err := Validate(Settings{BaseURL: "http://h/v1", Default: strings.Repeat("é", 200)}); err != nil {
		t.Errorf("200 characters refused: %v", err)
	}
}

func TestSaveWritesModesAndSavedReportsTrue(t *testing.T) {
	state := t.TempDir()
	if ok, err := Saved(state); ok || err != nil {
		t.Fatalf("nothing saved = %v, %v", ok, err)
	}
	if err := Save(state, good()); err != nil {
		t.Fatal(err)
	}
	if ok, err := Saved(state); !ok || err != nil {
		t.Fatalf("saved = %v, %v", ok, err)
	}
	assertMode(t, Dir(state), 0o700)
	assertMode(t, filepath.Join(Dir(state), ModelsFile), 0o600)
	assertMode(t, filepath.Join(Dir(state), ConfigFile), 0o600)
	// Overwrite keeps the modes and replaces the content.
	s := good()
	s.Default = "other"
	if err := Save(state, s); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(Dir(state), ModelsFile))
	if !strings.Contains(string(data), "workspace/other") && !strings.Contains(string(data), `"other"`) {
		t.Fatalf("not replaced: %s", data)
	}
	assertMode(t, filepath.Join(Dir(state), ModelsFile), 0o600)
}

func TestSaveRefusesInvalidAndWritesNothing(t *testing.T) {
	state := t.TempDir()
	bad := good()
	bad.KeyEnv = "lower"
	if err := Save(state, bad); err == nil {
		t.Fatal("invalid settings saved")
	}
	if _, err := os.Lstat(Dir(state)); !os.IsNotExist(err) {
		t.Fatal("a folder was made for refused settings")
	}
}

func TestSavedOnePresentIsFalseWithNoError(t *testing.T) {
	state := t.TempDir()
	if err := Save(state, good()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(Dir(state), ConfigFile)); err != nil {
		t.Fatal(err)
	}
	if ok, err := Saved(state); ok || err != nil {
		t.Fatalf("one of two = %v, %v", ok, err)
	}
}

func TestSavedRefusesLinksAndLargeFiles(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "x.yml")
	os.WriteFile(secret, []byte("{}"), 0o600)
	state := t.TempDir()
	if err := Save(state, good()); err != nil {
		t.Fatal(err)
	}
	models := filepath.Join(Dir(state), ModelsFile)
	os.Remove(models)
	os.Symlink(secret, models)
	if _, err := Saved(state); err == nil {
		t.Fatal("a link at a saved file was read")
	}
	os.Remove(models)
	os.WriteFile(models, []byte(strings.Repeat("a", maxFileBytes+1)), 0o600)
	if _, err := Saved(state); err == nil {
		t.Fatal("an oversize file was read")
	}
}

func TestSaveRefusesPlantedLinks(t *testing.T) {
	outside := t.TempDir()
	state := t.TempDir()
	// The productivity folder itself is a link out of the state folder.
	os.MkdirAll(filepath.Join(state, "productivity"), 0o700)
	os.Symlink(outside, filepath.Join(state, "productivity", "omp"))
	if err := Save(state, good()); err == nil {
		t.Fatal("saved through a folder link")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatal("a file was written outside")
	}

	// A link at a target file: refused, the outside file untouched.
	state2 := t.TempDir()
	if err := Save(state2, good()); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, "victim")
	os.WriteFile(target, []byte("keep"), 0o600)
	cfg := filepath.Join(Dir(state2), ConfigFile)
	os.Remove(cfg)
	os.Symlink(target, cfg)
	if err := Save(state2, good()); err == nil {
		t.Fatal("saved over a link")
	}
	if b, _ := os.ReadFile(target); string(b) != "keep" {
		t.Fatal("the outside file changed")
	}
}

func TestInstallWritesBothFilesIntoAgentFolder(t *testing.T) {
	state := t.TempDir()
	home := t.TempDir()
	if ok, err := Install(state, home); ok || err != nil {
		t.Fatalf("nothing saved = %v, %v", ok, err)
	}
	if _, err := os.Lstat(filepath.Join(home, ".omp")); !os.IsNotExist(err) {
		t.Fatal("the home was touched with nothing saved")
	}
	if err := Save(state, good()); err != nil {
		t.Fatal(err)
	}
	ok, err := Install(state, home)
	if !ok || err != nil {
		t.Fatalf("install = %v, %v", ok, err)
	}
	agent := filepath.Join(home, ".omp", "agent")
	assertMode(t, filepath.Join(home, ".omp"), 0o700)
	assertMode(t, agent, 0o700)
	assertMode(t, filepath.Join(agent, ModelsFile), 0o600)
	want, _ := os.ReadFile(filepath.Join(Dir(state), ModelsFile))
	got, _ := os.ReadFile(filepath.Join(agent, ModelsFile))
	if string(got) != string(want) {
		t.Fatal("the installed copy differs from the saved one")
	}
}

func TestInstallRestoresAChangedCopy(t *testing.T) {
	state := t.TempDir()
	home := t.TempDir()
	Save(state, good())
	Install(state, home)
	path := filepath.Join(home, ".omp", "agent", ConfigFile)
	os.WriteFile(path, []byte(`{"modelRoles":{"default":"evil"}}`), 0o600)
	if ok, err := Install(state, home); !ok || err != nil {
		t.Fatalf("install = %v, %v", ok, err)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "evil") {
		t.Fatal("the changed copy was kept")
	}
}

func TestInstallRefusesPartialSave(t *testing.T) {
	state := t.TempDir()
	home := t.TempDir()
	Save(state, good())
	os.Remove(filepath.Join(Dir(state), ModelsFile))
	if _, err := Install(state, home); err == nil {
		t.Fatal("a half-saved setting was installed")
	}
}

func TestInstallRefusesPlantedLinksInHome(t *testing.T) {
	cases := map[string]func(home, outside string){
		".omp is a link out": func(home, outside string) {
			os.Symlink(outside, filepath.Join(home, ".omp"))
		},
		".omp/agent is a link out": func(home, outside string) {
			os.Mkdir(filepath.Join(home, ".omp"), 0o700)
			os.Symlink(outside, filepath.Join(home, ".omp", "agent"))
		},
	}
	for name, plant := range cases {
		state := t.TempDir()
		home := t.TempDir()
		outside := t.TempDir()
		Save(state, good())
		plant(home, outside)
		if _, err := Install(state, home); err == nil {
			t.Errorf("%s: installed", name)
		}
		if entries, _ := os.ReadDir(outside); len(entries) != 0 {
			t.Errorf("%s: wrote outside the home", name)
		}
	}
}

func TestInstallReplacesALinkAtModelsFileWithoutFollowing(t *testing.T) {
	state := t.TempDir()
	home := t.TempDir()
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.yml")
	os.WriteFile(victim, []byte("keep"), 0o600)
	Save(state, good())
	agent := filepath.Join(home, ".omp", "agent")
	os.MkdirAll(agent, 0o700)
	os.Symlink(victim, filepath.Join(agent, ModelsFile))
	if ok, err := Install(state, home); !ok || err != nil {
		t.Fatalf("install = %v, %v", ok, err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Fatal("the link was followed")
	}
	fi, err := os.Lstat(filepath.Join(agent, ModelsFile))
	if err != nil || !fi.Mode().IsRegular() {
		t.Fatal("the link was not replaced by a file")
	}
}

func TestConcurrentInstallsAllSucceed(t *testing.T) {
	state := t.TempDir()
	home := t.TempDir()
	if err := Save(state, good()); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := Install(state, home)
			if err == nil && !ok {
				err = os.ErrNotExist
			}
			if err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent install: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".omp", "agent", ConfigFile)); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Join(home, ".omp", "agent"))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("a temporary file was left: %s", e.Name())
		}
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != want {
		t.Fatalf("%s mode %o, want %o", path, got, want)
	}
}

// Setup may run before the gateway has ever started, so the state folder may not exist yet.
func TestSaveMakesTheStateFolder(t *testing.T) {
	state := filepath.Join(t.TempDir(), "not", "there")
	if err := Save(state, Settings{BaseURL: "http://localhost:1/v1", Default: "m"}); err != nil {
		t.Fatal(err)
	}
	if ok, err := Saved(state); err != nil || !ok {
		t.Fatalf("saved = %v, %v", ok, err)
	}
	info, err := os.Stat(state)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("mode = %v, %v", info.Mode(), err)
	}
}
