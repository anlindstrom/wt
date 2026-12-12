package repo

import (
	"fmt"
	"path/filepath"

	"github.com/anlindstrom/wt/internal/git"
)

// AdminDir is a linked worktree's own git dir, .git/worktrees/<id>: what
// registers it, and where its index, HEAD, lock and submodule repositories
// live. The main checkout has none.
func AdminDir(wtPath string) (string, error) {
	dir, err := gitDirOf(wtPath)
	if err != nil {
		return "", err
	}
	dir = filepath.Clean(dir)
	if filepath.Base(filepath.Dir(dir)) != "worktrees" {
		return "", fmt.Errorf("%s is not a linked worktree: its git dir is %s", wtPath, dir)
	}
	return dir, nil
}

// LockWorktree takes git's worktree lock on path, leaving reason.
func (r *Repo) LockWorktree(path, reason string) error {
	_, err := git.Run(r.MainRoot, "worktree", "lock", "--reason", reason, path)
	return err
}
