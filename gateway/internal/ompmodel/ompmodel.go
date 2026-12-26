// Package ompmodel keeps the model settings of the productivity workspace's omp agents
// (docs/design/productivity-setup-plan.md section 4, D-172). It never holds a key, only the name of
// the environment variable that does.
package ompmodel

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

// Settings is the model server the workspace uses.
type Settings struct {
	BaseURL string   // for example http://localhost:18000/v1
	KeyEnv  string   // the variable that holds the key, "" when the server needs none
	Models  []string // the model ids to offer; Default is added when it is missing
	Default string
}

// File names inside Dir, and the names omp reads from its agent folder.
const (
	ModelsFile = "models.yml"
	ConfigFile = "config.yml"
)

// providerName is the one provider in models.yml. agentFolder is where omp reads its settings in its
// home; agentFolders is each folder on the way.
const (
	providerName = "workspace"
	agentFolder  = ".omp/agent"
)

var agentFolders = []string{".omp", agentFolder}

const (
	maxFileBytes = 1 << 20 // the largest saved file read back (1 MiB)
	maxModels    = 500
	maxIDChars   = 200 // characters, not bytes
	setupVersion = 2
)

var keyEnvPattern = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

// Dir is the folder the settings are saved in.
func Dir(stateDir string) string { return filepath.Join(stateDir, "productivity", "omp") }

type discovery struct {
	Type string `json:"type"`
}

type model struct {
	ID    string   `json:"id"`
	Input []string `json:"input"`
}

type provider struct {
	BaseURL   string    `json:"baseUrl"`
	API       string    `json:"api"`
	APIKey    string    `json:"apiKey,omitempty"`
	Auth      string    `json:"auth,omitempty"`
	Discovery discovery `json:"discovery"`
	Models    []model   `json:"models"`
}

type modelsDoc struct {
	Providers map[string]provider `json:"providers"`
}

type configDoc struct {
	Providers struct {
		WebSearchOrder []string `json:"webSearchOrder"`
	} `json:"providers"`
	SetupVersion int               `json:"setupVersion"`
	ModelRoles   map[string]string `json:"modelRoles"`
}

// Validate refuses settings the workspace could not use. It names the field and never a value
// that is a secret (there are none here).
func Validate(s Settings) error {
	if err := checkBaseURL(s.BaseURL); err != nil {
		return err
	}
	if s.KeyEnv != "" {
		if !keyEnvPattern.MatchString(s.KeyEnv) {
			return errors.New("the key variable name must be upper case letters, digits and underscores")
		}
		if s.KeyEnv == "PATH" || s.KeyEnv == "HOME" {
			return errors.New("the key variable name cannot be PATH or HOME")
		}
	}
	if err := checkID(s.Default); err != nil {
		return fmt.Errorf("the default model: %w", err)
	}
	ids := withDefault(s)
	if len(ids) > maxModels {
		return fmt.Errorf("at most %d models", maxModels)
	}
	for _, id := range ids {
		if err := checkID(id); err != nil {
			return fmt.Errorf("model %q: %w", id, err)
		}
	}
	return nil
}

func checkID(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("the model id is empty")
	}
	if utf8.RuneCountInString(id) > maxIDChars {
		return fmt.Errorf("the model id is longer than %d characters", maxIDChars)
	}
	if !utf8.ValidString(id) {
		return errors.New("the model id is not valid text")
	}
	for _, r := range id {
		if unicode.IsControl(r) {
			return errors.New("the model id has a control character")
		}
	}
	return nil
}

func checkBaseURL(raw string) error {
	if raw == "" {
		return errors.New("the model address is empty")
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return errors.New("the model address has a space or a control character")
		}
	}
	if strings.ContainsAny(raw, "?#") {
		return errors.New("the model address has a query or a fragment")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("the model address does not parse")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("the model address must be http or https")
	}
	if u.Host == "" || u.Hostname() == "" {
		return errors.New("the model address has no host")
	}
	if u.User != nil {
		return errors.New("the model address has user information")
	}
	return nil
}

// withDefault returns the model ids with the default first when it is not listed.
func withDefault(s Settings) []string {
	seen := map[string]bool{}
	var ids []string
	add := func(id string) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	add(s.Default)
	for _, id := range s.Models {
		add(id)
	}
	return ids
}

// Render returns omp's models.yml and config.yml, or the reason the settings are refused.
// Both are JSON, which is YAML.
func Render(s Settings) (models, config []byte, err error) {
	if err := Validate(s); err != nil {
		return nil, nil, err
	}
	p := provider{
		BaseURL:   s.BaseURL,
		API:       "openai-completions",
		Discovery: discovery{Type: "openai-models-list"},
	}
	if s.KeyEnv != "" {
		p.APIKey = s.KeyEnv
	} else {
		p.Auth = "none"
	}
	for _, id := range withDefault(s) {
		p.Models = append(p.Models, model{ID: id, Input: []string{"text"}})
	}
	m := modelsDoc{Providers: map[string]provider{providerName: p}}
	ref := providerName + "/" + s.Default
	var c configDoc
	c.SetupVersion = setupVersion
	c.Providers.WebSearchOrder = []string{}
	c.ModelRoles = map[string]string{
		"default": ref, "smol": ref, "slow": ref, "plan": ref, "commit": ref, "vision": ref,
	}
	if models, err = encode(m); err != nil {
		return nil, nil, err
	}
	if config, err = encode(c); err != nil {
		return nil, nil, err
	}
	return models, config, nil
}

func encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Save writes both files under Dir, each atomically (folder 0700, files 0600). A symbolic link
// or a non-regular file at a target is refused.
func Save(stateDir string, s Settings) error {
	models, config, err := Render(s)
	if err != nil {
		return err
	}
	dir := Dir(stateDir)
	// The gateway makes its state folder at its first start; setup may run before that.
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	if err := ensureDir(filepath.Dir(dir)); err != nil {
		return err
	}
	if err := ensureDir(dir); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	// Both are checked and written to temporary names before either replaces a saved file.
	names := []string{ModelsFile, ConfigFile}
	for _, name := range names {
		if err := checkTarget(root, name); err != nil {
			return err
		}
	}
	var temps []string
	defer func() {
		for _, tmp := range temps {
			_ = root.Remove(tmp) // gone already after a rename
		}
	}()
	for i, data := range [][]byte{models, config} {
		tmp, err := writeTemp(root, names[i], data)
		if err != nil {
			return err
		}
		temps = append(temps, tmp)
	}
	for i, tmp := range temps {
		if err := root.Rename(tmp, names[i]); err != nil {
			return err
		}
	}
	return nil
}

// ensureDir makes a folder with mode 0700 when it is missing, and refuses a link or a non-folder.
func ensureDir(path string) error {
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		if err := os.Mkdir(path, 0o700); err != nil && !os.IsExist(err) {
			return err
		}
		fi, err = os.Lstat(path)
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", path)
	}
	return os.Chmod(path, 0o700)
}

// checkTarget refuses a name that is a link or not a regular file. A missing name is fine.
func checkTarget(root *os.Root, name string) error {
	fi, err := root.Lstat(name)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", name)
	}
	return nil
}

// writeAtomic writes data to a temporary name and renames it over name. A link at name is replaced,
// not followed.
func writeAtomic(root *os.Root, name string, data []byte) error {
	tmp, err := writeTemp(root, name, data)
	if err != nil {
		return err
	}
	if err := root.Rename(tmp, name); err != nil {
		_ = root.Remove(tmp)
		return err
	}
	return nil
}

// writeTemp writes and syncs data under a random name beside name, made with O_EXCL. Nothing is left
// behind when it fails.
func writeTemp(root *os.Root, name string, data []byte) (string, error) {
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", err
	}
	tmp := filepath.Join(filepath.Dir(name), "."+filepath.Base(name)+"."+hex.EncodeToString(suffix[:])+".tmp")
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, werr := f.Write(data)
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = root.Remove(tmp)
		return "", werr
	}
	return tmp, nil
}

// readSaved reads one saved file with the size cap. A link or a non-regular file is an error.
func readSaved(root *os.Root, name string) ([]byte, error) {
	fi, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFileBytes {
		return nil, fmt.Errorf("%s is larger than %d bytes", name, maxFileBytes)
	}
	return data, nil
}

// presence reports whether a saved name exists. A link or a non-regular file is an error.
func presence(root *os.Root, name string) (bool, error) {
	fi, err := root.Lstat(name)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !fi.Mode().IsRegular() {
		return false, fmt.Errorf("%s is not a regular file", name)
	}
	return true, nil
}

// openDir opens the saved folder as a root. A missing folder is not an error here: nothing is saved.
func openDir(stateDir string) (*os.Root, bool, error) {
	dir := Dir(stateDir)
	fi, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return nil, false, fmt.Errorf("%s is not a folder", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, false, err
	}
	return root, true, nil
}

// Saved reports whether both files are present and readable. Neither present is false with no
// error; one present is false with no error too. A link or a non-regular file is an error.
func Saved(stateDir string) (bool, error) {
	root, ok, err := openDir(stateDir)
	if err != nil || !ok {
		return false, err
	}
	defer root.Close()
	both := true
	for _, name := range []string{ModelsFile, ConfigFile} {
		present, err := presence(root, name)
		if err != nil {
			return false, err
		}
		if !present {
			both = false
			continue
		}
		if _, err := readSaved(root, name); err != nil {
			return false, err
		}
	}
	return both, nil
}

// Install copies the saved files into <home>/.omp/agent. It reports false, with no error, when
// nothing is saved. When only one of the two is saved it is an error, so a start never runs with a
// half-saved setting. Every write goes through an os.Root of the home, so no link can lead out.
func Install(stateDir, home string) (bool, error) {
	src, ok, err := openDir(stateDir)
	if err != nil || !ok {
		return false, err
	}
	defer src.Close()
	files := map[string][]byte{}
	missing := 0
	for _, name := range []string{ModelsFile, ConfigFile} {
		present, err := presence(src, name)
		if err != nil {
			return false, err
		}
		if !present {
			missing++
			continue
		}
		data, err := readSaved(src, name)
		if err != nil {
			return false, err
		}
		files[name] = data
	}
	if missing == 2 {
		return false, nil
	}
	if missing == 1 {
		return false, errors.New("the model settings are only partly saved")
	}
	homeRoot, err := os.OpenRoot(home)
	if err != nil {
		return false, err
	}
	defer homeRoot.Close()
	// Full paths from the home's root, never a root of a sub-folder: opening one blocks for ever when an
	// agent has put a FIFO there. A path through a FIFO, a file or a link that leads out fails at once.
	for _, dir := range agentFolders {
		if err := homeRoot.Mkdir(dir, 0o700); err != nil && !os.IsExist(err) {
			return false, err
		}
	}
	for _, name := range []string{ModelsFile, ConfigFile} {
		if err := writeAtomic(homeRoot, filepath.Join(agentFolder, name), files[name]); err != nil {
			return false, err
		}
	}
	return true, nil
}

// InstallUnlessOwn is Install for the home of an ordinary project (D-173): it leaves settings that
// somebody else put there alone. It reports whether it wrote the files.
func InstallUnlessOwn(stateDir, home string) (bool, error) {
	own, err := ownSettings(home)
	if err != nil || own {
		return false, err
	}
	return Install(stateDir, home)
}

// ownSettings reports whether a home already names a model by itself: a models.yml that setup did not
// write, or, with no models.yml, a config.yml that chooses models. omp writes a config.yml of its own
// at a first start, so that file alone says nothing.
func ownSettings(home string) (bool, error) {
	root, err := os.OpenRoot(home)
	if err != nil {
		return false, err
	}
	defer root.Close()
	data, err := readHome(root, filepath.Join(agentFolder, ModelsFile))
	if err != nil {
		return false, err
	}
	if data != nil {
		var doc modelsDoc
		if json.Unmarshal(data, &doc) != nil || len(doc.Providers) != 1 {
			return true, nil
		}
		_, ours := doc.Providers[providerName]
		return !ours, nil
	}
	data, err = readHome(root, filepath.Join(agentFolder, ConfigFile))
	return bytes.Contains(data, []byte("modelRoles")), err
}

// readHome reads a file of an agent's home with the size cap, nil when there is none. The agent can
// write its home, so the open never blocks on a FIFO and only a regular file is read.
func readHome(root *os.Root, name string) ([]byte, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err == nil && len(data) > maxFileBytes {
		err = fmt.Errorf("%s is larger than %d bytes", name, maxFileBytes)
	}
	return data, err
}

// CheckHome reports what in an agent's home stops Install, or nil. The agent can write its home, so
// it can put something else where omp's folder belongs. It opens nothing.
func CheckHome(home string) error {
	for _, dir := range agentFolders {
		path := filepath.Join(home, dir)
		fi, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return fmt.Errorf("%s is not a folder", path)
		}
	}
	for _, name := range []string{ModelsFile, ConfigFile} {
		path := filepath.Join(home, agentFolder, name)
		if fi, err := os.Lstat(path); err == nil && fi.IsDir() {
			return fmt.Errorf("%s is a folder, not a file", path)
		}
	}
	return nil
}

// Load reads the saved settings back, without the list of models. False, with no error, when they are
// not both there.
func Load(stateDir string) (Settings, bool, error) {
	ok, err := Saved(stateDir)
	if err != nil || !ok {
		return Settings{}, false, err
	}
	root, _, err := openDir(stateDir)
	if err != nil || root == nil {
		return Settings{}, false, err
	}
	defer root.Close()
	data, err := readSaved(root, ModelsFile)
	if err != nil {
		return Settings{}, false, err
	}
	var models modelsDoc
	if json.Unmarshal(data, &models) != nil || models.Providers[providerName].BaseURL == "" {
		return Settings{}, false, fmt.Errorf("%s does not hold settings that setup wrote", ModelsFile)
	}
	if data, err = readSaved(root, ConfigFile); err != nil {
		return Settings{}, false, err
	}
	var config configDoc
	if json.Unmarshal(data, &config) != nil {
		return Settings{}, false, fmt.Errorf("%s does not hold settings that setup wrote", ConfigFile)
	}
	p := models.Providers[providerName]
	return Settings{
		BaseURL: p.BaseURL, KeyEnv: p.APIKey,
		Default: strings.TrimPrefix(config.ModelRoles["default"], providerName+"/"),
	}, true, nil
}
