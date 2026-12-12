package kit

import "github.com/anlindstrom/wt/internal/runlog"

// NotePending tells the run's log, when there is one, that this run is about
// to work in the worktrees whose own git dirs are gitDirs, whose locks it does
// not hold yet: each then names the log. A failure only costs wt sync wait its
// view of the run.
func (c *Context) NotePending(gitDirs ...string) {
	l := runlog.Active()
	if l == nil {
		return
	}
	if common, err := c.Repo.GitDir(); err == nil {
		l.Pending(common, gitDirs...)
	}
}

// NoteLock tells the run's log, when there is one, that this run has taken the
// lock of the worktree whose own git dir is gitDir: the worktree's pointer
// then names the log. A failure only costs wt sync wait its view of the run.
func (c *Context) NoteLock(gitDir string) {
	l := runlog.Active()
	if l == nil {
		return
	}
	if common, err := c.Repo.GitDir(); err == nil {
		l.Locked(common, gitDir)
	}
}
