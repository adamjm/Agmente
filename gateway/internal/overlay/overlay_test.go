package overlay

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// approvalLines returns the name and value of every line under "approval:" in the content.
func approvalLines(t *testing.T, content string) map[string]string {
	t.Helper()
	out := map[string]string{}
	in := false
	line := regexp.MustCompile(`^    ([A-Za-z0-9_]+): (allow|prompt|deny)$`)
	for _, l := range strings.Split(content, "\n") {
		if l == "  approval:" {
			in = true
			continue
		}
		if !in {
			continue
		}
		m := line.FindStringSubmatch(l)
		if m == nil {
			if strings.HasPrefix(l, "    ") {
				t.Fatalf("approval line does not parse: %q", l)
			}
			in = false
			continue
		}
		if _, dup := out[m[1]]; dup {
			t.Fatalf("duplicate approval key %q", m[1])
		}
		out[m[1]] = m[2]
	}
	return out
}

func TestContentAssistantDeniesEveryBuiltIn(t *testing.T) {
	c, err := Content(false, []string{"mcp__gw_mail_list", "mcp__gw_calendar_day"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(c)
	for _, want := range []string{"approvalMode: always-ask", "commands: false", "xdev: false"} {
		if !strings.Contains(s, want) {
			t.Fatalf("content lacks %q:\n%s", want, s)
		}
	}
	ap := approvalLines(t, s)
	for _, name := range Builtins() {
		v, ok := ap[name]
		if !ok {
			t.Fatalf("built-in %q is not named in the overlay", name)
		}
		if v != "deny" {
			t.Fatalf("assistant runner: built-in %q is %q, want deny", name, v)
		}
	}
	for _, p := range []string{"mcp__gw_mail_list", "mcp__gw_calendar_day"} {
		if ap[p] != "allow" {
			t.Fatalf("proxy tool %q is %q, want allow", p, ap[p])
		}
	}
	if len(ap) != len(Builtins())+2 {
		t.Fatalf("overlay names %d tools, want %d", len(ap), len(Builtins())+2)
	}
}

func TestContentShellPromptsBashAndWrite(t *testing.T) {
	c, err := Content(true, []string{"mcp__gw_mail_list"})
	if err != nil {
		t.Fatal(err)
	}
	ap := approvalLines(t, string(c))
	for _, name := range Builtins() {
		v, ok := ap[name]
		if !ok {
			t.Fatalf("built-in %q is not named in the overlay", name)
		}
		want := "deny"
		if name == "bash" || name == "write" {
			want = "prompt"
		}
		if v != want {
			t.Fatalf("shell runner: built-in %q is %q, want %q", name, v, want)
		}
	}
	if ap["mcp__gw_mail_list"] != "allow" {
		t.Fatalf("proxy tool is %q, want allow", ap["mcp__gw_mail_list"])
	}
}

// Only proxy tools may be allowed. Built-ins must never be allowed in either runner.
func TestNoNonProxyToolIsAllowed(t *testing.T) {
	for _, shell := range []bool{false, true} {
		c, err := Content(shell, []string{"mcp__gw_a"})
		if err != nil {
			t.Fatal(err)
		}
		for name, v := range approvalLines(t, string(c)) {
			if v == "allow" && name != "mcp__gw_a" {
				t.Fatalf("shell=%v: non-proxy tool %q is allowed", shell, name)
			}
		}
	}
}

func TestContentNoProxyToolsStillDeniesBuiltIns(t *testing.T) {
	c, err := Content(false, nil)
	if err != nil {
		t.Fatal(err)
	}
	ap := approvalLines(t, string(c))
	if len(ap) != len(Builtins()) {
		t.Fatalf("got %d entries, want %d", len(ap), len(Builtins()))
	}
	for name, v := range ap {
		if v != "deny" {
			t.Fatalf("%q is %q, want deny", name, v)
		}
	}
}

func TestContentRejectsBadProxyNames(t *testing.T) {
	long := "mcp__gw_" + strings.Repeat("a", 60)
	cases := map[string][]string{
		"bash":        {"bash"},
		"no prefix":   {"mail_list"},
		"upper":       {"mcp__gw_Mail"},
		"dash":        {"mcp__gw_mail-list"},
		"space":       {"mcp__gw_mail list"},
		"newline":     {"mcp__gw_a\nb: allow"},
		"yaml colon":  {"mcp__gw_a: allow"},
		"too long":    {long},
		"empty":       {""},
		"duplicate":   {"mcp__gw_a", "mcp__gw_a"},
		"prefix only": {"mcp__gw_"},
	}
	for name, names := range cases {
		if _, err := Content(false, names); err == nil {
			t.Fatalf("%s: accepted %q", name, names)
		}
	}
}

func TestContentIsDeterministic(t *testing.T) {
	a, _ := Content(true, []string{"mcp__gw_b", "mcp__gw_a"})
	b, _ := Content(true, []string{"mcp__gw_a", "mcp__gw_b"})
	if string(a) != string(b) {
		t.Fatal("content depends on the order of the proxy list")
	}
}

const fileName = "omp-overlay.yml"

func TestWriteCreatesFile0600(t *testing.T) {
	dir := t.TempDir()
	path, err := Write(dir, []byte("tools:\n"))
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(dir, fileName) {
		t.Fatalf("path = %q", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}
	data, _ := os.ReadFile(path)
	if string(data) != "tools:\n" {
		t.Fatalf("content = %q", data)
	}
}

func TestWriteReplacesExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, fileName)
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(dir, []byte("new")); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "new" {
		t.Fatalf("content = %q", data)
	}
}

func TestWriteRefusesSymlinkTarget(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, fileName)); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(dir, []byte("evil")); err == nil {
		t.Fatal("wrote through a symlink")
	}
	data, _ := os.ReadFile(victim)
	if string(data) != "keep" {
		t.Fatalf("symlink target changed: %q", data)
	}
}

func TestWriteRefusesDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	nowhere := filepath.Join(dir, "nowhere")
	if err := os.Symlink(nowhere, filepath.Join(dir, fileName)); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(dir, []byte("x")); err == nil {
		t.Fatal("wrote through a dangling symlink")
	}
	if _, err := os.Lstat(nowhere); err == nil {
		t.Fatal("created the symlink target")
	}
}

func TestWriteRefusesFolderTarget(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, fileName), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(dir, []byte("x")); err == nil {
		t.Fatal("wrote over a folder")
	}
}

func TestWriteLeavesNoTempFileOnError(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, fileName), 0o700); err != nil {
		t.Fatal(err)
	}
	_, _ = Write(dir, []byte("x"))
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}

// Every tool name omp 19.8.11 and 18.2.3 declare must be refused by name (bash and write excepted
// in the shell runner). The list is repeated here so that dropping a name from builtins fails.
func TestContentNamesEveryKnownTool(t *testing.T) {
	known := strings.Fields("read bash edit ast_grep ast_edit ask debug eval github gitlab glob grep find " +
		"lsp checkpoint rewind context_notes new_context security_scan task hub wait todo web_search write " +
		"memory_edit retain recall reflect learn manage_skill yield goal think video_read resolve reject " +
		"propose report_issue generate_image tts vibe_spawn vibe_send vibe_wait vibe_kill vibe_list browser computer")
	for _, shell := range []bool{false, true} {
		c, err := Content(shell, nil)
		if err != nil {
			t.Fatal(err)
		}
		ap := approvalLines(t, string(c))
		for _, n := range known {
			want := "deny"
			if shell && (n == "bash" || n == "write") {
				want = "prompt"
			}
			if ap[n] != want {
				t.Fatalf("shell=%v: %q is %q, want %q", shell, n, ap[n], want)
			}
		}
	}
}

func TestContentPinsSettingsAProjectCouldWiden(t *testing.T) {
	for _, shell := range []bool{false, true} {
		c, err := Content(shell, nil)
		if err != nil {
			t.Fatal(err)
		}
		bash := "bash:\n  enabled: false\n  patterns: []\n"
		if shell {
			bash = "bash:\n  enabled: true\n  patterns: []\n"
		}
		for _, want := range []string{bash, "eval:\n  py: false\n  js: false\n", "lsp:\n  enabled: false\n",
			"task:\n  maxRecursionDepth: 0\n", "dev:\n  autoqa: false\n"} {
			if !strings.Contains(string(c), "\n"+want) {
				t.Fatalf("shell=%v: content lacks %q", shell, want)
			}
		}
	}
}

func TestArgsCloseTheToolSet(t *testing.T) {
	for shell, want := range map[bool]string{
		false: "--no-tools --config /s/o.yml",
		true:  "--no-tools --tools bash,write --config /s/o.yml",
	} {
		if got := strings.Join(Args(shell, "/s/o.yml"), " "); got != want {
			t.Fatalf("shell=%v: args = %q, want %q", shell, got, want)
		}
	}
}

// A project .omp/config.yml with mcp.acpServers, plus .mcp.json, made omp load a second MCP server
// and call its tool unprompted (review, 2026-12-23). The overlay pins both settings off.
func TestContentStopsProjectMCPServers(t *testing.T) {
	for _, shell := range []bool{false, true} {
		got, err := Content(shell, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got), "mcp:\n  acpServers: []\n  enableProjectConfig: false\n") {
			t.Errorf("shell=%t: project MCP servers are not switched off", shell)
		}
	}
}
