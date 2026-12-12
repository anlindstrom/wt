package wtsync

import (
	"slices"
	"strconv"
	"strings"
)

// applyTo is list, git's own, as the run goes by it, or why it is not the list
// p was made for, which foldRefusal puts in words.
func (p todoPlan) applyTo(list []seqCommand) (edited []string, refusal string) {
	if p.folds != nil {
		if refusal = p.folds.refusalOf(list); refusal != "" {
			return nil, refusal
		}
	}
	if len(p.order) > 0 {
		var ok bool
		if list, ok = p.reordered(list); !ok {
			return nil, "order"
		}
	}
	w := newTodoWriter(p)
	for _, c := range list {
		w.add(c)
	}
	w.finish()
	return w.lines, ""
}

// refusalOf names the first command of list that folds otherwise than l has
// it: its commit, the one it was expected right after and the one it is listed
// after, "-" for none; "" when none does.
func (l foldList) refusalOf(list []seqCommand) string {
	const none = "-"
	before := none
	for _, c := range list {
		if _, skipped := forCommit(c, l.skip); skipped || !c.startsGroup() && !c.isFold() {
			continue
		}
		want, planned := forCommit(c, l.after)
		if !planned {
			want = none
		}
		switch {
		case c.isFold() && (!planned || !strings.HasPrefix(want, before)):
			return strings.Join([]string{c.id, want, before}, " ")
		case !c.isFold() && planned:
			return strings.Join([]string{c.id, want, none}, " ")
		}
		before = c.id
	}
	return ""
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
// group and the layer they end in still need. A group is a pick and the
// commands folded into it.
type todoWriter struct {
	plan  todoPlan
	lines []string

	inGroup bool
	// movesLeft is the moves into the open group, folded in at its end.
	movesLeft []PartMove
	// groupFolds is how many commands the open group has folded in.
	groupFolds int
	// groupCalls says a commit of the open group calls for a check; groupBreak
	// and layerBreak, that a break for a check is to follow the group and the
	// layer.
	groupCalls, groupBreak, layerBreak bool
	// pickDropped says the last pick read was dropped: its folds go with it.
	pickDropped bool

	layersMarked, forksMarked int
}

func newTodoWriter(p todoPlan) *todoWriter {
	calls := p.open && p.due
	return &todoWriter{
		plan:       p,
		inGroup:    p.open,
		groupFolds: p.openFolds,
		groupCalls: calls,
		groupBreak: calls && (!p.targets || p.folded),
		layerBreak: p.tips && p.carry,
	}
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
	w.inGroup, w.groupCalls = true, false
	for _, m := range w.plan.moves {
		if pick.names(m.Target) {
			w.movesLeft = append(w.movesLeft, m)
		}
	}
	isSource := w.plan.targets && namesOneOf(pick.id, w.plan.sources)
	if isSource || namesOneOf(pick.id, w.plan.checks) {
		w.callForCheck()
	}
	if isSource {
		w.groupBreak = true
	}
}

func (w *todoWriter) addFold(id, line string) {
	if w.inGroup && namesOneOf(id, w.plan.checks) {
		w.callForCheck()
	}
	if w.plan.targets && w.groupCalls {
		w.groupBreak = true
	}
	w.write(line)
	w.groupFolds++
}

// callForCheck has the open group checked: at its layer's end under tips,
// else at its own. Under targets a fold target is checked at both.
func (w *todoWriter) callForCheck() {
	w.groupCalls = true
	if w.plan.tips {
		w.layerBreak = true
	} else {
		w.groupBreak = true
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
	if w.groupBreak {
		w.write("break")
		w.groupBreak = false
	}
}

// endLayer ends a layer with mark, its update-ref line. One break serves its
// last group, the layer and the steps that run there.
func (w *todoWriter) endLayer(mark string) {
	w.endFolds()
	if w.groupBreak || w.layerBreak || w.plan.stops && !w.endsInBreak() {
		w.write("break")
	}
	w.groupBreak, w.layerBreak = false, false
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
	if w.groupBreak && !w.layerBreak {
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
