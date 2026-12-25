package server

// The git paths no sandboxed process may change (D-122, D-171). A hook or a config key is a program
// that runs the next time anyone, the owner included, uses git in the folder.
//
// srt denies **/.git/hooks and **/.git/config by itself, but as globs: they stop a write to those
// files and not a rename of the .git folder, so an agent could move .git away and move a folder of
// its own into its place (seen with srt 0.0.83). A path named here is denied as itself, and srt then
// also refuses to move the folders above it.
//
// Not covered: a repository the agent makes in a subfolder, and submodules. Those are files of the
// project like any other, and git run inside them runs what the agent wrote.

import (
	"os"
	"path/filepath"

	"acpcode/gateway/internal/store"
)

// gitDenies lists the git paths of project p that a sandboxed process must not write. mayConfig is
// true for the gateway's own git commands that change .git/config.
func gitDenies(p store.Project, mayConfig bool) []string {
	deny := []string{}
	add := func(paths ...string) {
		for _, path := range paths {
			deny = append(deny, pathForms(path)...)
		}
	}
	dotGit := filepath.Join(p.Path, ".git")
	info, err := os.Lstat(dotGit)
	switch {
	case err == nil && info.IsDir():
		// commondir makes git read its config and hooks from another folder.
		add(filepath.Join(dotGit, "hooks"), filepath.Join(dotGit, "commondir"))
		if !mayConfig {
			add(filepath.Join(dotGit, "config"), filepath.Join(dotGit, "config.worktree"))
		}
	case err == nil: // a worktree's link, or something that is not git's
		add(dotGit)
	case !mayConfig: // no repository: only the gateway's own git init makes one
		add(dotGit)
	}
	if gitDir, common, ok := recordedGitDirs(p); ok {
		add(filepath.Join(gitDir, "commondir"), filepath.Join(gitDir, "gitdir"), filepath.Join(gitDir, "config.worktree"),
			filepath.Join(common, "hooks"))
		if !mayConfig {
			add(filepath.Join(common, "config"))
		}
	}
	return uniq(deny)
}
