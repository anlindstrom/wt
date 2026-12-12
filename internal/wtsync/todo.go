package wtsync

import (
	"slices"
	"strconv"
)

// todoPlan is what the run does to the sequencer's list. Commits are named by
// their full ids.
type todoPlan struct {
	liftPlan
	// calls is the checks of the run: a break follows each group and each
	// layer that one runs at the end of.
	calls checkCalls
	stack stackMarks
	// stops puts a break at the end of every layer, where the per-layer steps
	// run, and, with tail, at the end of the list.
	stops, tail bool
	// startsIn is the group whose pick ran before the list starts, as in a
	// resume's list: the list's first folds are its. startsInFolds is how many
	// folds of it have run.
	startsIn      foldGroup
	startsInFolds int
	// carry says a commit that calls for a check at the end of the layer the
	// list starts in has already run.
	carry bool
	// edit is the commit an edit run stops at for a person, "" once it went
	// on from there; final ends the list in the break where the run checks the
	// line's content.
	edit  string
	final bool
	// moves is the move! commits to fold: the pick of each is taken out, and
	// its part and then the commit itself go in as the last fixups of its
	// target's group. Only a run's first list has them.
	moves []PartMove
	// order is the picks of a reorder in their new order, and markers the
	// order! commits, whose picks are taken out. Only a run's first list has
	// them.
	order, markers []string
	// folds is the order of the folds that git's list must have, or it is
	// refused; nil takes any.
	folds *foldList
	// foldEnd is the commit listed as one more fixup after a group of two or
	// more folds (see foldEnd).
	foldEnd string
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
	return len(p.order) > 0 || p.folds != nil || p.liftPlan.edits() || len(p.calls.commits) > 0 || p.stack.top > 0 || p.stops || p.edit != "" || p.final || len(p.moves) > 0 || p.foldEnd != ""
}

// planTodo is what any list of the run gets: the lifts and the checks, which
// the driver keeps too, the stops at the layers' ends and the edit.
func (d *driver) planTodo() (todoPlan, error) {
	lift, err := planLift(d.req.Path, d.cfg, d.req.target(), d.req.Branch)
	if err != nil {
		return todoPlan{}, err
	}
	if err := d.planChecks(); err != nil {
		return todoPlan{}, err
	}
	d.liftMarks = lift.marks
	p := todoPlan{liftPlan: lift, calls: d.calls}
	p.stops, p.tail = d.layerStops()
	p.edit, p.final = d.editMarks()
	return p, nil
}

// planFirstTodo is planTodo for the list git makes, which also gets the stack's
// markers, its moves and its order.
func (d *driver) planFirstTodo() (todoPlan, error) {
	p, err := d.planTodo()
	stack := d.req.Stack
	if err != nil || stack == nil {
		return p, err
	}
	p.stack, p.moves = stackMarksFor(d.req), d.moves
	if o := stack.Reorder; o != nil {
		p.order, p.markers = o.Line.Commits, o.Markers
	}
	if !stack.Autosquash {
		return p, nil
	}
	if p.foldEnd, err = foldEnd(d.req.Path); err != nil {
		return p, err
	}
	p.folds, err = d.plannedFolds()
	return p, err
}

// plannedFolds is the folds as the run analysed them, nil where it did not.
func (d *driver) plannedFolds() (*foldList, error) {
	stack := d.req.Stack
	if stack.Folds == nil {
		return nil, nil
	}
	skip := stack.LeftOut
	if skip == nil {
		var err error
		if skip, err = LeftOut(d.cfg, d.req); err != nil {
			return nil, err
		}
	}
	return &foldList{after: stack.Folds.listedAfter(stack.Line.Commits, skip), skip: skip}, nil
}

// planRestOfTodo is planTodo for the list of a stopped rebase, which has the
// markers and the moves already.
func (d *driver) planRestOfTodo() (todoPlan, error) {
	p, err := d.planTodo()
	if err != nil {
		return p, err
	}
	if p.startsIn, err = d.stoppedGroup(); err != nil {
		return p, err
	}
	if p.carry, err = d.tipCarry(); err != nil {
		return p, err
	}
	if d.req.Stack != nil && d.req.Stack.Autosquash {
		p.foldEnd, p.startsInFolds, err = d.foldsLeft()
	}
	return p, err
}

// foldsLeft is, for a list with a fold still to run, the commit that closes a
// group and how many folds of the open group ran; "" for a list with none.
func (d *driver) foldsLeft() (end string, ran int, err error) {
	dir, err := rebaseDir(d.req.Path)
	if err != nil {
		return "", 0, err
	}
	// The closing line says the group is closed, and one left to run is written
	// again.
	todo, err := readCommandsWithFoldEnd(dir, todoList)
	if err != nil || !slices.ContainsFunc(todo, seqCommand.isFold) {
		return "", 0, err
	}
	done, err := readCommandsWithFoldEnd(dir, doneList)
	if err != nil {
		return "", 0, err
	}
	if end, err = foldEnd(d.req.Path); err != nil {
		return "", 0, err
	}
	return end, openFolds(done), nil
}

// stackMarksFor is the markers a rebase of a stack held on the line puts in
// its list.
func stackMarksFor(req Request) stackMarks {
	line := req.Stack.Line
	marks := stackMarks{prefix: StackMapPrefix + strconv.FormatInt(req.Epoch, 10) + "/", top: len(line.Layers),
		layerOf: line.layerOf()}
	if forks := req.Stack.Forks; len(forks) > 0 {
		pos := map[string]int{}
		for i, c := range line.Commits {
			pos[c] = i + 1
		}
		marks.forkPrefix = ForkMapPrefix + strconv.FormatInt(req.Epoch, 10) + "/"
		marks.forks = len(forks)
		marks.forksBelow = map[string]int{}
		for i, c := range line.Commits {
			for _, f := range forks {
				if pos[f] < i+1 {
					marks.forksBelow[c]++
				}
			}
		}
	}
	return marks
}
