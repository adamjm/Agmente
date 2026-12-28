package setup

// Starting the gateway at login (macOS): a LaunchAgent file, written only when the person says yes.
// Setup never runs launchctl.

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"acpcode/gateway/internal/config"
)

// loginAgentPath is the LaunchAgent file setup writes when the person asks to start at login.
func loginAgentPath(home string) string {
	return filepath.Join(home, "Library", "LaunchAgents", "dev.acpcode.gateway.plist")
}

// loginMark tells a file setup wrote from one a person wrote.
const loginMark = "<!-- written by acpcode-gateway setup -->"

// loginAgentText is the LaunchAgent file: the gateway program with its config, started at login and
// restarted when it stops. It holds no secret. A login item has no shell environment, so keys come
// from the agents' secrets files.
func loginAgentText(bin, configFile, logDir, pathValue string) []byte {
	if pathValue == "" {
		pathValue = "/usr/bin:/bin:/usr/sbin:/sbin"
	}
	esc := func(s string) string {
		var buf bytes.Buffer
		_ = xml.EscapeText(&buf, []byte(s))
		return buf.String()
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
%s
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>dev.acpcode.gateway</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>--config</string>
		<string>%s</string>
	</array>
	<key>WorkingDirectory</key>
	<string>%s</string>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key>
		<string>%s</string>
	</dict>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>ThrottleInterval</key>
	<integer>10</integer>
	<key>StandardOutPath</key>
	<string>%s</string>
	<key>StandardErrorPath</key>
	<string>%s</string>
</dict>
</plist>
`, loginMark, esc(bin), esc(configFile), esc(filepath.Dir(configFile)), esc(pathValue),
		esc(filepath.Join(logDir, "gateway.out.log")), esc(filepath.Join(logDir, "gateway.err.log")))
	return b.Bytes()
}

// addLogin asks whether the gateway starts at login and adds the file to the plan when it does. A
// login item setup did not write may do things setup cannot see (loading a file of keys), so it is
// replaced only when the person says so, and a copy is kept.
func addLogin(env Env, opts Options, ask *asker, out io.Writer, p *plan, cfg *config.Config, home string) error {
	switch opts.LoginItem {
	case "", "yes", "no":
	default:
		return usage("--login-item must be yes or no")
	}
	if runtime.GOOS != "darwin" {
		if opts.LoginItem == "yes" {
			return refuse("--login-item yes: starting at login is set up on macOS only")
		}
		return nil
	}
	if opts.LoginItem == "no" {
		return nil
	}
	path := loginAgentPath(home)
	have, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return refuse("cannot read the login item %s: %s", path, errnoText(err))
	}
	bin, err := env.Executable()
	if err != nil {
		return refuse("cannot find the gateway program: %v", err)
	}
	if real, err := filepath.EvalSymlinks(bin); err == nil {
		bin = real
	}
	logDir := filepath.Join(p.stateDir, "logs")
	text := loginAgentText(bin, p.target, logDir, loginPath(env.Getenv("PATH"), append([]string{p.stateDir}, cfg.Roots...)))
	if bytes.Equal(have, text) {
		return nil // already as it should be
	}
	ours := bytes.Contains(have, []byte(loginMark))
	foreign := have != nil && !ours
	on := opts.LoginItem == "yes"
	if !on {
		// The default, also for --yes. A good login item is not swapped for a program that may vanish.
		on = ours && notLasting(bin) == ""
		question := "Start the gateway when you log in?"
		if foreign {
			fmt.Fprintf(out, "There is a login item at %s that setup did not write. It may do more than start the gateway, such as loading keys.\n", path)
			question = "Replace it (a copy is kept)?"
		}
		if !opts.Yes {
			yes, err := ask.yesNo(question, on)
			if errors.Is(err, errNoAnswer) {
				yes, err = on, nil // optional: the default stands
			}
			if err != nil {
				return err
			}
			on = yes
		}
	}
	if !on {
		return nil
	}
	// The login item runs the gateway outside every sandbox: an agent must not be able to change it.
	for _, root := range cfg.Roots {
		if overlaps(root, bin) {
			return refuse("this gateway program, %s, is inside your projects folder, where an agent could change it. Copy it somewhere else (such as /usr/local/bin) and run setup from there", bin)
		}
	}
	if why := notLasting(bin); why != "" {
		fmt.Fprintf(out, "Note: the login item starts %s, which is in %s and may not last. Copy the program somewhere permanent and run setup from there.\n", bin, why)
	}
	if missing := missingAtLogin(cfg); len(missing) > 0 {
		fmt.Fprintln(out, "Note: started at login, the gateway has no shell variables, so these would be missing:")
		for _, m := range missing {
			fmt.Fprintf(out, "  %s\n", m)
		}
	}
	p.loginPath, p.loginText, p.logDir = path, text, logDir
	if foreign {
		p.loginOld = have
	}
	return nil
}

// loginPath is the PATH the login item sets. The gateway and the scripts it starts outside the
// sandbox find programs such as node on it, so a relative entry, or one in a folder an agent can
// write, is left out.
func loginPath(path string, writable []string) string {
	var keep []string
	for _, dir := range filepath.SplitList(path) {
		agents := slices.ContainsFunc(writable, func(w string) bool { return folderHolds(w, dir) || folderHolds(w, resolved(dir)) })
		if filepath.IsAbs(dir) && !agents {
			keep = append(keep, dir)
		}
	}
	if len(keep) == 0 {
		return "/usr/bin:/bin:/usr/sbin:/sbin"
	}
	return strings.Join(keep, string(filepath.ListSeparator))
}

// notLasting says why a program's place may vanish: a temporary folder, or a git worktree.
func notLasting(bin string) string {
	for _, tmp := range []string{os.TempDir(), "/tmp", "/private/tmp", "/var/folders", "/private/var/folders"} {
		if config.Within(bin, resolved(tmp)) {
			return "a temporary folder"
		}
	}
	for dir := filepath.Dir(bin); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if info, err := os.Lstat(filepath.Join(dir, ".git")); err == nil && info.Mode().IsRegular() {
			return "a git worktree"
		}
	}
	return ""
}

// keyFlags names the setup flag that gives each known agent its secrets file.
var keyFlags = map[string]string{"bob": "--bob-secrets", "claude": "--claude-secrets", "assistant": "--assistant-secrets"}

// missingAtLogin lists each key an agent takes from the gateway's environment and has no secrets
// file for, with what to do. It reads names only.
func missingAtLogin(cfg *config.Config) []string {
	var out []string
	for _, r := range cfg.Runners {
		if r.ID == "assistant-shell" {
			continue
		}
		var have []string
		if r.SecretsFile != "" {
			secrets, _ := config.ReadSecretsFile(r.SecretsFile)
			for _, s := range secrets {
				have = append(have, s.Name)
			}
		}
		for _, name := range r.EnvPassthrough {
			if slices.Contains(have, name) || !(strings.HasSuffix(name, "_KEY") || strings.HasSuffix(name, "_TOKEN")) {
				continue
			}
			fix := fmt.Sprintf("add \"secrets\": \"<file>\" to agents.%s in the config", r.ID)
			if flag := keyFlags[r.ID]; flag != "" {
				fix = "run setup again with " + flag + " <file>"
			}
			out = append(out, fmt.Sprintf("%s for %s: put %s=... in a private file (chmod 600) and %s", name, r.ID, name, fix))
		}
	}
	return out
}
