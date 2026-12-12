package synccmd

import "github.com/anlindstrom/wt/internal/wtsync"

// Hooks is a test's way into a run, at the points a crash or a race is
// staged. Every field is nil in a real run.
type Hooks struct {
	wtsync.Hooks
	// AfterExpect runs in a --stack run between the classifying of
	// --expect's token and the read of the line.
	AfterExpect func()
	// BeforeRebase runs in a --stack run between the read of the line and
	// its rebase, with the worktree locked.
	BeforeRebase func()
	// BeforeCheck runs between a stack's rebase and the check of its new
	// tips.
	BeforeCheck func(*wtsync.StackRecord)
	// BeforePush runs in a --stack run once every worktree is done and its
	// lock released, before the run pushes.
	BeforePush func()
	// AfterSelect runs in wt sync steps between the choice of the branch
	// and the read of what is owed.
	AfterSelect func()
}
