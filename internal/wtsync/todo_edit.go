package wtsync

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/anlindstrom/wt/internal/git"
)

// applyTo is list, git's own, as the run goes by it. A list other than the one
// p was made for is an error.
func (p todoPlan) applyTo(list []seqCommand) ([]string, error) {
	if p.folds != nil {
		if err := p.folds.verify(list); err != nil {
			return nil, err
		}
	}
	if len(p.order) > 0 {
		var ok bool
		if list, ok = p.reordered(list); !ok {
			return nil, errors.New("git's list is not the list the reorder planned: the line changed; run the look again")
		}
	}
	w := newTodoWriter(p)
	for _, c := range list {
		w.add(c)
	}
	w.finish()
	return w.lines, nil
}

// verify is an error where list folds a commit otherwise than l has it.
func (l foldList) verify(list []seqCommand) error {
	before := ""
	for _, c := range list {
		if _, skipped := forCommit(c, l.skip); skipped || !c.startsGroup() && !c.isFold() {
			continue
		}
		expected, planned := forCommit(c, l.after)
		switch {
		case c.isFold() && (!planned || before == "" || !strings.HasPrefix(expected, before)):
			return foldedOtherwise(c, before, expected)
		case c.startsGroup() && planned:
			return foldedOtherwise(c, "", expected)
		}
		before = c.id
	}
	return nil
}

// foldedOtherwise is the error for a list that has c behind listed and not
// behind expected, ids with "" for no commit.
func foldedOtherwise(c seqCommand, listed, expected string) error {
	named := func(id string) string {
		if id == "" {
			return "no commit"
		}
		return git.ShortID(id, 7)
	}
	subject := strings.TrimSuffix(c.subject(), " # empty") // git's note behind an empty commit
	return fmt.Errorf("git would fold %s %q behind %s, which the run analysed behind %s: what a fixup names changed; run the look again",
		named(c.id), oneLinePlan(subject), named(listed), named(expected))
}

// reordered is list with its picks in the plan's order, less the markers, and
// everything else behind them. ok is false where its picks are not those of
// order and markers.
func (p todoPlan) reordered(list []seqCommand) (out []seqCommand, ok bool) {
	var picks, others []seqCommand
	for _, c := range list {
		switch {
		case !c.startsGroup():
			others = append(others, c)
		case namesOneOf(c.id, p.order):
			picks = append(picks, c)
		case !namesOneOf(c.id, p.markers):
			return nil, false
		}
	}
	for _, commit := range p.order {
		i := slices.IndexFunc(picks, func(c seqCommand) bool { return c.names(commit) })
		if i < 0 {
			return nil, false
		}
		out = append(out, picks[i])
	}
	return append(out, others...), true
}

// todoWriter writes a plan's list: the lines written so far, and what the
// group and the layer they end in still need.
type todoWriter struct {
	plan  todoPlan
	lines []string

	group foldGroup
	// movesLeft is the moves into the open group, folded in at its end.
	movesLeft []PartMove
	// groupFolds is how many folds in a row the open group ends in.
	groupFolds int
	// layerBreak says a break for a check is to follow the open layer.
	layerBreak bool
	// pickDropped says the last pick read was dropped: its folds go with it.
	pickDropped bool

	layersMarked, forksMarked int
}

func newTodoWriter(p todoPlan) *todoWriter {
	return &todoWriter{plan: p, group: p.startsIn, groupFolds: p.startsInFolds, layerBreak: p.carry}
}

func (w *todoWriter) add(c seqCommand) {
	switch {
	case c.startsGroup():
		w.addPick(c)
	case c.isFold():
		if !w.pickDropped && !isFoldEnd(c.line) {
			w.addFold(c.id, c.line)
		}
	case c.isLayerEnd():
		w.endLayer(c.line)
	case c.name == "break":
		w.endGroup()
		w.write("break")
	case c.isForkMark():
		w.endGroup()
		w.write(c.line)
	default:
		w.endFolds()
		w.write(c.line)
	}
}

func (w *todoWriter) addPick(c seqCommand) {
	p := w.plan
	w.pickDropped = namesOneOf(c.id, p.drops)
	isMove := slices.ContainsFunc(p.moves, func(m PartMove) bool { return c.names(m.Commit) })
	if w.pickDropped || isMove {
		return
	}
	layer, ok := forCommit(c, p.stack.layerOf)
	if !ok {
		layer = p.stack.top + 1
	}
	w.endLayersBelow(layer)
	w.endGroup()
	forks, _ := forCommit(c, p.stack.forksBelow)
	w.markForks(forks)
	w.writePick(c)
	w.startGroup(c)
}

// writePick writes a pick, as an edit where the run or a person stops at it.
func (w *todoWriter) writePick(c seqCommand) {
	lifts := namesOneOf(c.id, w.plan.marks)
	if lifts {
		w.write("break")
	}
	if lifts || c.names(w.plan.edit) {
		w.write(c.as("edit"))
	} else {
		w.write(c.line)
	}
}

func (w *todoWriter) startGroup(pick seqCommand) {
	w.group = w.plan.calls.group(pick.id, nil)
	w.callAtLayer(pick.id)
	for _, m := range w.plan.moves {
		if pick.names(m.Target) {
			w.movesLeft = append(w.movesLeft, m)
		}
	}
}

func (w *todoWriter) addFold(id, line string) {
	if w.group.open {
		w.group.called = w.group.called || w.plan.calls.has(id)
		w.group.isTarget = true
		w.callAtLayer(id)
	}
	w.write(line)
	w.groupFolds++
}

// callAtLayer has the end of the open layer checked for the commit id, where
// the run checks there.
func (w *todoWriter) callAtLayer(id string) {
	if atTips(w.plan.calls.mode) && w.plan.calls.has(id) {
		w.layerBreak = true
	}
}

// endFolds folds in what the open group still takes at its end.
func (w *todoWriter) endFolds() {
	for _, m := range w.movesLeft {
		w.addFold(m.Part, "fixup "+m.Part)
		w.addFold(m.Commit, "fixup "+m.Commit)
	}
	w.movesLeft = nil
	if w.plan.foldEnd != "" && w.groupFolds >= 2 {
		w.write("fixup " + w.plan.foldEnd + " # " + foldEndSubject)
	}
	w.groupFolds = 0
}

func (w *todoWriter) endGroup() {
	w.endFolds()
	if w.plan.calls.atEndOf(w.group) {
		w.write("break")
		w.group = w.group.checked()
	}
}

// endLayer ends a layer with mark, its update-ref line. One break serves its
// last group, the layer and the steps that run there.
func (w *todoWriter) endLayer(mark string) {
	w.endFolds()
	if w.plan.calls.atEndOf(w.group) || w.layerBreak || w.plan.stops && !w.endsInBreak() {
		w.write("break")
	}
	w.group, w.layerBreak = w.group.checked(), false
	w.write(mark)
}

// endLayersBelow marks the end of every layer below the nth not yet marked.
func (w *todoWriter) endLayersBelow(n int) {
	for w.layersMarked < n-1 {
		w.layersMarked++
		w.endLayer("update-ref " + w.plan.stack.prefix + strconv.Itoa(w.layersMarked))
	}
}

// markForks marks the first n forks of the line not yet marked.
func (w *todoWriter) markForks(n int) {
	for w.forksMarked < n {
		w.forksMarked++
		w.write("update-ref " + w.plan.stack.forkPrefix + strconv.Itoa(w.forksMarked))
	}
}

func (w *todoWriter) finish() {
	p := w.plan
	w.endLayersBelow(p.stack.top + 1)
	w.endFolds()
	// The layer's break, after the fork marks, serves its last group too.
	if p.calls.atEndOf(w.group) && !w.layerBreak {
		w.write("break")
	}
	w.markForks(p.stack.forks)
	if w.layerBreak || (p.stops && p.tail || p.final) && !w.endsInBreak() {
		w.write("break")
	}
}

func (w *todoWriter) write(line string) { w.lines = append(w.lines, line) }

func (w *todoWriter) endsInBreak() bool {
	return len(w.lines) > 0 && w.lines[len(w.lines)-1] == "break"
}

// withoutStops is list without the run's own stops, as a plain rebase would
// have it: no break, and every edit a pick but that of keep, a full id, which
// is a person's stop.
func withoutStops(list []seqCommand, keep string) (lines []string) {
	for _, c := range list {
		switch {
		case c.name == "break":
		case c.name == "edit" && !c.names(keep):
			lines = append(lines, c.as("pick"))
		default:
			lines = append(lines, c.line)
		}
	}
	return lines
}
