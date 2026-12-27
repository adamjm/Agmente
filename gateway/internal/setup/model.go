package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"acpcode/gateway/internal/ompmodel"
)

const (
	modelTimeout  = 8 * time.Second
	maxModelsSize = 1 << 20
	maxModelID    = 200
	// maxListedModels leaves room for the default model in the 500 the settings may hold.
	maxListedModels = 499
)

// urlPath is the path of an address as given, "" when it has none.
func urlPath(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.EscapedPath()
}

var envNamePattern = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

// modelAddr is a model server address in the two forms the command needs: the address as the
// person gave it, for warnings, and the one the gateway keeps (names of this Mac become localhost).
type modelAddr struct {
	fetch   string // the address the model list is read from: the same as base
	base    string // the saved address, scheme, localhost or host name, port and path
	domain  string // the sandbox domain: host, plus :port when there is one
	host    string // the host as the person gave it, for warnings
	secure  bool   // https, or a loopback address
	changed bool   // the host was this Mac, so it is saved as localhost
}

// errNoServer is a model server that cannot be reached at all.
var errNoServer = errors.New("the server did not answer")

// lookupTimeout bounds the name lookup of a model host (step 6).
const lookupTimeout = 3 * time.Second

// thisMachine reports whether a host name is this Mac: its own host name (with or without .local,
// any case), or a name that resolves to loopback or to one of its addresses. A name that does not
// resolve is not this Mac.
func thisMachine(env Env, host string) bool {
	norm := func(s string) string {
		return strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(strings.TrimSuffix(s, ".")), ".local"), ".")
	}
	if env.Hostname != nil {
		if hn, err := env.Hostname(); err == nil && hn != "" && norm(hn) == norm(host) {
			return true
		}
	}
	if env.LookupHost == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), lookupTimeout)
	defer cancel()
	addrs, err := env.LookupHost(ctx, host)
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if ip := net.ParseIP(a); ip != nil && (ip.IsLoopback() || ownAddress(env, ip)) {
			return true
		}
	}
	return false
}

// parseModelURL checks the model address (step 6). An IP address is refused unless it is loopback
// or one of this machine's own addresses; then it becomes localhost, because the sandbox allows
// host names only.
func parseModelURL(env Env, raw string) (modelAddr, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" {
		return modelAddr{}, refuse("that is not a web address")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return modelAddr{}, refuse("the address must start with http:// or https://")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return modelAddr{}, refuse("the address must not hold a user name, query or fragment: a key never goes in the address")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return modelAddr{}, refuse("the address needs a host")
	}
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	changed := false
	if ip := net.ParseIP(host); ip != nil {
		switch {
		case ip.IsLoopback():
			host, changed = "localhost", host != "localhost"
		case ownAddress(env, ip):
			host, changed = "localhost", true
		default:
			return modelAddr{}, refuse("the model address %s is an IP address of another machine. The sandbox allows host names only: use the server's host name instead", host)
		}
	} else if host != "localhost" && thisMachine(env, host) {
		host, changed = "localhost", true
	}
	if changed && u.Scheme == "https" {
		return modelAddr{}, refuse("%s is this Mac, and the sandbox reaches this Mac only as localhost, which its https certificate does not name. Use the server's http address on localhost, or https://localhost when the certificate covers it", u.Hostname())
	}
	port := u.Port()
	hostPort := host
	if port != "" {
		hostPort = host + ":" + port
	}
	base := u.Scheme + "://" + hostPort + path
	// The list is read from the address the agent will use, so a server that does not answer there
	// is found now and not at the first turn.
	fetch := base
	return modelAddr{
		fetch:   fetch,
		base:    base,
		domain:  hostPort,
		host:    u.Hostname(),
		secure:  u.Scheme == "https" || host == "localhost",
		changed: changed,
	}, nil
}

// ownAddress reports whether ip is one of this machine's interface addresses.
func ownAddress(env Env, ip net.IP) bool {
	if env.InterfaceAddrs == nil {
		return false
	}
	addrs, err := env.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		var own net.IP
		switch v := a.(type) {
		case *net.IPNet:
			own = v.IP
		case *net.IPAddr:
			own = v.IP
		}
		if own != nil && own.Equal(ip) {
			return true
		}
	}
	return false
}

// cleanModelID removes control and format characters and reports whether anything is left.
func cleanModelID(s string) (string, bool) {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	return out, out != "" && len([]rune(out)) <= maxModelID
}

// fetchModels reads GET <address>/models. It follows no redirect, reads at most 1 MiB, and shows
// only the status code when the answer is an error. The key, when there is one, goes in the
// Authorization header and never in a message.
func fetchModels(ctx context.Context, env Env, fetch, key string) ([]string, error) {
	client := http.Client{Timeout: modelTimeout}
	if env.HTTP != nil {
		client = *env.HTTP
		client.Timeout = modelTimeout
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ctx, cancel := context.WithTimeout(ctx, modelTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fetch+"/models", nil)
	if err != nil {
		return nil, fmt.Errorf("the model address cannot be used")
	}
	req.Header.Set("Accept", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errNoServer
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, fmt.Errorf("the server redirected the request (HTTP %d): use its final address", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("the server answered HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsSize+1))
	if err != nil {
		return nil, fmt.Errorf("the server's answer could not be read")
	}
	if len(data) > maxModelsSize {
		return nil, fmt.Errorf("the model list is larger than 1 MiB")
	}
	return parseModelList(data)
}

// parseModelList reads an OpenAI-style list: {"data":[{"id":...}]} or a bare array of those.
func parseModelList(data []byte) ([]string, error) {
	var top any
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, fmt.Errorf("the server's answer is not a model list")
	}
	var items []any
	switch v := top.(type) {
	case map[string]any:
		items, _ = v["data"].([]any)
	case []any:
		items = v
	}
	var ids []string
	for _, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id, ok := obj["id"].(string)
		if !ok {
			continue
		}
		if clean, good := cleanModelID(id); good && !slices.Contains(ids, clean) {
			ids = append(ids, clean)
		}
	}
	return ids, nil
}

// modelInput is what the person gave for the assistant's model server: the address, the model id
// when more than one is listed (or the list cannot be read), and the name of the key's variable.
type modelInput struct {
	URL, Model, KeyEnv string
	Key                string // the key to send; "" reads KeyEnv from this shell
}

// modelResult is what step 6 decided: the settings to save, the sandbox domain and the warnings.
type modelResult struct {
	settings ompmodel.Settings
	domain   string
	warnings []string
}

// modelStep reads the model server and picks the model (step 6). It needs --model-url, or uses
// --model when the list cannot be read.
func modelStep(ctx context.Context, env Env, in modelInput) (modelResult, error) {
	addr, err := parseModelURL(env, in.URL)
	if err != nil {
		return modelResult{}, err
	}
	var res modelResult
	res.domain = addr.domain
	if addr.changed {
		res.warnings = append(res.warnings, fmt.Sprintf("the host %s is this Mac: saved as localhost, because the sandbox blocks this Mac under any other name", addr.host))
	}
	if p := strings.TrimSuffix(urlPath(addr.fetch), "/"); strings.HasSuffix(p, "/models") {
		res.warnings = append(res.warnings, "the address ends in /models: the address is normally the base, such as .../v1, and the list is read from /models under it")
	}
	keyEnv := in.KeyEnv
	key := in.Key
	if keyEnv != "" {
		if key == "" {
			key = env.Getenv(keyEnv)
		}
		if key == "" {
			res.warnings = append(res.warnings, fmt.Sprintf("%s is not set in this shell: the model list is read without a key", keyEnv))
		}
		if !addr.secure {
			res.warnings = append(res.warnings, fmt.Sprintf("the key %s would be sent over http to %s, unencrypted. Use https, or a server on this Mac", keyEnv, addr.host))
		}
	}
	ids, ferr := fetchModels(ctx, env, addr.fetch, key)
	if ferr != nil {
		if in.Model == "" {
			hint := ""
			if p := urlPath(addr.fetch); p == "" || p == "/" {
				hint = fmt.Sprintf(". The address has no path: many servers need %s/v1", addr.fetch)
			}
			return modelResult{}, refuse("cannot read the model list from %s (%v)%s. Give the model with --model <id>, or check the address", addr.base, ferr, hint)
		}
		res.warnings = append(res.warnings, fmt.Sprintf("the model list could not be read (%v); --model is used as given", ferr))
		ids = nil
	}
	if len(ids) > maxListedModels {
		res.warnings = append(res.warnings, fmt.Sprintf("the server lists %d models; only the first %d are offered", len(ids), maxListedModels))
		ids = ids[:maxListedModels]
	}
	model := in.Model
	switch {
	case model != "":
		if ids != nil && !slices.Contains(ids, model) {
			return modelResult{}, refuse("the model %q is not on the server's list: %s", model, quoteList(ids))
		}
	case len(ids) == 1:
		model = ids[0]
	case len(ids) > 1:
		return modelResult{}, refuse("the server lists %d models: %s. Choose one with --model <id>", len(ids), quoteList(ids))
	default:
		return modelResult{}, refuse("the server lists no models. Give the model with --model <id>")
	}
	res.settings = ompmodel.Settings{BaseURL: addr.base, KeyEnv: keyEnv, Models: ids, Default: model}
	if err := ompmodel.Validate(res.settings); err != nil {
		return modelResult{}, refuse("the model settings are not usable: %v", err)
	}
	return res, nil
}

func quoteList(ids []string) string {
	if len(ids) == 0 {
		return "(none)"
	}
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = fmt.Sprintf("%q", id)
	}
	return strings.Join(parts, ", ")
}
