package syncrun

import (
	"errors"
	"fmt"
	"io"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// SyncLockRefusal says in one line why err, from wtsync.HeldFor or
// wtsync.AcquireAs, keeps a command from the worktree it calls what; "" for
// a nil err.
func SyncLockRefusal(what string, err error) string {
	var held *wtsync.LockHeld
	switch {
	case err == nil:
		return ""
	case !errors.As(err, &held):
		return fmt.Sprintf("wt sync's lock on %s cannot be taken (%s)", what, kit.OneLine(err.Error()))
	case held.By.SyncRun():
		return fmt.Sprintf("a wt sync run holds %s: %s", what, held)
	}
	return what + " is " + held.Error()
}

// ReleaseSyncLock lets go of lock, wt sync's lock on the worktree called what,
// and says so when it cannot. A nil lock is one that was never taken.
func ReleaseSyncLock(w io.Writer, what string, lock *wtsync.Lock) {
	if lock == nil {
		return
	}
	if err := lock.Release(); err != nil {
		fmt.Fprintf(w, "! wt sync's lock on %s could not be released: %s\n", what, kit.OneLine(err.Error()))
	}
}
