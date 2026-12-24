package syncrun

import (
	"github.com/anlindstrom/wt/internal/commands/kit"
	"github.com/anlindstrom/wt/internal/jsonout"
	"github.com/anlindstrom/wt/internal/wtsync"
)

// stackOutcome is what the finish of a stack came to.
type stackOutcome int

const (
	// stackUnfinished is a finish an error ended, or that has not ended.
	stackUnfinished stackOutcome = iota
	// stackVerified is a line and layers that passed every check, the layers
	// moved, held or left by --alone.
	stackVerified
	// The rest are a finish that refused and moved no layer.
	stackRefused
	stackRestored // an edit run's line was put back at the tip the run found
	stackUnkept   // an edit run's result could not all be kept: a resume keeps it
)

// StackRun is what a run or a resume knows of the stack whose rebase it
// finished: what its push, and the record kept for a later one, are decided
// from. A look has none.
type StackRun struct {
	// Report is what --json prints of it.
	Report  *Stack
	outcome stackOutcome
	// work is the worktree the line is held on.
	work  string
	epoch int64

	// ends is where the rebase left the end of each layer, bottom first; none
	// where that was not read.
	ends []string
	// fold is what a fold did and its tree guard compared, nil for no fold.
	fold *StackFold
	// provedTip is the tip of the line as its finish verified it: nothing else
	// of that branch is kept or pushed. reordered says it was proved against a
	// reorder.
	provedTip string
	reordered bool

	// declined is why the stack is not pushed as one, when it is not.
	declined string
	// layerPushes is the moved layers that have somewhere safe to push.
	layerPushes []stackItem
	// linePush is where the line's own branch pushes.
	linePush wtsync.BranchPush
	// nowhere is, for each moved layer nothing says where to push, the
	// command that records it or the layer with what does.
	nowhere []string
	// movedLayers is each moved layer, by its branch.
	movedLayers map[string]movedLayer

	// owing and stale are what TakeOwing took.
	owing int64
	stale bool

	// moved is why the push refused a line that is no longer at provedTip.
	moved string
	// read is what the run's push took from a record of several runs, nil for a
	// push of its own branches; done the branches of it there is nothing left
	// to push of, once the push was agreed to.
	read *recordedPush
	done map[string]bool

	later laterPush
}

// movedLayer is how a moved layer stood when its push was planned, for what is
// said and kept of one that is not pushed.
type movedLayer struct {
	// stood is how it stood against its own remote when the run read its lease.
	stood wtsync.OwnState
	// empty says it was left with no commits of its own.
	empty bool
}

// laterPush is the record a run keeps for a later push, as KeepStackPush saved
// it and SettleStackPush settled it.
type laterPush struct {
	// kept is the record, nil for none; adopted says it is the owing run's,
	// which this run added nothing to.
	kept    *wtsync.PushRecord
	adopted bool
	// unsaved says the record could not be saved; settled that the saved one
	// was settled; note why it could not be verified then.
	unsaved, settled bool
	// unended says EndStack could not write down what comes next.
	unended bool
	note    string
	// pushCommand is for what the record still holds, nil until it is
	// verified, and when it holds nothing of the run's for that command.
	// stepsCommand is wt sync steps instead, while owed says the record waits
	// for owed steps.
	pushCommand, stepsCommand []string
	owed                      bool
	// blocked says the record the push left is one no push takes.
	blocked bool
}

// Pushable is whether the finish verified the stack, which alone lets its line
// be pushed, now or later.
func (run *StackRun) Pushable() bool { return run != nil && run.outcome == stackVerified }

// Refused is whether the finish refused the stack. One an error ended is
// neither refused nor pushable.
func (run *StackRun) Refused() bool {
	return run != nil && (run.outcome == stackRefused || run.outcome == stackRestored || run.outcome == stackUnkept)
}

// Restored is whether the refused line of an edit run was put back at the tip
// the run found: its participant is restored, not rebased.
func (run *StackRun) Restored() bool { return run != nil && run.outcome == stackRestored }

// Unkept is whether what a refused edit run's line came to is not all kept, so
// that the run is left for a resume to keep it.
func (run *StackRun) Unkept() bool { return run != nil && run.outcome == stackUnkept }

// OfferJSON is PushJSON of t, read now, for a run or resume whose stack is run,
// nil for none. A stack's line has no git push of its own to offer: only
// wt sync push holds it to the tip, lease, address and upstream of the run.
func (run *StackRun) OfferJSON(ctx *kit.Context, t PushTarget) (command []string, noPush *string, fix []string) {
	command, noPush, fix = PushJSON(t, PushOf(ctx, t))
	if run == nil || command == nil {
		return command, noPush, fix
	}
	flags := []string{}
	if run.linePush.Creates() {
		flags = append(flags, "--push-line")
	}
	return nil, jsonout.Strp("a stack's line is pushed by " + wtsync.StackPushCommand(run.work, flags...) + ", from the record the run kept"), nil
}

// Moved is why PushStack refused the line for having moved, "" when it did not.
func (run *StackRun) Moved() string {
	if run == nil {
		return ""
	}
	return run.moved
}

// noteEnds keeps where the rebase left the end of each layer of tips.
func (run *StackRun) noteEnds(tips []wtsync.LayerTip) {
	for _, t := range tips {
		run.ends = append(run.ends, t.New)
	}
}
