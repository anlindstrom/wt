package syncwait

import (
	"fmt"
	"os"
	"time"

	"github.com/anlindstrom/wt/internal/runlog"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// choose is the run the wait follows: the one that holds the worktree's lock,
// else the one about to take it, else the last one that had it and still runs,
// else the one that ended last, unless that was before the wait began. With
// none to follow run is nil and the wait holds on; last says how the last run
// ended, nil for a worktree that has seen none.
func (w *waiter) choose() (run *runlog.Pointer, last *end, err error) {
	if run, err := w.holder(w.lock()); err != nil || run != nil {
		return run, nil, err
	}
	pending, pointed, err := w.named()
	if err != nil {
		return nil, nil, err
	}
	for _, run := range []*runlog.Pointer{pending, pointed} {
		if going, err := w.going(run); err != nil || going {
			return run, nil, err
		}
	}
	run, last, err = endedLast(pending, pointed)
	switch {
	case err != nil:
		return nil, nil, err
	case run == nil && w.opts.Last:
		return nil, nil, fmt.Errorf("no run has been seen in %s", w.name)
	case run == nil || w.opts.Last || last == nil || !last.at.Before(w.started):
		return run, nil, nil
	}
	alive, err := w.running(run.PID, run.Started())
	if err != nil {
		return nil, nil, err
	}
	run, err = w.overtakenBy(run, alive)
	return run, last, err
}

// overtakenBy is the run that has taken the worktree's lock since run began,
// nil for none. alive is whether run's process runs. A lock taken by a run
// that keeps no log, or by a command that is no run, is the error, but not
// for a run that still goes and has not had the lock: its own log will say
// what came of it.
func (w *waiter) overtakenBy(run *runlog.Pointer, alive bool) (*runlog.Pointer, error) {
	lock := w.lock()
	if lock == nil || lock.Started.Before(run.Started()) || lock.PID == run.PID && alive {
		return nil, nil
	}
	if next, err := w.holder(lock); err != nil || next != nil {
		return next, err
	}
	if holds, err := w.running(lock.PID, lock.Started); err != nil || !holds {
		return nil, err
	}
	pending, _, err := w.named()
	if err != nil || alive && pending != nil && pending.Log == run.Log {
		return nil, err
	}
	return nil, w.cannotFollow(lock)
}

// holder is the run that holds the worktree by lock, nil for no lock and for
// one whose holder keeps no log here.
func (w *waiter) holder(lock *wtsync.Lock) (*runlog.Pointer, error) {
	if lock == nil {
		return nil, nil
	}
	pending, pointed, err := w.named()
	if err != nil {
		return nil, err
	}
	for _, run := range []*runlog.Pointer{pointed, pending} {
		if run == nil || run.PID != lock.PID || lock.Started.Before(run.Started()) {
			continue
		}
		if going, err := w.going(run); err != nil || going {
			return run, err
		}
	}
	return nil, nil
}

// named is the runs that the worktree's pending file and its pointer name,
// nil for a file that is not there.
func (w *waiter) named() (pending, pointed *runlog.Pointer, err error) {
	// The pending file first: a run that takes the lock writes the pointer
	// before it removes that, so one of the two names it.
	p, ok, err := runlog.ReadPending(w.gitDir)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot read the pending run of %s: %w", w.name, err)
	}
	if ok {
		pending = &p
	}
	ptr, ok, err := runlog.ReadPointer(w.gitDir)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot read the run pointer of %s: %w", w.name, err)
	}
	if ok {
		pointed = &ptr
	}
	return pending, pointed, nil
}

// lock is the worktree's lock, nil for none. One that cannot be read is no
// reason to stop following a log.
func (w *waiter) lock() *wtsync.Lock {
	if lock, ok, err := wtsync.ReadLock(w.gitDir); err == nil && ok {
		return lock
	}
	return nil
}

// going is whether run, nil for none, has no end and its process runs.
func (w *waiter) going(run *runlog.Pointer) (bool, error) {
	if run == nil {
		return false, nil
	}
	_, ended, err := runlog.ReadEnd(run.Log)
	if err != nil || ended {
		return false, err
	}
	return w.running(run.PID, run.Started())
}

// end is how a run ended.
type end struct {
	at   time.Time
	code int
}

// endOf is how run, nil for none, ended, nil while it has not.
func endOf(run *runlog.Pointer) (*end, error) {
	if run == nil {
		return nil, nil
	}
	code, ended, err := runlog.ReadEnd(run.Log)
	if err != nil || !ended {
		return nil, err
	}
	file, err := os.Stat(runlog.EndPath(run.Log))
	if err != nil {
		return nil, err
	}
	return &end{at: file.ModTime(), code: code}, nil
}

// endedLast is the one of two runs, neither of them going, that ended last,
// and its end. One with no end was killed: a pending one had done nothing yet
// and is no run, a pointed one is the last when the pending one is no run.
func endedLast(pending, pointed *runlog.Pointer) (*runlog.Pointer, *end, error) {
	pendingEnd, err := endOf(pending)
	if err != nil {
		return nil, nil, err
	}
	pointedEnd, err := endOf(pointed)
	if err != nil {
		return nil, nil, err
	}
	if pendingEnd != nil && (pointedEnd == nil || pendingEnd.at.After(pointedEnd.at)) {
		return pending, pendingEnd, nil
	}
	return pointed, pointedEnd, nil
}

// unlogged names the runs that hold a worktree's lock and keep no log.
const unlogged = "wt sync undo, push and fixup, the keeper, a rebase across repositories"

func (w *waiter) cannotFollow(lock *wtsync.Lock) error {
	if command := lock.By.Command(); command != "" {
		return fmt.Errorf("%s (pid %d) holds %s now, and keeps no log wt sync wait could follow", command, lock.PID, w.name)
	}
	return fmt.Errorf("a newer run (pid %d) holds %s that wt sync wait cannot follow: it keeps no log (%s), or its log could not be written", lock.PID, w.name, unlogged)
}

func (e *end) String() string {
	return fmt.Sprintf("ended at %s with exit %d", e.at.Format("2006-01-02 15:04:05"), e.code)
}

// holdLine says what the wait holds on for, and for how long at most; last is
// as choose returned it.
func (w *waiter) holdLine(last *end, held string) string {
	if last == nil {
		return fmt.Sprintf("… no run has been seen in %s: waiting up to %s for one to start there", w.name, held)
	}
	return fmt.Sprintf("… the last run in %s %s, before this wait began: waiting up to %s for a run to start there (%s --last prints the ended one)",
		w.name, last, held, w.again())
}

// noRun is the refusal of a wait that held on and saw no run start.
func (w *waiter) noRun(last *end, held string) error {
	const unseen = "A run that keeps no log is not seen (" + unlogged + ")"
	if last == nil {
		return fmt.Errorf("no run has been seen in %s, and none started there in the %s this wait waited. %s", w.name, held, unseen)
	}
	return fmt.Errorf("no run started in %s in the %s this wait waited: the last one %s, before this wait began. "+
		"%s --last prints it and exits with its code. %s", w.name, held, last, w.again(), unseen)
}
