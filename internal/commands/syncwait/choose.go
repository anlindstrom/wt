package syncwait

import (
	"fmt"
	"os"

	"github.com/anlindstrom/wt/internal/runlog"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// choose is the run the wait follows: the one the worktree's pointer names,
// unless it ended before the wait began. Then, or with no run seen, run is nil
// and the wait holds on; lastEnd says how the last one ended, "" for none.
func (w *waiter) choose() (run *runlog.Pointer, lastEnd string, err error) {
	ptr, seen, err := runlog.ReadPointer(w.gitDir)
	switch {
	case err != nil:
		return nil, "", fmt.Errorf("cannot read the run pointer of %s: %w", w.name, err)
	case !seen && w.opts.Last:
		return nil, "", fmt.Errorf("no run has been seen in %s", w.name)
	case !seen:
		return nil, "", nil
	case w.opts.Last:
		return &ptr, "", nil
	}
	lastEnd, err = w.endedBefore(ptr)
	if err != nil || lastEnd != "" {
		return nil, lastEnd, err
	}
	return &ptr, "", nil
}

// endedBefore says when and how run ended when that was before the wait
// began, "" otherwise: it is the last run the worktree saw, not one the
// caller can be waiting for. A newer run holding the worktree is the error,
// said before the wait holds on.
func (w *waiter) endedBefore(run runlog.Pointer) (string, error) {
	code, ended, err := runlog.ReadEnd(run.Log)
	if err != nil || !ended {
		return "", err
	}
	end, err := os.Stat(runlog.EndPath(run.Log))
	if err != nil || !end.ModTime().Before(w.started) {
		return "", nil //nolint:nilerr // an end that cannot be dated is followed
	}
	alive, err := w.running(run.PID, run.Started())
	if err != nil {
		return "", err
	}
	if err := w.newerRun(run, alive); err != nil {
		return "", err
	}
	return fmt.Sprintf("ended at %s with exit %d", end.ModTime().Format("2006-01-02 15:04:05"), code), nil
}

// newerRun is the error for a worktree held now by a run this wait cannot
// follow, or by a command that is no run. alive is whether run's writer runs.
func (w *waiter) newerRun(run runlog.Pointer, alive bool) error {
	lock := w.newerLock(run, alive)
	if lock == nil {
		return nil
	}
	if holds, err := w.running(lock.PID, lock.Started); err != nil || !holds {
		return err
	}
	return w.cannotFollow(lock)
}

// newerLock is the worktree's lock when it was taken after run began and not
// by run's writer, whose pid another process may have by now; nil otherwise.
func (w *waiter) newerLock(run runlog.Pointer, alive bool) *wtsync.Lock {
	lock, ok, err := wtsync.ReadLock(w.gitDir)
	if err != nil || !ok || lock.Started.Before(run.Started()) || lock.PID == run.PID && alive {
		// A lock that cannot be read is no reason to stop following the log.
		return nil
	}
	return lock
}

// unlogged names the runs that hold a worktree's lock and keep no log.
const unlogged = "wt up, wt sync undo, push and fixup, the keeper, a rebase across repositories"

func (w *waiter) cannotFollow(lock *wtsync.Lock) error {
	if command := lock.By.Command(); command != "" {
		return fmt.Errorf("%s (pid %d) holds %s now, and keeps no log wt sync wait could follow", command, lock.PID, w.name)
	}
	return fmt.Errorf("a newer run (pid %d) holds %s that wt sync wait cannot follow: it keeps no log (%s), or its log could not be written", lock.PID, w.name, unlogged)
}

// holdLine says what the wait holds on for, and for how long at most; lastEnd
// is as choose returned it.
func (w *waiter) holdLine(lastEnd, held string) string {
	if lastEnd == "" {
		return fmt.Sprintf("… no run has been seen in %s: waiting up to %s for one to take a lock there", w.name, held)
	}
	return fmt.Sprintf("… the last run in %s %s, before this wait began: waiting up to %s for a run to take a lock there (%s --last prints the ended one)",
		w.name, lastEnd, held, w.again())
}

// noRun is the refusal of a wait that held on and saw no run take a lock.
func (w *waiter) noRun(lastEnd, held string) error {
	const since = "A run started since ended before any lock, or keeps no log (" + unlogged + ")"
	if lastEnd == "" {
		return fmt.Errorf("no run has been seen in %s, and none took a lock there in the %s this wait waited. %s", w.name, held, since)
	}
	return fmt.Errorf("no run took a lock in %s in the %s this wait waited: the last one %s, before this wait began. "+
		"%s --last prints it and exits with its code. %s", w.name, held, lastEnd, w.again(), since)
}
