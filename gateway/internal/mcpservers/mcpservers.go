// Package mcpservers is the gateway's own list of MCP servers (D-107). The Mac admin adds, changes
// and removes entries with the `mcp-server` command. The phone can only list them and pick their
// ids per session. Non-secret fields live in mcp-servers.json; secret values (header values, stdio
// arguments and environment values) live in mcp-secrets.json. Both are mode 0600, written with
// mcpconf.Write (atomic, symlink refused), and read on every use, so a restart keeps everything.
// Nothing here runs a program. Errors name a field, never a value.
package mcpservers

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"acpcode/gateway/internal/mcpconf"
)

const (
	listFile    = "mcp-servers.json"
	secretsFile = "mcp-secrets.json"
	lockFile    = "mcp-servers.lock"

	MaxEntries    = 32   // entries in the list
	maxName       = 64   // bytes
	maxURL        = 2048 // bytes
	maxValue      = 4096 // bytes, for any header, argument or environment value
	maxHeaderName = 128
	maxArgs       = 32
	maxHeaders    = 16
	maxEnv        = 32
	maxCommand    = 1024
	maxSignInHelp = 1024 // bytes
	maxDomains    = 64
)

var (
	// ErrInvalid is a refusal of an entry. Its text names the field, never a value.
	ErrInvalid = errors.New("invalid MCP server")
	// ErrNotFound means no entry has the id.
	ErrNotFound = errors.New("no MCP server with that id")

	idPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
	// mu serialises every read and write of the two files in this process.
	mu sync.Mutex
)

// ValidID reports whether s has the shape of an entry id (32 lowercase hex digits).
func ValidID(s string) bool { return idPattern.MatchString(s) }

// Entry is one server's non-secret fields, as stored.
type Entry struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Transport      string    `json:"transport"`         // "http" or "stdio"
	URL            string    `json:"url,omitempty"`     // http only; no credentials, no query
	Command        string    `json:"command,omitempty"` // stdio only; never sent to a phone
	DefaultEnabled bool      `json:"defaultEnabled"`
	CreatedAt      time.Time `json:"createdAt"`
	// AllowedDomains are the hosts a stdio server's sandbox may reach (srt). Empty means none.
	AllowedDomains []string `json:"allowedDomains,omitempty"`
	// SignInHelp is the admin's text for signing the server in (shown to the phone, no secret).
	SignInHelp string `json:"signInHelp,omitempty"`
	// Sandbox is "srt" or "none" (D-147). Read it with SandboxMode, never directly.
	Sandbox string `json:"sandbox,omitempty"`
	// Source says who made the entry: empty for the owner, "agent:<name>" for an agent's tool (D-165).
	// Only the gateway sets it; an admin entry cannot.
	Source string `json:"source,omitempty"`
	// ToolDir is the read-only folder of an agent's tool (D-165), absolute, under the state folder's
	// agent-tools. Only the gateway sets it, and the start check reads it.
	ToolDir string `json:"toolDir,omitempty"`
}

// SandboxMode returns "none" only for an entry that says exactly "none". Every other value, and an
// absent one, is "srt": an unknown setting is read as the stricter choice.
func (e Entry) SandboxMode() string {
	if e.Sandbox == "none" {
		return "none"
	}
	return "srt"
}

// Pair is a name and a value: an HTTP header, or an environment variable.
type Pair struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Secrets are the values that never leave the gateway host except inside a session request to the
// agent: header values, stdio arguments and environment values.
type Secrets struct {
	Args    []string `json:"args,omitempty"`
	Headers []Pair   `json:"headers,omitempty"`
	Env     []Pair   `json:"env,omitempty"`
}

// Input is an entry the admin gives. An empty ID adds an entry; a known ID replaces it.
type Input struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Transport      string   `json:"transport"`
	URL            string   `json:"url"`
	Command        string   `json:"command"`
	Args           []string `json:"args"`
	Headers        []Pair   `json:"headers"`
	Env            []Pair   `json:"env"`
	DefaultEnabled bool     `json:"defaultEnabled"`
	AllowedDomains []string `json:"allowedDomains"`
	SignInHelp     string   `json:"signInHelp"`
	Sandbox        string   `json:"sandbox"` // "" or "srt" (sandboxed), or "none" (stdio only, D-147)

	// Source and ToolDir are set by the gateway's builder import (D-165) and never read from a request.
	Source  string `json:"-"`
	ToolDir string `json:"-"`
}

// Listed is an entry as a phone may see it: no command, no argument, no header or environment value.
// A URL that carries a query or credentials is shown as its scheme and host only.
type Listed struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Transport      string   `json:"transport"`
	URL            string   `json:"url,omitempty"`
	DefaultEnabled bool     `json:"defaultEnabled"`
	SignInHelp     string   `json:"signInHelp,omitempty"`
	Sandbox        string   `json:"sandbox"`
	HeaderNames    []string `json:"headerNames,omitempty"`
	EnvNames       []string `json:"envNames,omitempty"`
	ArgCount       int      `json:"argCount"`
	AllowedDomains []string `json:"allowedDomains,omitempty"`
	Source         string   `json:"source"`
}

// MarkKeys name a server apart from its id, by its name and by what it runs, so the restrictions on
// its tools survive a remove and an add (store.ForgetServer, D-178). The address and the arguments are
// hashed.
func MarkKeys(e Entry, sec Secrets) []string {
	sum := sha256.Sum256([]byte(strings.Join(append([]string{e.Transport, e.URL, e.Command}, sec.Args...), "\x00")))
	return []string{"name:" + strings.ToLower(e.Name), "run:" + hex.EncodeToString(sum[:])}
}

// Full is an entry with its secrets, for the gateway to send to an agent.
type Full struct {
	Entry   Entry
	Secrets Secrets
}

// Library is the gateway's MCP server list in one state directory.
type Library struct{ dir string }

// Open returns the list in stateDir. It reads nothing until a method is called.
func Open(stateDir string) *Library { return &Library{dir: stateDir} }

type listDoc struct {
	Version int     `json:"version"`
	Servers []Entry `json:"servers"`
}

type secretsDoc struct {
	Version int                `json:"version"`
	Servers map[string]Secrets `json:"servers"`
}

// read loads both files. A missing file is empty.
func (l *Library) read() (listDoc, secretsDoc, error) {
	list := listDoc{Version: 1}
	secrets := secretsDoc{Version: 1, Servers: map[string]Secrets{}}
	if data, err := mcpconf.Read(filepath.Join(l.dir, listFile)); err == nil {
		if err := json.Unmarshal(data, &list); err != nil {
			return list, secrets, errors.New("the MCP server list is not valid JSON")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return list, secrets, fmt.Errorf("cannot read the MCP server list: %w", err)
	}
	if data, err := mcpconf.Read(filepath.Join(l.dir, secretsFile)); err == nil {
		if err := json.Unmarshal(data, &secrets); err != nil {
			return list, secrets, errors.New("the MCP secrets file is not valid JSON")
		}
		if secrets.Servers == nil {
			secrets.Servers = map[string]Secrets{}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return list, secrets, fmt.Errorf("cannot read the MCP secrets file: %w", err)
	}
	return list, secrets, nil
}

// write stores both files: the secrets first, so a crash never leaves an entry without its values.
func (l *Library) write(list listDoc, secrets secretsDoc) error {
	secrets.Version, list.Version = 1, 1
	sdata, err := json.MarshalIndent(secrets, "", "  ")
	if err != nil {
		return err
	}
	if err := mcpconf.Write(filepath.Join(l.dir, secretsFile), append(sdata, '\n')); err != nil {
		return fmt.Errorf("cannot write the MCP secrets file: %w", err)
	}
	ldata, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := mcpconf.Write(filepath.Join(l.dir, listFile), append(ldata, '\n')); err != nil {
		return fmt.Errorf("cannot write the MCP server list: %w", err)
	}
	return nil
}

// Entries returns the stored entries, in the order they were added.
func (l *Library) Entries() ([]Entry, error) {
	mu.Lock()
	defer mu.Unlock()
	list, _, err := l.read()
	return list.Servers, err
}

// List returns the entries as a phone may see them.
func (l *Library) List() ([]Listed, error) {
	entries, err := l.Entries()
	if err != nil {
		return nil, err
	}
	full, _, err := l.Resolve(entryIDs(entries))
	if err != nil {
		return nil, err
	}
	out := make([]Listed, 0, len(full))
	for _, f := range full {
		out = append(out, Describe(f))
	}
	return out, nil
}

// DefaultIDs returns the ids of the entries that start enabled in a new session.
func (l *Library) DefaultIDs() ([]string, error) {
	entries, err := l.Entries()
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if e.DefaultEnabled {
			ids = append(ids, e.ID)
		}
	}
	return ids, nil
}

// Resolve looks up ids. It returns the entries found, in the order asked, and the ids that are not
// in the list (a removed entry, or one that never existed). It never fails for a missing id.
func (l *Library) Resolve(ids []string) (found []Full, missing []string, err error) {
	mu.Lock()
	defer mu.Unlock()
	list, secrets, err := l.read()
	if err != nil {
		return nil, nil, err
	}
	byID := make(map[string]Entry, len(list.Servers))
	for _, e := range list.Servers {
		byID[e.ID] = e
	}
	for _, id := range ids {
		e, ok := byID[id]
		if !ok {
			missing = append(missing, id)
			continue
		}
		found = append(found, Full{Entry: e, Secrets: secrets.Servers[id]})
	}
	return found, missing, nil
}

// Put adds an entry, or replaces the one with in.ID. It validates the input first, and it refuses a
// list that would hold more than MaxEntries entries or two entries with one name. It holds the list's
// lock for the change.
func (l *Library) Put(in Input) (Entry, error) {
	t, unlock, err := l.Begin()
	if err != nil {
		return Entry{}, err
	}
	defer unlock()
	return t.Put(in)
}

// SetDefault changes whether new sessions are given an entry, under the same lock as a Put (D-178).
func (l *Library) SetDefault(id string, on bool) (Entry, bool, error) {
	t, unlock, err := l.Begin()
	if err != nil {
		return Entry{}, false, err
	}
	defer unlock()
	return t.SetDefault(id, on)
}

// Delete removes an entry and its secret values. It reports whether the id was in the list.
func (l *Library) Delete(id string) (bool, error) {
	t, unlock, err := l.Begin()
	if err != nil {
		return false, err
	}
	defer unlock()
	return t.Delete(id)
}

// Begin takes the list for one change. The in-process mutex and an exclusive lock on a file in the
// state folder are held until the returned function runs, so the gateway and the host command
// (another process) cannot interleave a read-modify-write. Read the list and write it only through
// the Txn.
func (l *Library) Begin() (*Txn, func(), error) {
	mu.Lock()
	err := os.MkdirAll(l.dir, 0o700)
	var f *os.File
	if err == nil {
		f, err = os.OpenFile(filepath.Join(l.dir, lockFile), os.O_CREATE|os.O_RDWR, 0o600)
	}
	if err == nil {
		if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
			f.Close()
		}
	}
	if err != nil {
		mu.Unlock()
		return nil, nil, errors.New("cannot lock the MCP server list")
	}
	var once sync.Once
	unlock := func() { // safe to call twice: a caller may release early and defer the call
		once.Do(func() {
			f.Close() // closing releases the lock
			mu.Unlock()
		})
	}
	list, secrets, err := l.read()
	if err != nil {
		unlock()
		return nil, nil, err
	}
	return &Txn{l: l, list: list, secrets: secrets}, unlock, nil
}

// Txn is the list as it was when Begin took it. Its methods do not lock.
type Txn struct {
	l       *Library
	list    listDoc
	secrets secretsDoc
}

// List returns a copy of the entries as the transaction began them, and as its own writes changed them.
func (t *Txn) List() []Entry { return append([]Entry{}, t.list.Servers...) }

// Full returns one entry with its secrets, if the list holds it.
func (t *Txn) Full(id string) (Full, bool) {
	for _, e := range t.list.Servers {
		if e.ID == id {
			return Full{Entry: e, Secrets: t.secrets.Servers[id]}, true
		}
	}
	return Full{}, false
}

// changesProgram reports whether an edit changes what an agent's tool runs or is told. Only its
// name, allowed domains and default may change: anything else is imported as a new version.
func changesProgram(old Entry, sec Secrets, in Input) bool {
	return in.Transport != old.Transport || in.Command != old.Command || in.URL != old.URL ||
		(Entry{Sandbox: in.Sandbox}).SandboxMode() != old.SandboxMode() || in.SignInHelp != old.SignInHelp ||
		!slices.Equal(in.Args, sec.Args) || !slices.Equal(in.Env, sec.Env) || len(in.Headers) != 0
}

// CheckAgentTool refuses an owner's edit (no ToolDir: not a builder import) that changes what an
// imported agent tool runs. ApplyMCPPut asks before it forgets anything; Put asks again.
func (t *Txn) CheckAgentTool(in Input) error {
	old, ok := t.Full(in.ID)
	if ok && in.ID != "" && in.ToolDir == "" && strings.HasPrefix(old.Entry.Source, "agent:") && changesProgram(old.Entry, old.Secrets, in) {
		return ErrAgentTool
	}
	return nil
}

// Put adds an entry, or replaces the one with in.ID, and writes the list.
func (t *Txn) Put(in Input) (Entry, error) {
	if err := validate(in); err != nil {
		return Entry{}, err
	}
	list, secrets := t.list, t.secrets
	entry := Entry{ID: in.ID, Name: in.Name, Transport: in.Transport, DefaultEnabled: in.DefaultEnabled, CreatedAt: time.Now().UTC().Truncate(time.Second),
		SignInHelp: in.SignInHelp, Sandbox: in.Sandbox}
	if in.Transport == "http" {
		entry.URL = in.URL
	} else {
		entry.Command = in.Command
		entry.AllowedDomains = in.AllowedDomains
	}
	at := -1
	if in.ID != "" {
		for i, e := range list.Servers {
			if e.ID == in.ID {
				at = i
			}
		}
		if at < 0 {
			return Entry{}, ErrNotFound
		}
		if err := t.CheckAgentTool(in); err != nil {
			return Entry{}, err
		}
		old := list.Servers[at]
		entry.CreatedAt = old.CreatedAt
		entry.Source = list.Servers[at].Source // the owner's edit keeps who made the entry
		entry.ToolDir = list.Servers[at].ToolDir
		if in.ToolDir != "" {
			entry.ToolDir = in.ToolDir // a builder import moves its tool to a new hash folder
		}
	} else {
		if len(list.Servers) >= MaxEntries {
			return Entry{}, fmt.Errorf("%w: the list holds at most %d servers", ErrInvalid, MaxEntries)
		}
		id, err := newID()
		if err != nil {
			return Entry{}, err
		}
		entry.ID = id
		entry.Source = in.Source
		entry.ToolDir = in.ToolDir
	}
	for i, e := range list.Servers {
		if i != at && e.Name == in.Name {
			return Entry{}, fmt.Errorf("%w: another server has this name", ErrInvalid)
		}
	}
	sec := Secrets{Args: in.Args, Headers: in.Headers, Env: in.Env}
	if in.Transport == "http" {
		sec.Args, sec.Env = nil, nil
	} else {
		sec.Headers = nil
	}
	if sec.Args == nil && sec.Headers == nil && sec.Env == nil {
		delete(secrets.Servers, entry.ID)
	} else {
		secrets.Servers[entry.ID] = sec
	}
	if at >= 0 {
		list.Servers[at] = entry
	} else {
		list.Servers = append(list.Servers, entry)
	}
	if err := t.l.write(list, secrets); err != nil {
		return Entry{}, err
	}
	t.list, t.secrets = list, secrets
	return entry, nil
}

// SetDefault sets whether new sessions are given the entry (D-178). It changes that flag only: the
// address, the command, the secrets and the rest of the entry stay as they are. It reports whether
// the id was in the list.
func (t *Txn) SetDefault(id string, on bool) (Entry, bool, error) {
	list := t.list
	for i, e := range list.Servers {
		if e.ID != id {
			continue
		}
		list.Servers[i].DefaultEnabled = on
		if err := t.l.write(list, t.secrets); err != nil {
			return Entry{}, false, err
		}
		t.list = list
		return list.Servers[i], true, nil
	}
	return Entry{}, false, nil
}

// Delete removes an entry and its secret values, and writes the list. It reports whether the id was
// in the list.
func (t *Txn) Delete(id string) (bool, error) {
	list, secrets := t.list, t.secrets
	kept := make([]Entry, 0, len(list.Servers))
	found := false
	for _, e := range list.Servers {
		if e.ID == id {
			found = true
			continue
		}
		kept = append(kept, e)
	}
	if !found {
		return false, nil
	}
	list.Servers = kept
	delete(secrets.Servers, id)
	if err := t.l.write(list, secrets); err != nil {
		return false, err
	}
	t.list, t.secrets = list, secrets
	return true, nil
}

// Redact returns the phone's view of an entry that has no secrets to show (a freshly written entry).
func Redact(e Entry) Listed { return Describe(Full{Entry: e}) }

// Describe returns the phone's view of an entry: what it runs and reaches, by name and count only.
// A header or variable shows its name, never its value; a command is never shown.
func Describe(f Full) Listed {
	e := f.Entry
	source := "owner"
	if e.Source != "" {
		source = e.Source
	}
	out := Listed{ID: e.ID, Name: e.Name, Transport: e.Transport, URL: redactURL(e.URL), DefaultEnabled: e.DefaultEnabled,
		SignInHelp: e.SignInHelp, Sandbox: e.SandboxMode(), ArgCount: len(f.Secrets.Args), AllowedDomains: e.AllowedDomains, Source: source}
	for _, h := range f.Secrets.Headers {
		out.HeaderNames = append(out.HeaderNames, h.Name)
	}
	for _, v := range f.Secrets.Env {
		out.EnvNames = append(out.EnvNames, v.Name)
	}
	return out
}

func entryIDs(entries []Entry) []string {
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.ID)
	}
	return ids
}

// redactURL keeps a URL as it is when it has no query and no credentials. Otherwise it keeps the
// scheme and the host only (the query may hold a token; the path is kept).
func redactURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if u.User == nil && u.RawQuery == "" && u.Fragment == "" && !strings.Contains(raw, "?") {
		return raw
	}
	return u.Scheme + "://" + u.Host
}

// validate checks an input against the rules of the list. Errors name the field only.
// ReservedName is the name the gateway gives its own task tools (D-180). A library server with it
// would share their tool names.
const ReservedName = "gateway"

func validate(in Input) error {
	if in.ID != "" && !ValidID(in.ID) {
		return fmt.Errorf("%w: id is not valid", ErrInvalid)
	}
	if in.Name == ReservedName {
		return fmt.Errorf("%w: the name %q is reserved for the gateway", ErrInvalid, ReservedName)
	}
	if !validName(in.Name) {
		return fmt.Errorf("%w: name must be 1 to %d bytes, without control characters or surrounding spaces", ErrInvalid, maxName)
	}
	if len(in.SignInHelp) > maxSignInHelp || !printable(in.SignInHelp) {
		return fmt.Errorf("%w: signInHelp must be at most %d bytes, without control characters", ErrInvalid, maxSignInHelp)
	}
	switch in.Sandbox {
	case "", "srt":
	case "none":
		if in.Transport != "stdio" {
			return fmt.Errorf(`%w: sandbox "none" is for stdio servers only`, ErrInvalid)
		}
		// The gateway must know which file runs outside the sandbox (D-147).
		if !filepath.IsAbs(in.Command) {
			return fmt.Errorf(`%w: command must be an absolute path with sandbox "none"`, ErrInvalid)
		}
		if len(in.AllowedDomains) > 0 {
			return fmt.Errorf(`%w: allowedDomains has no effect with sandbox "none"`, ErrInvalid)
		}
	default:
		return fmt.Errorf(`%w: sandbox must be "srt" or "none"`, ErrInvalid)
	}
	switch in.Transport {
	case "http":
		if in.Command != "" || len(in.Args) > 0 || len(in.Env) > 0 {
			return fmt.Errorf("%w: command, args and env are for stdio servers only", ErrInvalid)
		}
		if len(in.AllowedDomains) > 0 {
			return fmt.Errorf("%w: allowedDomains is for stdio servers only", ErrInvalid)
		}
		if err := checkURL(in.URL); err != nil {
			return err
		}
		return checkPairs("headers", in.Headers, maxHeaders, maxHeaderName, true)
	case "stdio":
		if in.URL != "" || len(in.Headers) > 0 {
			return fmt.Errorf("%w: url and headers are for http servers only", ErrInvalid)
		}
		if in.Command == "" || len(in.Command) > maxCommand || !printable(in.Command) {
			return fmt.Errorf("%w: command must be a non-empty line of up to %d bytes", ErrInvalid, maxCommand)
		}
		if len(in.Args) > maxArgs {
			return fmt.Errorf("%w: args holds at most %d values", ErrInvalid, maxArgs)
		}
		if err := checkDomains(in.AllowedDomains); err != nil {
			return err
		}
		for i, a := range in.Args {
			if len(a) > maxValue || !utf8.ValidString(a) || strings.ContainsRune(a, 0) {
				return fmt.Errorf("%w: args[%d] is not a valid value", ErrInvalid, i)
			}
		}
		return checkPairs("env", in.Env, maxEnv, maxHeaderName, false)
	}
	return fmt.Errorf(`%w: transport must be "http" or "stdio"`, ErrInvalid)
}

func validName(s string) bool {
	if s == "" || len(s) > maxName || !utf8.ValidString(s) || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// printable is true when s has no control character (a command line or a header value).
func printable(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) && r != '\t' {
			return false
		}
	}
	return utf8.ValidString(s)
}

// checkURL accepts https to any host, and http only to a loopback host (D-019, as for the phone's
// entries). It refuses credentials, a query and a fragment: a secret goes in a header, not the URL.
func checkURL(raw string) error {
	if raw == "" || len(raw) > maxURL {
		return fmt.Errorf("%w: url must be set and at most %d bytes", ErrInvalid, maxURL)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return fmt.Errorf("%w: url is not valid", ErrInvalid)
	}
	if u.User != nil {
		return fmt.Errorf("%w: url must not carry credentials; use a header", ErrInvalid)
	}
	if strings.Contains(raw, "?") || u.Fragment != "" || u.RawQuery != "" {
		return fmt.Errorf("%w: url must not carry a query or fragment; use a header", ErrInvalid)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if strings.EqualFold(host, "localhost") {
			return nil
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
	}
	return fmt.Errorf("%w: url must be https, or http to a loopback address", ErrInvalid)
}

var domainPattern = regexp.MustCompile(`^(\*\.)?[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)

// checkDomains accepts lowercase host names and "*.host" patterns. It refuses IP literals, a bare
// "*", paths and ports: the sandbox matches names, and a literal address would be a way around it.
func checkDomains(domains []string) error {
	if len(domains) > maxDomains {
		return fmt.Errorf("%w: allowedDomains holds at most %d entries", ErrInvalid, maxDomains)
	}
	for i, d := range domains {
		host, wildcard := strings.CutPrefix(d, "*.")
		last := host[strings.LastIndexByte(host, '.')+1:]
		// A numeric or 0x last label is read as an address by resolvers ("127.1", "0x7f000001").
		// "*.com" would open every host under a top-level domain.
		if d == "" || len(d) > 253 || !domainPattern.MatchString(d) || net.ParseIP(d) != nil ||
			strings.Trim(last, "0123456789") == "" || strings.HasPrefix(last, "0x") || (wildcard && !strings.Contains(host, ".")) {
			return fmt.Errorf("%w: allowedDomains[%d] is not a valid host name", ErrInvalid, i)
		}
	}
	return nil
}

// checkPairs checks header or environment pairs. Header values may not hold a line break.
func checkPairs(field string, pairs []Pair, maxCount, maxNameLen int, header bool) error {
	if len(pairs) > maxCount {
		return fmt.Errorf("%w: %s holds at most %d entries", ErrInvalid, field, maxCount)
	}
	for i, p := range pairs {
		if p.Name == "" || len(p.Name) > maxNameLen || !utf8.ValidString(p.Name) || strings.ContainsAny(p.Name, "\x00\r\n") {
			return fmt.Errorf("%w: %s[%d].name is not valid", ErrInvalid, field, i)
		}
		if header && strings.ContainsAny(p.Name, ": ") {
			return fmt.Errorf("%w: %s[%d].name is not valid", ErrInvalid, field, i)
		}
		if !header && strings.Contains(p.Name, "=") {
			return fmt.Errorf("%w: %s[%d].name is not valid", ErrInvalid, field, i)
		}
		if len(p.Value) > maxValue || !utf8.ValidString(p.Value) || strings.ContainsAny(p.Value, "\x00") || (header && strings.ContainsAny(p.Value, "\r\n")) {
			return fmt.Errorf("%w: %s[%d].value is not valid", ErrInvalid, field, i)
		}
	}
	return nil
}

func newID() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("cannot make an id: %w", err)
	}
	return hex.EncodeToString(raw), nil
}
