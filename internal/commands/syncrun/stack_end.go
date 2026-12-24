package syncrun

import (
	"fmt"
	"io"
	"slices"

	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// Where EndStack calls Wrote, in order, for a test to stop the run there.
const (
	StackSettled = "settled"      // the layers are settled, and only the handover's checks say so
	StackKept    = "kept"         // what comes next is on disk
	StackMarked  = "stack-marked" // the stack's record says so
	StackClosed  = "closed"       // the handover is gone, and the stack's record still there
)

// StackEnd is what EndStack needs of a --stack run or resume.
type StackEnd struct {
	Run        *StackRun
	Work, Path string
	Epoch      int64
	// Targets and Head are KeepStackPush's.
	Targets []PushTarget
	Head    string
	// Checks is FinishOutcome's.
	Checks  []string
	Tracker *RebaseTracker
	Wrote   func(stage string)
}

// EndStack ends the finish of a --stack rebase, under the line's lock: it writes
// down what comes next, the push for later or the checks that block one, and only
// then removes the handover and the stack's record, which until there let wt sync
// resume take the run up. Both stay for a run whose layers are not settled. The
// error is what could not be written down: both stay then too, and nothing is to
// be pushed.
func EndStack(ctx *kit.Context, w io.Writer, in StackEnd) (err error) {
	defer in.Tracker.Set(nil)
	run, main := in.Run, ctx.Repo.MainRoot
	if run == nil || run.outcome == stackUnfinished || run.Unkept() {
		return nil
	}
	defer func() { run.later.unended = err != nil }()
	wrote := func(stage string) {
		if in.Wrote != nil {
			in.Wrote(stage)
		}
	}
	if err := keepChecks(in.Path, in.Checks); err != nil {
		return fmt.Errorf("which checks have run could not be written down, so nothing is pushed: %w; %s", err, settlingWay(in.Work))
	}
	wrote(StackSettled)
	KeepStackPush(ctx, w, run, in.Targets, in.Head)
	if run.later.unsaved {
		return fmt.Errorf("the push left for later could not be written down, so nothing is pushed; %s", settlingWay(in.Work))
	}
	if run.later.kept == nil && len(in.Checks) > 0 && !run.Restored() {
		owed, err := oweChecks(main, in.Path, in.Checks)
		if err != nil {
			return fmt.Errorf("the checks still owed could not be written down, so nothing is pushed: %w; %s", err, settlingWay(in.Work))
		}
		if owed {
			fmt.Fprintf(w, "  ↻ owed checks: %s runs them, which no push goes before\n", wtsync.StackStepsCommand(in.Work))
		}
	}
	wrote(StackKept)
	if err := wtsync.MarkStackSettled(main, in.Epoch); err != nil {
		return fmt.Errorf("the stack's record: %w; %s", err, settlingWay(in.Work))
	}
	wrote(StackMarked)
	if err := removeHandover(in.Path); err != nil {
		if left, herr := hasHandover(in.Path); herr != nil || left {
			return fmt.Errorf("the handover could not be removed: %w; %s", err, settlingWay(in.Work))
		}
		fmt.Fprintf(w, "  note: a file of the handover could not be removed: %v\n", err)
	}
	wrote(StackClosed)
	if err := wtsync.ForgetStack(main, in.Epoch); err != nil {
		fmt.Fprintf(w, "  ✗ the stack's record could not be removed (%v): %s removes it\n", err, wtsync.UndoCommand(in.Work))
	}
	wtsync.ClearAlone(main, in.Epoch)
	return nil
}

func settlingWay(work string) string {
	return wtsync.WayOut(wtsync.Way{Work: work, Plan: true, Settling: true})
}

// keepChecks writes checks, those still owed once the layers have moved, to the
// handover in the worktree at path: a resume runs none, and names what it lists.
func keepChecks(path string, checks []string) error {
	gitDir, err := wtsync.GitDir(path)
	if err != nil {
		return err
	}
	st, ok, err := wtsync.ReadState(gitDir)
	if err != nil || !ok || st.Settle == nil || st.Settle.Record == nil || !st.Settle.Adopting && slices.Equal(st.Settle.Owed, checks) {
		return err
	}
	st.Settle.Owed, st.Settle.Adopting = checks, false
	return wtsync.WriteState(gitDir, st)
}

// oweChecks adds checks to what the line owes, as the handover in the worktree at
// path has it: they block a push of the line until wt sync steps has run them. It
// adds none, and says so, for the handover of an older wt, which names steps among
// its checks.
func oweChecks(main, path string, checks []string) (owed bool, err error) {
	gitDir, err := wtsync.GitDir(path)
	if err != nil {
		return false, err
	}
	st, ok, err := wtsync.ReadState(gitDir)
	if err != nil {
		return false, err
	}
	if !ok || st.Settle == nil {
		return false, fmt.Errorf("the handover in %s is gone", path)
	}
	if st.Settle.Record == nil {
		return false, nil
	}
	rec := *st.Settle.Record
	if st.Settle.Keep {
		was, err := wtsync.ReadOwed(main, st.Branch)
		if err != nil {
			return false, err
		}
		if was != nil {
			rec = *was
		}
	}
	rec.Checks = slices.Compact(slices.Sorted(slices.Values(checks)))
	return true, wtsync.WriteOwed(main, &rec)
}
