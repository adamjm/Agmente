package server

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"acpcode/gateway/internal/store"
)

// The agent writes its own folder, so the .git file in it proves nothing. A link it makes up, with
// a symbolic link where a git folder should be, must not widen the sandbox.
func TestAForgedGitLinkGivesTheSandboxNothing(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	outside := filepath.Join(root, "secret")
	mk := func(dirs ...string) {
		for _, d := range dirs {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	write := func(path, text string) {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := func(dir, common string) {
		mk(filepath.Join(common, "worktrees", "w"))
		write(filepath.Join(common, "worktrees", "w", "gitdir"), filepath.Join(dir, ".git")+"\n")
		write(filepath.Join(dir, ".git"), "gitdir: "+filepath.Join(common, "worktrees", "w")+"\n")
	}
	granted := func(p store.Project) []string {
		var s srtSettings
		worktreeAccess(p, &s)
		return append(s.Filesystem.AllowWrite, s.Filesystem.AllowRead...)
	}
	mk(outside)

	// An ordinary project whose agent wrote a link into its own folder.
	plain := filepath.Join(root, "plain")
	mk(plain, filepath.Join(plain, "fake"))
	link(plain, filepath.Join(plain, "fake"))
	if err := os.Symlink(outside, filepath.Join(plain, "fake", "objects")); err != nil {
		t.Fatal(err)
	}
	if got := granted(store.Project{Path: plain}); slices.Contains(got, outside) {
		t.Errorf("a plain project got %v", got)
	}

	// A recorded worktree whose link was moved to a folder of the agent's own.
	parent := filepath.Join(root, "app")
	child := parent + "-box-0a1b2c3d"
	wt := store.Project{Path: child, ParentID: "p1", Branch: "acpcode/box/0a1b2c3d"}
	mk(filepath.Join(parent, ".git"), child, filepath.Join(child, "fake"))
	link(child, filepath.Join(child, "fake"))
	if err := os.Symlink(outside, filepath.Join(child, "fake", "objects")); err != nil {
		t.Fatal(err)
	}
	if got := granted(wt); slices.Contains(got, outside) {
		t.Errorf("a moved link got %v", got)
	}

	// The real link works, and a git folder replaced by a symbolic link is left out.
	link(child, filepath.Join(parent, ".git"))
	if err := os.Symlink(outside, filepath.Join(parent, ".git", "objects")); err != nil {
		t.Fatal(err)
	}
	got := granted(wt)
	if !slices.Contains(got, filepath.Join(parent, ".git", "refs")) {
		t.Errorf("the real worktree lost its refs: %v", got)
	}
	if slices.Contains(got, outside) {
		t.Errorf("a symlinked objects folder was followed: %v", got)
	}
}

// A .git file or link in an ordinary project would let the agent choose the repository, and so the
// remote, of the owner's push.
func TestPushRefusesAGitFolderTheAgentSwapped(t *testing.T) {
	root := t.TempDir()
	p := store.Project{ID: "p1", Path: root}
	if !trustedGitLayout(p) {
		t.Error("a folder with no .git was refused here; git reports that itself")
	}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !trustedGitLayout(p) {
		t.Error("an ordinary repository was refused")
	}
	if err := os.Rename(filepath.Join(root, ".git"), filepath.Join(root, "kept")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: kept\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if trustedGitLayout(p) {
		t.Error("a .git file was trusted")
	}
	if err := os.Remove(filepath.Join(root, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("kept", filepath.Join(root, ".git")); err != nil {
		t.Fatal(err)
	}
	if trustedGitLayout(p) {
		t.Error("a .git link was trusted")
	}
}
