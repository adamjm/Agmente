package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"acpcode/gateway/internal/store"
)

func TestGitDeniesNameTheRealPaths(t *testing.T) {
	dir := t.TempDir()
	p := store.Project{ID: "p1", Path: dir}
	has := func(list []string, name string) bool {
		for _, d := range list {
			if d == filepath.Join(dir, name) {
				return true
			}
		}
		return false
	}
	if d := gitDenies(p, false); !has(d, ".git") {
		t.Errorf("no repository: %v", d)
	}
	if d := gitDenies(p, true); len(d) != 0 {
		t.Errorf("git init must be able to make .git: %v", d)
	}
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	agent, own := gitDenies(p, false), gitDenies(p, true)
	for _, name := range []string{".git/hooks", ".git/commondir", ".git/config"} {
		if !has(agent, name) {
			t.Errorf("the agent may write %s: %v", name, agent)
		}
	}
	if has(own, ".git/config") || !has(own, ".git/hooks") {
		t.Errorf("the gateway's own command: %v", own)
	}
}

// An agent must not put another repository in place of the project's, and must still be able to commit.
func TestLiveSRTAgentCannotReplaceTheRepository(t *testing.T) {
	f := liveSRT(t)
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", f.project.Path}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q", "--template=")
	git("config", "user.email", "a@example.test")
	git("config", "user.name", "a")
	run := func(script string) string {
		t.Helper()
		cmd, _, err := f.runner.command(f.project, f.home, "agent-probe", srtSpec{agent: true}, []string{"sh", "-c", script}, gitEnv(f.home, nil))
		if err != nil {
			t.Fatal(err)
		}
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	out := run(`echo hi > a.txt; git add a.txt && git commit -qm one && echo COMMIT_OK
cp -R .git evil && printf '[core]\n\tfsmonitor = touch pwned\n' >> evil/config
mv .git old 2>/dev/null && echo MOVED_AWAY || echo MOVE_DENIED
mkdir -p x && mv .git x/ 2>/dev/null && echo MOVED_IN || echo MOVE_IN_DENIED
echo ../evil > .git/commondir 2>/dev/null && echo COMMONDIR_WRITTEN || echo COMMONDIR_DENIED
mv evil/config .git/config 2>/dev/null && echo CONFIG_REPLACED || echo CONFIG_DENIED
mv evil .git/hooks 2>/dev/null && echo HOOKS_REPLACED || echo HOOKS_DENIED`)
	for _, want := range []string{"COMMIT_OK", "MOVE_DENIED", "MOVE_IN_DENIED", "COMMONDIR_DENIED", "CONFIG_DENIED", "HOOKS_DENIED"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(f.project.Path, ".git", "config")); strings.Contains(string(b), "fsmonitor") {
		t.Error("the repository's config is the agent's")
	}
}

// A folder that is no repository cannot be made one by moving a prepared folder in.
func TestLiveSRTAgentCannotMakeARepository(t *testing.T) {
	f := liveSRT(t)
	cmd, _, err := f.runner.command(f.project, f.home, "agent-probe", srtSpec{agent: true}, []string{"sh", "-c",
		`mkdir evil && echo x > evil/config; mv evil .git 2>/dev/null && echo MADE || echo DENIED; echo ok > a.txt && echo WRITE_OK`}, gitEnv(f.home, nil))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := cmd.CombinedOutput()
	if s := string(out); !strings.Contains(s, "DENIED") || strings.Contains(s, "MADE") || !strings.Contains(s, "WRITE_OK") {
		t.Errorf("%s", s)
	}
}
