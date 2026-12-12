package synccmd

import (
	"fmt"

	"github.com/anlindstrom/wt/internal/commands/syncrun"
)

// trunkMoment is how far a run must have come before it moves local trunk: a
// run refused earlier leaves local trunk where it was. They are in the order a
// run reaches them.
type trunkMoment int

const (
	// trunkAtStart is trunk fetched, and an overview's token matched.
	trunkAtStart trunkMoment = iota
	// trunkAfterPlanToken is wt up's token matched, once the stack is known.
	trunkAfterPlanToken
	// trunkAfterLine is the line and its layers read.
	trunkAfterLine
	// trunkAfterReadStack is readStack returned: with an error, or with the
	// token held to what it read.
	trunkAfterReadStack
	// trunkUnderLock is the line checked again under the lock, and the stack's
	// record written.
	trunkUnderLock
	// trunkNever is past the end of every run.
	trunkNever
)

// trunkMoment is when this run moves local trunk, by its options and what it
// has read so far. A fold or edit waits for its line; one that reorders, or
// whose line has no layer, for the checks under the lock. A run that ends
// because nothing is declared still moves it, unless it has a token to refuse.
func (r *RunPlan) trunkMoment() trunkMoment {
	switch {
	case r.opts.Expect != "" && r.opts.planExpect:
		return trunkAfterPlanToken
	case r.undeclared && r.opts.Expect != "":
		return trunkNever
	case r.undeclared || !r.opts.Stack.foldsOrEdits():
		return trunkAtStart
	case !r.layered || r.lineReorders || r.reorderExpect:
		return trunkUnderLock
	case r.opts.Expect != "":
		return trunkAfterReadStack
	}
	return trunkAfterLine
}

// syncTrunkAt moves local trunk if the run, having come as far as reached,
// may, and says whether it moved now.
func (r *RunPlan) syncTrunkAt(reached trunkMoment) bool {
	return r.trunkMoment() <= reached && r.syncTrunk()
}

// syncTrunk brings local trunk to the trunk the run fetched, when it did,
// once, says what came of it, and returns whether it moved.
func (r *RunPlan) syncTrunk() bool {
	if r.opts.NoFetch || r.trunkSynced {
		return false
	}
	r.trunkSynced = true
	ts := syncrun.SyncLocalTrunk(r.ctx, r.trunkSHA, syncrun.TrunkSyncOptions{Apply: true,
		OptedOut: r.opts.NoFFTrunk || !r.ctx.UserConfig().FFTrunk,
		Agents:   r.listAgents})
	r.opts.Journal.TrunkSync(ts)
	if line := ts.Line(); line != "" {
		fmt.Fprintln(r.w, line)
	}
	return ts.FastForwarded
}
