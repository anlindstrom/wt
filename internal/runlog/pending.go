package runlog

import (
	"os"
	"path/filepath"

	"github.com/anlindstrom/wt/internal/wtsync"
)

// PendingName is the file in a worktree's own git dir that names the log of a
// run about to work there. It stands beside the pointer because only a run
// that holds the worktree's lock may write that.
const PendingName = "wt-sync-run-pending.json"

// ReadPending reads the pending file in a worktree's own git dir; ok is false
// when there is none.
func ReadPending(gitDir string) (p Pointer, ok bool, err error) {
	return readRunFile(filepath.Join(gitDir, PendingName))
}

// Pending records that this run is about to work in the worktrees whose own
// git dirs are gitDirs. It needs no lock, so the pending file of another run
// that is still going stays.
func (l *Log) Pending(commonDir string, gitDirs ...string) {
	if len(gitDirs) == 0 {
		return
	}
	defer l.openOnce(commonDir)()
	log := l.writtenTo()
	if log == "" {
		return
	}
	for _, gitDir := range gitDirs {
		if err := l.writePending(gitDir, log); err != nil {
			l.runFileFailed(err)
		}
	}
}

func (l *Log) writePending(gitDir, log string) error {
	unlock, err := wtsync.LockGitDir(gitDir)
	if err != nil {
		return err
	}
	defer unlock()
	if p, ok, err := ReadPending(gitDir); err == nil && ok && (p.Log == log || stillGoing(p)) {
		return nil
	}
	return l.writeRunFile(filepath.Join(gitDir, PendingName), log)
}

// removePending removes the worktree's pending file when it is this run's.
func (l *Log) removePending(gitDir string) {
	unlock, err := wtsync.LockGitDir(gitDir)
	if err != nil {
		return
	}
	defer unlock()
	if p, ok, err := ReadPending(gitDir); err == nil && ok && p.Log == l.writtenTo() {
		_ = os.Remove(filepath.Join(gitDir, PendingName))
	}
}

// stillGoing is whether p's run has written no end and its process runs.
func stillGoing(p Pointer) bool {
	_, ended, err := ReadEnd(p.Log)
	return err == nil && !ended && running(p.PID, p.Started())
}
