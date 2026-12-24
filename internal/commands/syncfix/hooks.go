package syncfix

import "github.com/anlindstrom/wt/internal/wtsync"

// Hooks is a test's way into a resume, at the points a crash or a race is
// staged. Every field is nil in a real resume.
type Hooks struct {
	wtsync.Hooks
	// AfterKeepStop runs once what was settled at the stop is kept with the
	// handover, before the rebase goes on: an error ends the resume there,
	// as an interrupt would.
	AfterKeepStop func() error
	// BeforeLock runs once the checks ran, before the lock is taken: another
	// resume of the run can go there.
	BeforeLock func()
	// DuringDrop runs after --drop replaced each file: an error ends the
	// resume there, as an interrupt would.
	DuringDrop func(path string) error
	// Wrote runs after each write of what the resume still has to do once its
	// rebase is done (wtsync.StepsRecord).
	Wrote func(stage string)
}
