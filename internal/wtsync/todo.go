package wtsync

// todoPlan is what the run does to the sequencer's list. Commits are named by
// their full ids. "The open group" is one whose pick ran before the list
// starts, as in a resume's list: the list's first fixups and squashes are its.
type todoPlan struct {
	liftPlan
	// checks is the commits that call for a check, picks or folds. The group
	// of each gets a break after it; with tips, the end of its layer gets one
	// instead.
	checks []string
	stack  stackMarks
	// stops puts a break at the end of every layer, where the per-layer steps
	// run, and, with tail, at the end of the list.
	stops, tail bool
	// open says the list starts inside the open group, due that the group is
	// to be checked, and folded that it already took a fixup or squash.
	open, due, folded bool
	// tips moves the breaks of checks to the ends of their layers; carry says
	// the layer the list starts in has already run such a pick.
	tips, carry bool
	// targets, with tips, also puts a break after each group a fixup or squash
	// folds into, when the group calls for a check.
	targets bool
	// edit is the commit an edit run stops at for a person, "" once it went
	// on from there; final ends the list in the break where the run checks the
	// line's content.
	edit  string
	final bool
	// moves is the move! commits to fold: the pick of each is taken out, and
	// its part and then the commit itself go in as the last fixups of its
	// target's group. Only a run's first list has them.
	moves []PartMove
	// sources is the commits that, with targets, get a break after their group
	// although no fixup folds into them (see checkCalls.sources).
	sources []string
	// order is the picks of a reorder in their new order, and markers the
	// order! commits, whose picks are taken out. Only a run's first list has
	// them.
	order, markers []string
	// folds is the order of the folds that git's list must have, or it is
	// refused; nil takes any.
	folds *foldList
	// foldEnd is the commit listed as one more fixup after a group of two or
	// more folds (see foldEnd), and openFolds how many folds of the open group
	// have run.
	foldEnd   string
	openFolds int
}

// stackMarks is where a run rebasing a stack held on one line puts each
// layer's marker: an update-ref line for prefix plus the layer's number,
// after the last line of the layers up to it. layerOf numbers every commit
// of the line by its layer, 1 the bottom, top+1 the line's own commits
// above every layer. The zero value marks nothing.
type stackMarks struct {
	prefix  string
	top     int
	layerOf map[string]int
	// forkPrefix and forksBelow put a marker for each fork commit of the
	// line's side branches, forkPrefix plus its number, before the first
	// pick above it (after that pick's layer markers), or at the end of the
	// list before its last stops: forksBelow numbers every commit of the
	// line by how many forks lie below it, and forks is how many there are.
	forkPrefix string
	forksBelow map[string]int
	forks      int
}

// foldList is what git's list of an autosquash run is held to: after is, for
// each fold the run replays, the commit it must be listed right after, and
// skip the commits the run does not replay, whose lines say nothing.
type foldList struct {
	after map[string]string
	skip  map[string]bool
}

func (p todoPlan) edits() bool {
	return len(p.order) > 0 || p.folds != nil || p.liftPlan.edits() || len(p.checks) > 0 || p.stack.top > 0 || p.stops || p.edit != "" || p.final || len(p.moves) > 0 || len(p.sources) > 0 || p.foldEnd != ""
}
